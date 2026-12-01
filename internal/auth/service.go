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

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Erros de autenticacao. ErrUnauthenticated vira HTTP 401; os demais (exit 5) viram 403.
var (
	ErrUnauthenticated = errors.New("auth: nao autenticado")
	ErrMFARequired     = errors.New("auth: esta acao exige o codigo TOTP (cabecalho X-Ord-OTP)")
)

const (
	issuer      = "toxicloopz"
	keyPrefix   = "ord_sk_"
	totpPeriod  = 30
	maxFailures = 5
	lockout     = 15 * time.Minute
)

var usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{2,31}$`)

// Service concentra as regras de identidade.
type Service struct {
	Store      *store.Store
	Box        *secrets.Box
	Secret     []byte // ORD_JWT_SECRET
	AccessTTL  time.Duration
	RefreshTTL time.Duration
	Now        func() time.Time

	mu       sync.Mutex
	failures map[string]*failure // usuario|ip -> falhas recentes
}

type failure struct {
	n     int
	until time.Time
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

// EnrollTOTP troca (ou cria) o segredo TOTP do usuario.
func (s *Service) EnrollTOTP(ctx context.Context, userID string) (Enrollment, error) {
	u, err := s.Store.R.GetUser(ctx, userID)
	if err != nil {
		return Enrollment{}, cli.Codef(cli.ExitUsage, "usuario nao existe")
	}
	enr, enc, err := s.newTOTP(u.Username)
	if err != nil {
		return Enrollment{}, err
	}
	return enr, s.Store.W.SetUserTOTP(ctx, dbq.SetUserTOTPParams{TotpSecretEnc: enc, ID: userID})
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

func (s *Service) limited(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.failures[key]
	return f != nil && f.n >= maxFailures && s.now().Before(f.until)
}

func (s *Service) fail(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failures == nil {
		s.failures = map[string]*failure{}
	}
	f := s.failures[key]
	if f == nil || s.now().After(f.until) {
		f = &failure{}
		s.failures[key] = f
	}
	f.n++
	f.until = s.now().Add(lockout)
}

func (s *Service) clearFailures(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.failures, key)
}

// Login confere usuario e senha e abre uma familia nova de refresh tokens. Depois de 5 falhas
// seguidas para o mesmo usuario e IP, recusa por 15 minutos (protecao contra forca bruta).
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
// abrir sessao (usado tambem na troca da propria senha).
func (s *Service) CheckPassword(ctx context.Context, username, password, ip string) (dbq.User, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	key := username + "|" + ip
	if s.limited(key) {
		return dbq.User{}, cli.WithCode(cli.ExitAuth, fmt.Errorf("%w: muitas tentativas; tente de novo em alguns minutos", ErrUnauthenticated))
	}
	u, err := s.Store.R.GetUserByName(ctx, username)
	hash := dummyHash
	if err == nil {
		hash = u.PasswordHash
	}
	ok, verr := VerifyPassword(hash, password)
	if err != nil || verr != nil || !ok || u.Disabled == 1 {
		s.fail(key)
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

// VerifyOTP confere o codigo TOTP (janela de +-1 passo) e consome o passo: o mesmo codigo nao
// passa duas vezes.
func (s *Service) VerifyOTP(ctx context.Context, userID, code string) error {
	bad := cli.WithCode(cli.ExitAuth, errors.New("auth: codigo TOTP invalido ou ja usado"))
	u, err := s.Store.R.GetUser(ctx, userID)
	if err != nil || u.TotpSecretEnc == nil {
		return cli.WithCode(cli.ExitAuth, errors.New("auth: usuario sem TOTP configurado"))
	}
	secret, err := s.Box.Decrypt(*u.TotpSecretEnc)
	if err != nil {
		return err
	}
	code = strings.TrimSpace(code)
	now := s.now()
	step := now.Unix() / totpPeriod
	for _, d := range []int64{0, -1, 1} {
		st := step + d
		want, err := totp.GenerateCodeCustom(secret, time.Unix(st*totpPeriod, 0), totp.ValidateOpts{Period: totpPeriod, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			n, err := s.Store.W.AdvanceTOTPStep(ctx, dbq.AdvanceTOTPStepParams{Step: st, ID: userID})
			if err != nil {
				return err
			}
			if n == 0 {
				return bad
			}
			return nil
		}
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

// Prune apaga refresh tokens vencidos.
func (s *Service) Prune(ctx context.Context) error {
	err := s.Store.W.PruneRefreshTokens(ctx, s.now().UnixMilli())
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
