package auth_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

const pw = "senha-bem-longa-1"

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newService(t *testing.T) (*auth.Service, *clock) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	c := &clock{t: time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)}
	return &auth.Service{Store: st, Box: box, Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: 15 * time.Minute,
		RefreshTTL: 168 * time.Hour, Now: c.now}, c
}

func TestPassword(t *testing.T) {
	h, err := auth.HashPassword(pw)
	require.NoError(t, err)
	assert.Contains(t, h, "$argon2id$v=19$m=19456,t=2,p=1$")
	ok, err := auth.VerifyPassword(h, pw)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, _ = auth.VerifyPassword(h, pw+"x")
	assert.False(t, ok)
	_, err = auth.HashPassword("curta")
	assert.Error(t, err)
}

func TestLoginRefreshAndReuse(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	u, enr, err := s.InitOwner(ctx, "Dono", pw)
	require.NoError(t, err)
	assert.Equal(t, "dono", u.Username)
	assert.Contains(t, enr.URL, "otpauth://totp/ToxicLoopZ:dono")
	assert.True(t, strings.HasPrefix(enr.QR, "data:image/png;base64,"), "QR para o app autenticador")
	_, _, err = s.InitOwner(ctx, "outro", pw)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err), "so em banco vazio")

	sess, err := s.Login(ctx, "dono", pw, "1.2.3.4")
	require.NoError(t, err)
	p, err := s.Authenticate(ctx, "Bearer "+sess.AccessToken, "1.2.3.4")
	require.NoError(t, err)
	assert.Equal(t, auth.RoleOwner, p.Global)
	assert.True(t, p.HasTOTP)

	// rotacao
	next, err := s.Refresh(ctx, sess.RefreshToken)
	require.NoError(t, err)
	assert.NotEqual(t, sess.RefreshToken, next.RefreshToken)
	// reuso do antigo revoga a familia, inclusive o novo
	_, err = s.Refresh(ctx, sess.RefreshToken)
	require.ErrorIs(t, err, auth.ErrUnauthenticated)
	_, err = s.Refresh(ctx, next.RefreshToken)
	require.ErrorIs(t, err, auth.ErrUnauthenticated, "familia revogada apos reuso")

	// access token expira
	c.t = c.t.Add(16 * time.Minute)
	_, err = s.Authenticate(ctx, "Bearer "+sess.AccessToken, "")
	require.ErrorIs(t, err, auth.ErrUnauthenticated)

	// logout
	s2, err := s.Login(ctx, "dono", pw, "1.2.3.4")
	require.NoError(t, err)
	require.NoError(t, s.Logout(ctx, s2.RefreshToken))
	_, err = s.Refresh(ctx, s2.RefreshToken)
	require.ErrorIs(t, err, auth.ErrUnauthenticated)
}

func TestJWTForgery(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	u, _, err := s.InitOwner(ctx, "dono", pw)
	require.NoError(t, err)
	claims := jwt.RegisteredClaims{Issuer: "toxicloopz", Subject: u.ID, ExpiresAt: jwt.NewNumericDate(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))}
	none, _ := jwt.NewWithClaims(jwt.SigningMethodNone, claims).SignedString(jwt.UnsafeAllowNoneSignatureType)
	_, err = s.Authenticate(ctx, "Bearer "+none, "")
	require.ErrorIs(t, err, auth.ErrUnauthenticated, "alg none")
	other, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("outro-segredo-com-32-bytes-000000"))
	_, err = s.Authenticate(ctx, "Bearer "+other, "")
	require.ErrorIs(t, err, auth.ErrUnauthenticated, "segredo errado")
	hs512, _ := jwt.NewWithClaims(jwt.SigningMethodHS512, claims).SignedString(s.Secret)
	_, err = s.Authenticate(ctx, "Bearer "+hs512, "")
	require.ErrorIs(t, err, auth.ErrUnauthenticated, "algoritmo fixado em HS256")
}

func TestLockout(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	_, _, err := s.InitOwner(ctx, "dono", pw)
	require.NoError(t, err)
	for range 5 {
		_, err = s.Login(ctx, "dono", "errada-errada-1", "9.9.9.9")
		require.ErrorIs(t, err, auth.ErrUnauthenticated)
	}
	_, err = s.Login(ctx, "dono", pw, "9.9.9.9")
	require.Error(t, err, "bloqueado mesmo com a senha certa")
	_, err = s.Login(ctx, "dono", pw, "8.8.8.8")
	require.NoError(t, err, "outro IP nao e afetado")
	c.t = c.t.Add(16 * time.Minute)
	_, err = s.Login(ctx, "dono", pw, "9.9.9.9")
	require.NoError(t, err)
	_, err = s.Login(ctx, "naoexiste", pw, "9.9.9.9")
	require.ErrorIs(t, err, auth.ErrUnauthenticated)
}

func TestTOTPReplay(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	u, enr, err := s.InitOwner(ctx, "dono", pw)
	require.NoError(t, err)
	code, err := totp.GenerateCode(enr.Secret, c.t)
	require.NoError(t, err)
	require.NoError(t, s.VerifyOTP(ctx, u.ID, code))
	require.Error(t, s.VerifyOTP(ctx, u.ID, code), "replay")
	c.t = c.t.Add(30 * time.Second)
	next, _ := totp.GenerateCode(enr.Secret, c.t)
	require.NoError(t, s.VerifyOTP(ctx, u.ID, next))
	require.Error(t, s.VerifyOTP(ctx, u.ID, "000000"))
}

func TestAPIKeysAndRoles(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	owner, _, err := s.InitOwner(ctx, "dono", pw)
	require.NoError(t, err)
	_, err = s.Store.Write.Exec(`INSERT INTO instances (id, name, root_path, mission_template, mission_folder, port_slot, game_port, query_port, rcon_port, rcon_password_enc, created_at, updated_at)
		VALUES ('chernarus_1','C','C:\x','t','f',0,2302,27016,2310,'x',1,1)`)
	require.NoError(t, err)

	k, err := s.CreateAPIKey(ctx, owner.ID, "ci", auth.RoleModerator, "chernarus_1", time.Hour)
	require.NoError(t, err)
	assert.Regexp(t, `^ord_sk_[0-9a-f]{12}_`, k.Plain)
	p, err := s.Authenticate(ctx, "Bearer "+k.Plain, "")
	require.NoError(t, err)
	assert.Equal(t, auth.KindAPIKey, p.Kind)
	assert.Equal(t, auth.RoleModerator, p.RoleFor("chernarus_1"))
	assert.Equal(t, auth.RoleNone, p.RoleFor("outra"))
	_, err = s.Authenticate(ctx, "Bearer "+k.Plain+"x", "")
	require.ErrorIs(t, err, auth.ErrUnauthenticated, "segredo adulterado")
	c.t = c.t.Add(2 * time.Hour)
	_, err = s.Authenticate(ctx, "Bearer "+k.Plain, "")
	require.ErrorIs(t, err, auth.ErrUnauthenticated, "expirada")

	k2, err := s.CreateAPIKey(ctx, owner.ID, "painel", auth.RoleViewer, "", 0)
	require.NoError(t, err)
	require.NoError(t, s.RevokeAPIKey(ctx, k2.ID))
	_, err = s.Authenticate(ctx, "Bearer "+k2.Plain, "")
	require.ErrorIs(t, err, auth.ErrUnauthenticated, "revogada")
	_, err = s.CreateAPIKey(ctx, owner.ID, "x", auth.RoleOwner, "", 0)
	assert.Equal(t, cli.ExitUsage, cli.Code(err), "key nunca e owner")

	mod, _, err := s.CreateUser(ctx, "moderador", pw, false)
	require.NoError(t, err)
	require.NoError(t, s.SetRole(ctx, mod.ID, "chernarus_1", auth.RoleModerator))
	require.NoError(t, s.SetRole(ctx, mod.ID, "", auth.RoleViewer))
	mp, err := s.UserPrincipal(ctx, mod.ID, "")
	require.NoError(t, err)
	assert.Equal(t, auth.RoleModerator, mp.RoleFor("chernarus_1"))
	assert.Equal(t, auth.RoleViewer, mp.RoleFor("outra"))
	assert.Equal(t, cli.ExitUsage, cli.Code(s.SetRole(ctx, mod.ID, "chernarus_1", auth.RoleOwner)))

	// ultimo owner
	assert.Equal(t, cli.ExitPrecondition, cli.Code(s.SetRole(ctx, owner.ID, "", auth.RoleAdmin)))
	assert.Equal(t, cli.ExitPrecondition, cli.Code(s.SetDisabled(ctx, owner.ID, true)))
	require.NoError(t, s.SetRole(ctx, mod.ID, "", auth.RoleOwner))
	require.NoError(t, s.SetRole(ctx, owner.ID, "", auth.RoleAdmin), "agora ha outro owner")

	// desabilitar derruba a sessao
	sess, err := s.Login(ctx, "moderador", pw, "")
	require.NoError(t, err)
	require.NoError(t, s.SetRole(ctx, owner.ID, "", auth.RoleOwner))
	require.NoError(t, s.SetDisabled(ctx, mod.ID, true))
	_, err = s.Authenticate(ctx, "Bearer "+sess.AccessToken, "")
	require.ErrorIs(t, err, auth.ErrUnauthenticated)
	_, err = s.Refresh(ctx, sess.RefreshToken)
	require.ErrorIs(t, err, auth.ErrUnauthenticated)

	var n int
	require.NoError(t, s.Store.Read.QueryRow(`SELECT COUNT(*) FROM api_keys WHERE key_hash LIKE 'ord_sk%'`).Scan(&n))
	assert.Zero(t, n, "so o hash fica no banco")
	_ = dbq.User{}
}

func TestSetPasswordAndEnrollTOTP(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()
	u, enr1, err := s.InitOwner(ctx, "dono", pw)
	require.NoError(t, err)

	assert.Equal(t, cli.ExitUsage, cli.Code(s.SetPassword(ctx, "inexistente", "nova-senha-valida-123")))
	assert.Equal(t, cli.ExitUsage, cli.Code(s.SetPassword(ctx, u.ID, "curta")))

	sess, err := s.Login(ctx, "dono", pw, "127.0.0.1")
	require.NoError(t, err)
	require.NoError(t, s.SetPassword(ctx, u.ID, "nova-senha-valida-123"))
	_, err = s.Login(ctx, "dono", pw, "127.0.0.1")
	require.ErrorIs(t, err, auth.ErrUnauthenticated)
	_, err = s.Login(ctx, "dono", "nova-senha-valida-123", "127.0.0.1")
	require.NoError(t, err)
	_, err = s.Refresh(ctx, sess.RefreshToken)
	require.ErrorIs(t, err, auth.ErrUnauthenticated)

	// Enrolamento TOTP em duas etapas (C7): exige senha atual e gera segredo pendente sem ativar.
	_, err = s.EnrollTOTP(ctx, u.ID, "", "127.0.0.1")
	assert.Equal(t, cli.ExitUsage, cli.Code(err), "senha atual obrigatoria")
	_, err = s.EnrollTOTP(ctx, u.ID, "senha-errada-1234", "127.0.0.1")
	assert.Equal(t, cli.ExitAuth, cli.Code(err), "senha atual incorreta")

	enr2, err := s.EnrollTOTP(ctx, u.ID, "nova-senha-valida-123", "127.0.0.1")
	require.NoError(t, err)
	assert.NotEqual(t, enr1.Secret, enr2.Secret)

	// Antes da confirmacao, o segredo antigo continua ativo e o novo ainda nao valida via VerifyOTP.
	code1, err := totp.GenerateCode(enr1.Secret, c.t)
	require.NoError(t, err)
	require.NoError(t, s.VerifyOTP(ctx, u.ID, code1))

	// Confirmacao com codigo invalido falha e nao ativa o segredo pendente.
	require.Error(t, s.ConfirmTOTP(ctx, u.ID, "000000"))

	// Confirmacao com codigo valido do segredo pendente ativa o novo TOTP e consome o passo.
	c.t = c.t.Add(30 * time.Second)
	confirmCode, err := totp.GenerateCode(enr2.Secret, c.t)
	require.NoError(t, err)
	require.NoError(t, s.ConfirmTOTP(ctx, u.ID, confirmCode))
	require.Error(t, s.VerifyOTP(ctx, u.ID, confirmCode), "codigo de confirmacao nao pode ser reutilizado")

	// No proximo passo, o novo segredo valida normalmente.
	c.t = c.t.Add(30 * time.Second)
	nextCode, err := totp.GenerateCode(enr2.Secret, c.t)
	require.NoError(t, err)
	require.NoError(t, s.VerifyOTP(ctx, u.ID, nextCode))

	// ConfirmTOTP sem pendencia falha.
	require.Error(t, s.ConfirmTOTP(ctx, u.ID, nextCode))

	// ResetTOTP administrativo ativa imediatamente.
	enr3, err := s.ResetTOTP(ctx, u.ID)
	require.NoError(t, err)
	assert.NotEqual(t, enr2.Secret, enr3.Secret)
	c.t = c.t.Add(30 * time.Second)
	code3, err := totp.GenerateCode(enr3.Secret, c.t)
	require.NoError(t, err)
	require.NoError(t, s.VerifyOTP(ctx, u.ID, code3))
}

func TestTOTPLockoutAuditAndAlert(t *testing.T) {
	s, c := newService(t)
	ctx := context.Background()

	var events []string
	var lastMeta map[string]any
	s.OnEvent = func(_, action string, meta map[string]any) {
		events = append(events, action)
		lastMeta = meta
	}

	u, enr, err := s.InitOwner(ctx, "dono", pw)
	require.NoError(t, err)

	// 4 falhas consecutivas nao bloqueiam; uma validacao correta zera o contador.
	for range 4 {
		err = s.VerifyOTP(ctx, u.ID, "000000")
		require.Error(t, err)
		assert.NotErrorIs(t, err, auth.ErrMFALocked)
	}
	validCode, err := totp.GenerateCode(enr.Secret, c.t)
	require.NoError(t, err)
	require.NoError(t, s.VerifyOTP(ctx, u.ID, validCode))
	assert.Empty(t, events, "sucesso zerou contador sem disparar lockout")

	// Agora 5 falhas consecutivas bloqueiam por 15 minutos, gravam mfa.locked e disparam alerta.
	for i := range 4 {
		err = s.VerifyOTP(ctx, u.ID, "111111")
		require.Error(t, err, "tentativa %d", i+1)
		assert.NotErrorIs(t, err, auth.ErrMFALocked)
	}
	err = s.VerifyOTP(ctx, u.ID, "111111")
	require.ErrorIs(t, err, auth.ErrMFALocked, "5a falha consecutiva dispara lockout")
	require.Equal(t, []string{"mfa.locked"}, events)
	assert.Equal(t, "dono", lastMeta["username"])
	assert.Equal(t, 5, lastMeta["attempts"])
	assert.Equal(t, 15, lastMeta["lockout_minutes"])

	// Mesmo um codigo valido e recusado durante os 15 minutos de bloqueio.
	c.t = c.t.Add(30 * time.Second)
	validWhileLocked, err := totp.GenerateCode(enr.Secret, c.t)
	require.NoError(t, err)
	err = s.VerifyOTP(ctx, u.ID, validWhileLocked)
	require.ErrorIs(t, err, auth.ErrMFALocked)

	// Apos 15 minutos, o TOTP volta a funcionar normalmente.
	c.t = c.t.Add(15 * time.Minute)
	validAfter, err := totp.GenerateCode(enr.Secret, c.t)
	require.NoError(t, err)
	require.NoError(t, s.VerifyOTP(ctx, u.ID, validAfter))

	// Auditoria registra mfa.locked sem vazar segredos/codigos e mantem cadeia SHA-256 integra.
	n, err := audit.Verify(ctx, s.Store)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 1)
	rows, err := s.Store.R.ListAuditChain(ctx)
	require.NoError(t, err)
	found := false
	for _, r := range rows {
		if r.Action == "mfa.locked" {
			found = true
			assert.Equal(t, audit.ActorUser, r.ActorType)
			assert.Equal(t, "dono", r.ActorID)
			assert.Equal(t, audit.ResultDenied, r.Result)
		}
		assert.NotContains(t, r.MetadataJson, enr.Secret)
		assert.NotContains(t, r.MetadataJson, "111111")
		assert.NotContains(t, r.MetadataJson, validCode)
	}
	assert.True(t, found, "evento mfa.locked deve constar na auditoria")
}

func TestArgon2SemaphoreIPAndGlobalUserLimitsAndBoundedMap(t *testing.T) {
	s, c := newService(t)
	s.MaxFailureEntries = 32
	ctx := context.Background()
	_, _, err := s.InitOwner(ctx, "dono", pw)
	require.NoError(t, err)

	// 1. Semaforo Argon2id (2 slots): quando saturado, rejeita imediatamente com ErrAuthBusy sem contar falha.
	rel1 := auth.AcquireArgonSlotForTest()
	rel2 := auth.AcquireArgonSlotForTest()
	_, err = s.Login(ctx, "dono", pw, "198.51.100.1")
	require.ErrorIs(t, err, auth.ErrAuthBusy)
	pairN, ipN, userN, _ := s.FailureSizesForTest()
	assert.Zero(t, pairN+ipN+userN, "ErrAuthBusy nao deve incrementar contadores de falha")
	rel2()
	rel1()

	// 2. Limite por IP (antes do Argon2id): 15 falhas de usuarios distintos bloqueiam o IP.
	const sprayIP = "203.0.113.55"
	for i := range 15 {
		_, err = s.Login(ctx, fmt.Sprintf("aleatorio_%02d", i), "senha-errada-123", sprayIP)
		require.ErrorIs(t, err, auth.ErrUnauthenticated)
	}
	// Mesmo com os 2 slots do Argon2 ocupados, o limite por IP rejeita ANTES do Argon2 com ErrRateLimited.
	rel1 = auth.AcquireArgonSlotForTest()
	rel2 = auth.AcquireArgonSlotForTest()
	_, err = s.Login(ctx, "dono", pw, sprayIP)
	rel2()
	rel1()
	require.ErrorIs(t, err, auth.ErrRateLimited, "IP bloqueado antes do Argon2id")

	// 3. Limite global por usuario (20 falhas/hora independente do IP): bloqueia rotacao de IP.
	for i := range 20 {
		ip := fmt.Sprintf("198.51.100.%d", 100+i)
		_, err = s.Login(ctx, "dono", "senha-errada-rotacao", ip)
		require.ErrorIs(t, err, auth.ErrUnauthenticated)
	}
	// 21a tentativa de um novo IP e rejeitada ANTES do Argon2id mesmo com a senha certa.
	rel1 = auth.AcquireArgonSlotForTest()
	rel2 = auth.AcquireArgonSlotForTest()
	_, err = s.Login(ctx, "dono", pw, "198.51.100.250")
	rel2()
	rel1()
	require.ErrorIs(t, err, auth.ErrRateLimited, "limite global por usuario barra rotacao de IP")

	// Apos 1 hora, o limite global expira e o login volta a funcionar.
	c.t = c.t.Add(61 * time.Minute)
	_, err = s.Login(ctx, "dono", pw, "198.51.100.250")
	require.NoError(t, err)

	// 4. Mapa failures limitado em memoria (cap = 32): 80 usuarios aleatorios nunca ultrapassam o teto.
	for i := range 80 {
		_, err = s.Login(ctx, fmt.Sprintf("randuser_%03d", i), "senha-errada-123", fmt.Sprintf("10.0.%d.%d", i/200, (i%200)+1))
		require.ErrorIs(t, err, auth.ErrUnauthenticated)
	}
	pairN, ipN, userN, _ = s.FailureSizesForTest()
	assert.LessOrEqual(t, pairN, 32, "mapa pair limitado")
	assert.LessOrEqual(t, ipN, 32, "mapa ip limitado")
	assert.LessOrEqual(t, userN, 32, "mapa user limitado")

	// Limpeza periodica via Prune remove todas as entradas expiradas.
	c.t = c.t.Add(2 * time.Hour)
	require.NoError(t, s.Prune(ctx))
	pairN, ipN, userN, totpN := s.FailureSizesForTest()
	assert.Zero(t, pairN)
	assert.Zero(t, ipN)
	assert.Zero(t, userN)
	assert.Zero(t, totpN)
}
