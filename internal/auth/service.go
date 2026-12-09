package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image/png"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/oklog/ulid/v2"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Erros de autenticacao. ErrUnauthenticated vira HTTP 401; ErrRateLimited, ErrMFALocked e
// ErrAuthBusy viram HTTP 429; os demais (exit 5) viram 403.
var (
	ErrUnauthenticated = errors.New("auth: nao autenticado")
	ErrMFARequired     = errors.New("auth: esta acao exige o codigo TOTP (cabecalho X-Ord-OTP)")
	ErrRateLimited     = errors.New("auth: muitas tentativas; tente de novo em alguns minutos")
	ErrMFALocked       = errors.New("auth: TOTP bloqueado temporariamente por muitas tentativas invalidas; tente novamente em alguns minutos")
)

const (
	issuer            = "toxicloopz"
	keyPrefix         = "ord_sk_"
	totpPeriod        = 30
	maxFailures       = 5
	lockout           = 15 * time.Minute
	maxIPFailures     = 15
	ipFailureWindow   = 15 * time.Minute
	maxUserFailures   = 20
	userFailureWindow = time.Hour
	maxTOTPFailures   = 5
	totpLockout       = 15 * time.Minute
	pendingTOTPTTL    = 10 * time.Minute
	maxPendingTOTP    = 1024
)

var usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{2,31}$`)

// Service concentra as regras de identidade.
type Service struct {
	Store             *store.Store
	Box               *secrets.Box
	Secret            []byte // ORD_JWT_SECRET
	AccessTTL         time.Duration
	RefreshTTL        time.Duration
	Now               func() time.Time
	Audit             *audit.Logger                                // opcional: cai em audit.New(Store) se nil
	OnEvent           func(id, action string, meta map[string]any) // opcional: alertas Discord (ex.: mfa.locked)
	MaxFailureEntries int                                          // teto por mapa de falhas em memoria (padrao 4096)

	mu           sync.Mutex
	failures     *failureTracker // usuario|ip -> falhas recentes
	ipFailures   *failureTracker // ip -> falhas recentes
	userFailures *failureTracker // usuario -> falhas globais (independente de IP)
	totpFailures *failureTracker // userID -> falhas consecutivas de TOTP
	pendingTOTP  map[string]pendingTOTPEntry
}

type pendingTOTPEntry struct {
	secretEnc string
	expiresAt time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Session e o resultado de login/refresh.
type Session struct {
	AccessToken  string    `json:"access_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	RefreshToken string    `json:"-"` // so no cookie HttpOnly
	RefreshUntil time.Time `json:"-"`
	UserID       string    `json:"user_id"`
	Username     string    `json:"username"`
}

// Enrollment e o segredo TOTP recem-criado (mostrado uma unica vez).
type Enrollment struct {
	Secret string `json:"secret"`
	URL    string `json:"otpauth_url"`
	QR     string `json:"qr_png,omitempty"` // data:image/png;base64,... para o app autenticador ler
}

// ---------- usuarios ----------

// InitOwner cria o primeiro Owner, com TOTP. So funciona com o banco sem usuarios.
func (s *Service) InitOwner(ctx context.Context, username, password string) (dbq.User, Enrollment, error) {
	n, err := s.Store.R.CountUsers(ctx)
	if err != nil {
		return dbq.User{}, Enrollment{}, err
	}
	if n > 0 {
		return dbq.User{}, Enrollment{}, cli.Codef(cli.ExitPrecondition, "ja existem usuarios; o Owner inicial so e criado em banco vazio")
	}
	u, enr, err := s.CreateUser(ctx, username, password, true)
	if err != nil {
		return dbq.User{}, Enrollment{}, err
	}
	if err := s.Store.W.UpsertRoleBinding(ctx, dbq.UpsertRoleBindingParams{UserID: u.ID, Role: RoleOwner.String()}); err != nil {
		return dbq.User{}, Enrollment{}, err
	}
	return u, enr, nil
}

// CreateUser cria um usuario sem papel. Com withTOTP gera o segredo e devolve a URL otpauth.
func (s *Service) CreateUser(ctx context.Context, username, password string, withTOTP bool) (dbq.User, Enrollment, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if !usernameRe.MatchString(username) {
		return dbq.User{}, Enrollment{}, cli.Codef(cli.ExitUsage, "usuario %q invalido (3-32: a-z, 0-9, _ . -)", username)
	}
	hash, err := HashPassword(password)
	if err != nil {
		return dbq.User{}, Enrollment{}, cli.WithCode(cli.ExitUsage, err)
	}
	var enr Enrollment
	var enc *string
	if withTOTP {
		if enr, enc, err = s.newTOTP(username); err != nil {
			return dbq.User{}, Enrollment{}, err
		}
	}
	u := dbq.User{ID: ulid.Make().String(), Username: username, PasswordHash: hash, TotpSecretEnc: enc, CreatedAt: s.now().UnixMilli()}
	if err := s.Store.W.InsertUser(ctx, dbq.InsertUserParams{ID: u.ID, Username: u.Username, PasswordHash: hash, TotpSecretEnc: enc, CreatedAt: u.CreatedAt}); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return dbq.User{}, Enrollment{}, cli.Codef(cli.ExitConflict, "usuario %s ja existe", username)
		}
		return dbq.User{}, Enrollment{}, err
	}
	return u, enr, nil
}

// ResetTOTP troca imediatamente o segredo TOTP de um usuario (uso administrativo: CLI offline ou
// Owner com MFA) e limpa eventual enrolamento pendente ou lockout de TOTP.
func (s *Service) ResetTOTP(ctx context.Context, userID string) (Enrollment, error) {
	u, err := s.Store.R.GetUser(ctx, userID)
	if err != nil {
		return Enrollment{}, cli.Codef(cli.ExitUsage, "usuario nao existe")
	}
	enr, enc, err := s.newTOTP(u.Username)
	if err != nil {
		return Enrollment{}, err
	}
	if err := s.Store.W.SetUserTOTP(ctx, dbq.SetUserTOTPParams{TotpSecretEnc: enc, ID: userID}); err != nil {
		return Enrollment{}, err
	}
	s.mu.Lock()
	delete(s.pendingTOTP, userID)
	if s.totpFailures != nil {
		s.totpFailures.clear(userID)
	}
	s.mu.Unlock()
	return enr, nil
}

// EnrollTOTP inicia o enrolamento TOTP em duas etapas (C7): exige a senha atual do usuario e gera
// um segredo pendente em memoria (ainda inativo ate confirmacao via ConfirmTOTP).
func (s *Service) EnrollTOTP(ctx context.Context, userID, currentPassword, ip string) (Enrollment, error) {
	if currentPassword == "" {
		return Enrollment{}, cli.Codef(cli.ExitUsage, "senha atual obrigatoria")
	}
	u, err := s.Store.R.GetUser(ctx, userID)
	if err != nil {
		return Enrollment{}, cli.Codef(cli.ExitUsage, "usuario nao existe")
	}
	if _, err := s.CheckPassword(ctx, u.Username, currentPassword, ip); err != nil {
		if errors.Is(err, ErrRateLimited) || errors.Is(err, ErrAuthBusy) {
			return Enrollment{}, err
		}
		return Enrollment{}, cli.Codef(cli.ExitAuth, "senha atual incorreta")
	}
	enr, enc, err := s.newTOTP(u.Username)
	if err != nil {
		return Enrollment{}, err
	}
	now := s.now()
	s.mu.Lock()
	if s.pendingTOTP == nil {
		s.pendingTOTP = make(map[string]pendingTOTPEntry)
	}
	s.prunePendingLocked(now)
	if _, exists := s.pendingTOTP[userID]; !exists && len(s.pendingTOTP) >= maxPendingTOTP {
		// Remove a entrada que expira mais cedo para manter o mapa limitado.
		var oldestKey string
		var oldestExp time.Time
		for k, v := range s.pendingTOTP {
			if oldestKey == "" || v.expiresAt.Before(oldestExp) {
				oldestKey, oldestExp = k, v.expiresAt
			}
		}
		if oldestKey != "" {
			delete(s.pendingTOTP, oldestKey)
		}
	}
	s.pendingTOTP[userID] = pendingTOTPEntry{
		secretEnc: *enc,
		expiresAt: now.Add(pendingTOTPTTL),
	}
	s.mu.Unlock()
	return enr, nil
}

// ConfirmTOTP valida 1 codigo TOTP contra o segredo pendente do usuario e so entao ativa o TOTP
// no banco (consumindo o passo confirmado para impedir replay imediato).
func (s *Service) ConfirmTOTP(ctx context.Context, userID, code string) error {
	if s.isTOTPLocked(userID) {
		return cli.WithCode(cli.ExitAuth, ErrMFALocked)
	}
	u, err := s.Store.R.GetUser(ctx, userID)
	if err != nil {
		return cli.Codef(cli.ExitUsage, "usuario nao existe")
	}
	now := s.now()
	s.mu.Lock()
	pending, ok := s.pendingTOTP[userID]
	if ok && !now.Before(pending.expiresAt) {
		delete(s.pendingTOTP, userID)
		ok = false
	}
	s.mu.Unlock()
	if !ok {
		return cli.Codef(cli.ExitUsage, "nenhum enrolamento TOTP pendente ou expirado; inicie novamente")
	}
	secret, err := s.Box.Decrypt(pending.secretEnc)
	if err != nil {
		return err
	}
	matchedStep, ok, err := matchTOTPCode(secret, code, now)
	if err != nil {
		return err
	}
	if !ok {
		if locked := s.failTOTP(ctx, u); locked {
			s.mu.Lock()
			delete(s.pendingTOTP, userID)
			s.mu.Unlock()
			return cli.WithCode(cli.ExitAuth, ErrMFALocked)
		}
		return cli.WithCode(cli.ExitAuth, errors.New("auth: codigo TOTP invalido"))
	}
	if err := s.Store.W.SetUserTOTP(ctx, dbq.SetUserTOTPParams{TotpSecretEnc: &pending.secretEnc, ID: userID}); err != nil {
		return err
	}
	if _, err := s.Store.W.AdvanceTOTPStep(ctx, dbq.AdvanceTOTPStepParams{Step: matchedStep, ID: userID}); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.pendingTOTP, userID)
	if s.totpFailures != nil {
		s.totpFailures.clear(userID)
	}
	s.mu.Unlock()
	return nil
}

func (s *Service) prunePendingLocked(now time.Time) {
	for k, v := range s.pendingTOTP {
		if !now.Before(v.expiresAt) {
			delete(s.pendingTOTP, k)
		}
	}
}

func (s *Service) newTOTP(username string) (Enrollment, *string, error) {
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "ToxicLoopZ", AccountName: username, Period: totpPeriod})
	if err != nil {
		return Enrollment{}, nil, err
	}
	enc, err := s.Box.Encrypt(key.Secret())
	if err != nil {
		return Enrollment{}, nil, err
	}
	enr := Enrollment{Secret: key.Secret(), URL: key.URL()}
	if img, err := key.Image(220, 220); err == nil {
		var buf bytes.Buffer
		if png.Encode(&buf, img) == nil {
			enr.QR = "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
		}
	}
	return enr, &enc, nil
}

// SetPassword troca a senha e derruba as sessoes abertas do usuario.
func (s *Service) SetPassword(ctx context.Context, userID, password string) error {
	if _, err := s.Store.R.GetUser(ctx, userID); err != nil {
		return cli.Codef(cli.ExitUsage, "usuario nao existe")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return cli.WithCode(cli.ExitUsage, err)
	}
	if err := s.Store.W.SetUserPassword(ctx, dbq.SetUserPasswordParams{PasswordHash: hash, ID: userID}); err != nil {
		return err
	}
	now := s.now().UnixMilli()
	return s.Store.W.RevokeUserRefreshTokens(ctx, dbq.RevokeUserRefreshTokensParams{RevokedAt: &now, UserID: userID})
}

// SetDisabled desabilita ou reabilita um usuario. Nunca desabilita o ultimo Owner global.
func (s *Service) SetDisabled(ctx context.Context, userID string, disabled bool) error {
	if disabled {
		if err := s.guardLastOwner(ctx, userID); err != nil {
			return err
		}
	}
	v := int64(0)
	if disabled {
		v = 1
	}
	if err := s.Store.W.SetUserDisabled(ctx, dbq.SetUserDisabledParams{Disabled: v, ID: userID}); err != nil {
		return err
	}
	if disabled {
		now := s.now().UnixMilli()
		return s.Store.W.RevokeUserRefreshTokens(ctx, dbq.RevokeUserRefreshTokensParams{RevokedAt: &now, UserID: userID})
	}
	return nil
}

// SetRole define o papel do usuario num escopo (instance vazio = global). RoleNone remove.
func (s *Service) SetRole(ctx context.Context, userID, instance string, role Role) error {
	if _, err := s.Store.R.GetUser(ctx, userID); err != nil {
		return cli.Codef(cli.ExitUsage, "usuario nao existe")
	}
	if instance != "" && role == RoleOwner {
		return cli.Codef(cli.ExitUsage, "owner so existe no escopo global")
	}
	var inst *string
	if instance != "" {
		inst = &instance
	}
	if instance == "" && role != RoleOwner {
		if err := s.guardLastOwner(ctx, userID); err != nil {
			return err
		}
	}
	if role == RoleNone {
		scope := "*"
		if instance != "" {
			scope = instance
		}
		_, err := s.Store.W.DeleteRoleBinding(ctx, dbq.DeleteRoleBindingParams{UserID: userID, Scope: &scope})
		return err
	}
	err := s.Store.W.UpsertRoleBinding(ctx, dbq.UpsertRoleBindingParams{UserID: userID, InstanceID: inst, Role: role.String()})
	if err != nil && strings.Contains(err.Error(), "FOREIGN KEY") {
		return cli.Codef(cli.ExitUsage, "instancia %s nao existe", instance)
	}
	return err
}

// guardLastOwner recusa tirar o papel do unico Owner global ativo.
func (s *Service) guardLastOwner(ctx context.Context, userID string) error {
	binds, err := s.Store.R.ListRoleBindings(ctx, userID)
	if err != nil {
		return err
	}
	for _, b := range binds {
		if b.InstanceID == nil && b.Role == RoleOwner.String() {
			n, err := s.Store.R.CountGlobalOwners(ctx)
			if err != nil {
				return err
			}
			if n <= 1 {
				return cli.Codef(cli.ExitPrecondition, "este e o ultimo Owner ativo; promova outro usuario antes")
			}
		}
	}
	return nil
}

// ---------- login, refresh, logout ----------

func (s *Service) ensureTrackersLocked() {
	maxEntries := s.MaxFailureEntries
	if maxEntries <= 0 {
		maxEntries = defaultMaxFailureEntries
	}
	if s.failures == nil {
		s.failures = newFailureTracker(maxEntries)
	}
	if s.ipFailures == nil {
		s.ipFailures = newFailureTracker(maxEntries)
	}
	if s.userFailures == nil {
		s.userFailures = newFailureTracker(maxEntries)
	}
	if s.totpFailures == nil {
		s.totpFailures = newFailureTracker(maxEntries)
	}
}

func (s *Service) checkLoginLimits(username, ip string) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if ip != "" && s.ipFailures.isLimited(ip, now, maxIPFailures) {
		return true
	}
	if username != "" && s.userFailures.isLimited(username, now, maxUserFailures) {
		return true
	}
	return s.failures.isLimited(username+"|"+ip, now, maxFailures)
}

func (s *Service) recordLoginFailure(username, ip string) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureTrackersLocked()
	s.failures.fail(username+"|"+ip, now, lockout, maxFailures, true)
	if ip != "" {
		s.ipFailures.fail(ip, now, ipFailureWindow, maxIPFailures, false)
	}
	if username != "" {
		s.userFailures.fail(username, now, userFailureWindow, maxUserFailures, false)
	}
}

func (s *Service) clearFailures(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures.clear(key)
}

func (s *Service) isTOTPLocked(userID string) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totpFailures.isLimited(userID, now, maxTOTPFailures)
}

func (s *Service) clearTOTPFailures(userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.totpFailures.clear(userID)
}

func (s *Service) failTOTP(ctx context.Context, u dbq.User) bool {
	now := s.now()
	s.mu.Lock()
	s.ensureTrackersLocked()
	count, justLocked := s.totpFailures.fail(u.ID, now, totpLockout, maxTOTPFailures, true)
	s.mu.Unlock()
	if justLocked {
		meta := map[string]any{
			"user_id":         u.ID,
			"username":        u.Username,
			"attempts":        count,
			"lockout_minutes": int(totpLockout / time.Minute),
		}
		s.recordAudit(ctx, audit.Entry{
			ActorType: audit.ActorUser,
			ActorID:   u.Username,
			Action:    "mfa.locked",
			Result:    audit.ResultDenied,
			Metadata:  meta,
		})
		if s.OnEvent != nil {
			s.OnEvent("", "mfa.locked", meta)
		}
	}
	return count >= maxTOTPFailures
}

func (s *Service) recordAudit(ctx context.Context, e audit.Entry) {
	l := s.Audit
	if l == nil && s.Store != nil {
		l = audit.New(s.Store)
	}
	if l == nil {
		return
	}
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = l.Record(actx, e)
}

// Login confere usuario e senha e abre uma familia nova de refresh tokens. Aplica limites por IP,
// por usuario+IP e limite global por usuario (20 falhas/hora) antes do hash Argon2id.
func (s *Service) Login(ctx context.Context, username, password, ip string) (Session, error) {
	u, err := s.CheckPassword(ctx, username, password, ip)
	if err != nil {
		return Session{}, err
	}
	now := s.now().UnixMilli()
	_ = s.Store.W.TouchLogin(ctx, dbq.TouchLoginParams{LastLoginAt: &now, ID: u.ID})
	return s.issue(ctx, u, ulid.Make().String())
}

// CheckPassword confere usuario e senha com a mesma protecao contra forca bruta do login, sem
// abrir sessao (usado tambem na troca da propria senha e no enrolamento TOTP).
func (s *Service) CheckPassword(ctx context.Context, username, password, ip string) (dbq.User, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	ip = strings.TrimSpace(ip)
	key := username + "|" + ip
	if s.checkLoginLimits(username, ip) {
		return dbq.User{}, cli.WithCode(cli.ExitAuth, ErrRateLimited)
	}
	u, err := s.Store.R.GetUserByName(ctx, username)
	hash := dummyHash
	if err == nil {
		hash = u.PasswordHash
	}
	ok, verr := VerifyPasswordContext(ctx, hash, password)
	if errors.Is(verr, ErrAuthBusy) || errors.Is(verr, context.Canceled) || errors.Is(verr, context.DeadlineExceeded) {
		return dbq.User{}, verr
	}
	if err != nil || verr != nil || !ok || u.Disabled == 1 {
		s.recordLoginFailure(username, ip)
		return dbq.User{}, cli.WithCode(cli.ExitAuth, fmt.Errorf("%w: usuario ou senha invalidos", ErrUnauthenticated))
	}
	s.clearFailures(key)
	return u, nil
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Service) issue(ctx context.Context, u dbq.User, family string) (Session, error) {
	refresh, err := randomToken(32)
	if err != nil {
		return Session{}, err
	}
	now := s.now()
	until := now.Add(s.RefreshTTL)
	if err := s.Store.W.InsertRefreshToken(ctx, dbq.InsertRefreshTokenParams{ID: ulid.Make().String(), FamilyID: family, UserID: u.ID,
		TokenHash: hashToken(refresh), CreatedAt: now.UnixMilli(), ExpiresAt: until.UnixMilli()}); err != nil {
		return Session{}, err
	}
	access, exp, err := s.accessToken(u.ID)
	if err != nil {
		return Session{}, err
	}
	return Session{AccessToken: access, ExpiresAt: exp, RefreshToken: refresh, RefreshUntil: until, UserID: u.ID, Username: u.Username}, nil
}

func (s *Service) accessToken(userID string) (string, time.Time, error) {
	if len(s.Secret) < 32 {
		return "", time.Time{}, errors.New("auth: ORD_JWT_SECRET ausente ou curto")
	}
	now := s.now()
	exp := now.Add(s.AccessTTL)
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Issuer: issuer, Subject: userID, ID: ulid.Make().String(),
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(exp),
	})
	signed, err := tok.SignedString(s.Secret)
	return signed, exp, err
}

// Refresh troca o refresh token por um novo (rotacao). Reusar um token ja trocado revoga a
// familia inteira: alguem copiou o cookie.
func (s *Service) Refresh(ctx context.Context, token string) (Session, error) {
	unauth := cli.WithCode(cli.ExitAuth, fmt.Errorf("%w: sessao expirada; entre de novo", ErrUnauthenticated))
	if token == "" {
		return Session{}, unauth
	}
	rt, err := s.Store.R.GetRefreshByHash(ctx, hashToken(token))
	if err != nil {
		return Session{}, unauth
	}
	now := s.now().UnixMilli()
	if rt.RevokedAt != nil {
		if rt.ReplacedBy != nil {
			_ = s.Store.W.RevokeRefreshFamily(ctx, dbq.RevokeRefreshFamilyParams{RevokedAt: &now, FamilyID: rt.FamilyID})
		}
		return Session{}, unauth
	}
	if rt.ExpiresAt < now {
		return Session{}, unauth
	}
	u, err := s.Store.R.GetUser(ctx, rt.UserID)
	if err != nil || u.Disabled == 1 {
		return Session{}, unauth
	}
	next, err := s.issue(ctx, u, rt.FamilyID)
	if err != nil {
		return Session{}, err
	}
	newRT, err := s.Store.R.GetRefreshByHash(ctx, hashToken(next.RefreshToken))
	if err != nil {
		return Session{}, err
	}
	n, err := s.Store.W.RotateRefreshToken(ctx, dbq.RotateRefreshTokenParams{RevokedAt: &now, ReplacedBy: &newRT.ID, ID: rt.ID})
	if err != nil {
		return Session{}, err
	}
	if n == 0 { // corrida: outro refresh com o mesmo token ganhou -> trata como reuso
		_ = s.Store.W.RevokeRefreshFamily(ctx, dbq.RevokeRefreshFamilyParams{RevokedAt: &now, FamilyID: rt.FamilyID})
		return Session{}, unauth
	}
	return next, nil
}

// Logout revoga a familia do refresh token.
func (s *Service) Logout(ctx context.Context, token string) error {
	rt, err := s.Store.R.GetRefreshByHash(ctx, hashToken(token))
	if err != nil {
		return nil
	}
	now := s.now().UnixMilli()
	return s.Store.W.RevokeRefreshFamily(ctx, dbq.RevokeRefreshFamilyParams{RevokedAt: &now, FamilyID: rt.FamilyID})
}

// ---------- autenticacao por requisicao ----------

// Authenticate resolve o cabecalho Authorization ("Bearer <jwt>" ou "Bearer ord_sk_...").
func (s *Service) Authenticate(ctx context.Context, header, ip string) (Principal, error) {
	unauth := cli.WithCode(cli.ExitAuth, ErrUnauthenticated)
	tok, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || tok == "" {
		return Principal{}, unauth
	}
	if strings.HasPrefix(tok, keyPrefix) {
		return s.authKey(ctx, tok, ip)
	}
	claims := &jwt.RegisteredClaims{}
	_, err := jwt.ParseWithClaims(tok, claims, func(*jwt.Token) (any, error) { return s.Secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithIssuer(issuer),
		jwt.WithExpirationRequired(), jwt.WithTimeFunc(s.now))
	if err != nil {
		return Principal{}, unauth
	}
	return s.UserPrincipal(ctx, claims.Subject, ip)
}

// UserPrincipal carrega o usuario e os papeis. Usuario desabilitado nao autentica.
func (s *Service) UserPrincipal(ctx context.Context, userID, ip string) (Principal, error) {
	u, err := s.Store.R.GetUser(ctx, userID)
	if err != nil || u.Disabled == 1 {
		return Principal{}, cli.WithCode(cli.ExitAuth, ErrUnauthenticated)
	}
	binds, err := s.Store.R.ListRoleBindings(ctx, u.ID)
	if err != nil {
		return Principal{}, err
	}
	p := Principal{Kind: KindUser, ID: u.ID, Name: u.Username, IP: ip, HasTOTP: u.TotpSecretEnc != nil, Instance: map[string]Role{}}
	for _, b := range binds {
		r, err := ParseRole(b.Role)
		if err != nil {
			continue
		}
		if b.InstanceID == nil {
			p.Global = r
		} else {
			p.Instance[*b.InstanceID] = r
		}
	}
	return p, nil
}

func (s *Service) authKey(ctx context.Context, tok, ip string) (Principal, error) {
	unauth := cli.WithCode(cli.ExitAuth, ErrUnauthenticated)
	rest := strings.TrimPrefix(tok, keyPrefix)
	prefix, _, ok := strings.Cut(rest, "_")
	if !ok {
		return Principal{}, unauth
	}
	k, err := s.Store.R.GetAPIKeyByPrefix(ctx, prefix)
	if err != nil {
		return Principal{}, unauth
	}
	if subtle.ConstantTimeCompare([]byte(hashToken(tok)), []byte(k.KeyHash)) != 1 {
		return Principal{}, unauth
	}
	now := s.now().UnixMilli()
	if k.RevokedAt != nil || (k.ExpiresAt != nil && *k.ExpiresAt < now) {
		return Principal{}, unauth
	}
	r, err := ParseRole(k.Role)
	if err != nil {
		return Principal{}, unauth
	}
	_ = s.Store.W.TouchAPIKey(ctx, dbq.TouchAPIKeyParams{LastUsedAt: &now, ID: k.ID})
	p := Principal{Kind: KindAPIKey, ID: k.ID, Name: keyPrefix + k.KeyPrefix, IP: ip, Instance: map[string]Role{}}
	if k.InstanceID == nil {
		p.Global = r
	} else {
		p.Instance[*k.InstanceID] = r
	}
	return p, nil
}

// ---------- TOTP ----------

func matchTOTPCode(secret, code string, now time.Time) (int64, bool, error) {
	code = strings.TrimSpace(code)
	step := now.Unix() / totpPeriod
	for _, d := range []int64{0, -1, 1} {
		st := step + d
		want, err := totp.GenerateCodeCustom(secret, time.Unix(st*totpPeriod, 0), totp.ValidateOpts{Period: totpPeriod, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
		if err != nil {
			return 0, false, err
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return st, true, nil
		}
	}
	return 0, false, nil
}

// VerifyOTP confere o codigo TOTP (janela de +-1 passo) e consome o passo: o mesmo codigo nao
// passa duas vezes. Apos 5 falhas consecutivas do usuario, bloqueia o TOTP por 15 minutos,
// registra evento de auditoria mfa.locked e dispara alerta no Discord (quando configurado).
func (s *Service) VerifyOTP(ctx context.Context, userID, code string) error {
	if s.isTOTPLocked(userID) {
		return cli.WithCode(cli.ExitAuth, ErrMFALocked)
	}
	bad := cli.WithCode(cli.ExitAuth, errors.New("auth: codigo TOTP invalido ou ja usado"))
	u, err := s.Store.R.GetUser(ctx, userID)
	if err != nil || u.TotpSecretEnc == nil {
		return cli.WithCode(cli.ExitAuth, errors.New("auth: usuario sem TOTP configurado"))
	}
	secret, err := s.Box.Decrypt(*u.TotpSecretEnc)
	if err != nil {
		return err
	}
	st, matched, err := matchTOTPCode(secret, code, s.now())
	if err != nil {
		return err
	}
	if matched {
		n, err := s.Store.W.AdvanceTOTPStep(ctx, dbq.AdvanceTOTPStepParams{Step: st, ID: userID})
		if err != nil {
			return err
		}
		if n > 0 {
			s.clearTOTPFailures(userID)
			return nil
		}
	}
	if locked := s.failTOTP(ctx, u); locked {
		return cli.WithCode(cli.ExitAuth, ErrMFALocked)
	}
	return bad
}

// ---------- API keys ----------

// CreatedKey e a key recem-criada; Plain so aparece aqui.
type CreatedKey struct {
	ID        string `json:"id"`
	Plain     string `json:"key"`
	Prefix    string `json:"prefix"`
	Role      string `json:"role"`
	Instance  string `json:"instance_id,omitempty"`
	ExpiresAt *int64 `json:"expires_at,omitempty"`
}

// CreateAPIKey cria uma key ord_sk_<prefixo>_<segredo>; so o hash SHA-256 e guardado.
func (s *Service) CreateAPIKey(ctx context.Context, createdBy, name string, role Role, instance string, ttl time.Duration) (CreatedKey, error) {
	if role < RoleViewer || role > RoleAdmin {
		return CreatedKey{}, cli.Codef(cli.ExitUsage, "API keys aceitam admin, moderator ou viewer")
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 64 {
		return CreatedKey{}, cli.Codef(cli.ExitUsage, "--name obrigatorio (ate 64 caracteres)")
	}
	pb := make([]byte, 6)
	if _, err := rand.Read(pb); err != nil {
		return CreatedKey{}, err
	}
	prefix := hex.EncodeToString(pb)
	secret, err := randomToken(32)
	if err != nil {
		return CreatedKey{}, err
	}
	plain := keyPrefix + prefix + "_" + secret
	now := s.now()
	var exp *int64
	if ttl > 0 {
		e := now.Add(ttl).UnixMilli()
		exp = &e
	}
	var inst *string
	if instance != "" {
		inst = &instance
	}
	id := ulid.Make().String()
	err = s.Store.W.InsertAPIKey(ctx, dbq.InsertAPIKeyParams{ID: id, Name: name, KeyPrefix: prefix, KeyHash: hashToken(plain), Role: role.String(),
		InstanceID: inst, CreatedBy: createdBy, CreatedAt: now.UnixMilli(), ExpiresAt: exp})
	if err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY") {
			return CreatedKey{}, cli.Codef(cli.ExitUsage, "instancia ou usuario inexistente")
		}
		return CreatedKey{}, err
	}
	return CreatedKey{ID: id, Plain: plain, Prefix: keyPrefix + prefix, Role: role.String(), Instance: instance, ExpiresAt: exp}, nil
}

// RevokeAPIKey revoga a key.
func (s *Service) RevokeAPIKey(ctx context.Context, id string) error {
	now := s.now().UnixMilli()
	n, err := s.Store.W.RevokeAPIKey(ctx, dbq.RevokeAPIKeyParams{RevokedAt: &now, ID: id})
	if err != nil {
		return err
	}
	if n == 0 {
		return cli.Codef(cli.ExitUsage, "API key %s nao existe ou ja foi revogada", id)
	}
	return nil
}

// Prune apaga refresh tokens vencidos e limpa contadores de falha e enrolamentos pendentes expirados.
func (s *Service) Prune(ctx context.Context) error {
	now := s.now()
	s.mu.Lock()
	s.failures.pruneExpired(now)
	s.ipFailures.pruneExpired(now)
	s.userFailures.pruneExpired(now)
	s.totpFailures.pruneExpired(now)
	s.prunePendingLocked(now)
	s.mu.Unlock()

	err := s.Store.W.PruneRefreshTokens(ctx, now.UnixMilli())
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
