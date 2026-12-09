package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
)

func runOrdd(t *testing.T, stdin string, args ...string) (string, int) {
	t.Helper()
	var out bytes.Buffer
	root := newRoot(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	return out.String(), cli.Code(err)
}

func TestAuthCommands(t *testing.T) {
	dir := t.TempDir()
	key, _ := secrets.GenerateKey()
	t.Setenv("ORD_ENV", "development")
	t.Setenv("ORD_DATA_DIR", dir)
	t.Setenv("ORD_MASTER_KEY", hex.EncodeToString(key))
	t.Setenv("ORD_JWT_SECRET", strings.Repeat("s", 32))

	_, code := runOrdd(t, "", "auth", "init-owner", "--username", "dono", "--password-stdin")
	assert.Equal(t, cli.ExitConfig, code, "sem migracao")
	_, code = runOrdd(t, "", "migrate", "up")
	require.Zero(t, code)

	_, code = runOrdd(t, "", "auth", "init-owner", "--username", "dono")
	assert.Equal(t, cli.ExitUsage, code, "sem terminal exige --password-stdin")
	out, code := runOrdd(t, "\uFEFFsenha-do-dono-123\r\n", "auth", "init-owner", "--username", "dono", "--password-stdin", "--json") // BOM do PowerShell 5.1
	require.Zero(t, code, out)
	assert.Contains(t, out, "otpauth://totp/ToxicLoopZ:dono")
	_, code = runOrdd(t, "senha-do-dono-123\n", "auth", "init-owner", "--username", "outro", "--password-stdin")
	assert.Equal(t, cli.ExitPrecondition, code)

	out, code = runOrdd(t, "senha-do-mod-1234\n", "auth", "user-add", "--username", "mod", "--password-stdin", "--totp=false")
	require.Zero(t, code, out)
	out, code = runOrdd(t, "", "auth", "role", "mod", "moderator")
	require.Zero(t, code, out)
	assert.Contains(t, out, "mod: moderator (global)")
	_, code = runOrdd(t, "", "auth", "role", "dono", "admin")
	assert.Equal(t, cli.ExitPrecondition, code, "ultimo owner")

	out, code = runOrdd(t, "", "auth", "create-key", "--name", "ci", "--role", "viewer", "--expires", "90d", "--json")
	require.Zero(t, code, out)
	var k auth.CreatedKey
	require.NoError(t, json.Unmarshal([]byte(out), &k))
	require.True(t, strings.HasPrefix(k.Plain, "ord_sk_"))

	cfg, err := config.Load(nil, nil)
	require.NoError(t, err)
	st, err := store.Open(context.Background(), filepath.Join(dir, "data", "ord.db"))
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	box, _ := secrets.NewBox(key)
	svc := newAuth(cfg, st, box)
	_, err = svc.Login(context.Background(), "dono", "senha-do-dono-123", "")
	require.NoError(t, err, "o BOM nao entra na senha")
	p, err := svc.Authenticate(context.Background(), "Bearer "+k.Plain, "")
	require.NoError(t, err)
	assert.Equal(t, auth.RoleViewer, p.Global)

	rows, err := st.R.ListAuditChain(context.Background())
	require.NoError(t, err)
	var actions []string
	for _, r := range rows {
		actions = append(actions, r.Action)
		assert.NotContains(t, r.MetadataJson, "senha-do", "senha nunca na auditoria")
	}
	assert.Equal(t, []string{"user.init_owner", "user.create", "user.role", "auth.create_key"}, actions)
}

func TestAuthUserListResetPasswordAndResetTOTP(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "custom", "ord.db")
	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	t.Setenv("ORD_ENV", "development")
	t.Setenv("ORD_MASTER_KEY", hex.EncodeToString(key))
	t.Setenv("ORD_JWT_SECRET", strings.Repeat("s", 32))

	baseFlags := []string{"--data-dir", dir, "--db", dbPath}
	run := func(stdin string, args ...string) (string, int) {
		return runOrdd(t, stdin, append(append([]string{}, baseFlags...), args...)...)
	}

	out, code := run("", "migrate", "up")
	require.Zero(t, code, out)

	// Cria owner (com TOTP) e moderador (sem TOTP).
	out, code = run("senha-owner-antiga-1\n", "auth", "init-owner", "--username", "dono", "--password-stdin", "--json")
	require.Zero(t, code, out)
	var ownerInit struct {
		UserID   string          `json:"user_id"`
		Username string          `json:"username"`
		TOTP     auth.Enrollment `json:"totp"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &ownerInit))
	require.NotEmpty(t, ownerInit.TOTP.Secret)

	out, code = run("senha-mod-antiga-123\n", "auth", "user-add", "--username", "mod", "--password-stdin", "--totp=false")
	require.Zero(t, code, out)

	// Insere uma instancia e atribui papel por instancia ao usuario "mod".
	ctx := context.Background()
	st, err := store.Open(ctx, dbPath)
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	_, err = st.Write.Exec(`INSERT INTO instances (id, name, root_path, mission_template, mission_folder, port_slot, game_port, query_port, rcon_port, rcon_password_enc, created_at, updated_at)
		VALUES ('chernarus_1','Chernarus','C:\x','t','f',0,2302,27016,2310,'x',1,1)`)
	require.NoError(t, err)

	out, code = run("", "auth", "role", "mod", "moderator", "--instance", "chernarus_1")
	require.Zero(t, code, out)

	// 1. user-list (tabular e --json) nunca expoe hash de senha nem segredo TOTP.
	tabOut, code := run("", "auth", "user-list")
	require.Zero(t, code, tabOut)
	assert.Contains(t, tabOut, "USUARIO")
	assert.Contains(t, tabOut, "dono")
	assert.Contains(t, tabOut, "owner")
	assert.Contains(t, tabOut, "ativo")
	assert.Contains(t, tabOut, "mod")
	assert.Contains(t, tabOut, "chernarus_1=moderator")
	assert.Contains(t, tabOut, "inativo")
	assert.NotContains(t, tabOut, "$argon2id$")
	assert.NotContains(t, tabOut, ownerInit.TOTP.Secret)
	assert.NotContains(t, tabOut, "otpauth://")

	jsonOut, code := run("", "auth", "user-list", "--json")
	require.Zero(t, code, jsonOut)
	assert.NotContains(t, jsonOut, "$argon2id$")
	assert.NotContains(t, jsonOut, ownerInit.TOTP.Secret)
	assert.NotContains(t, jsonOut, "password_hash")
	assert.NotContains(t, jsonOut, "totp_secret")
	var listed []authUserRow
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &listed))
	require.Len(t, listed, 2)
	assert.Equal(t, "dono", listed[0].Username)
	assert.Equal(t, "owner", listed[0].GlobalRole)
	assert.Empty(t, listed[0].InstanceRoles)
	assert.Equal(t, "ativo", listed[0].TOTP)
	assert.True(t, listed[0].HasTOTP)
	_, err = time.Parse(time.RFC3339, listed[0].CreatedAt)
	require.NoError(t, err)

	assert.Equal(t, "mod", listed[1].Username)
	assert.Equal(t, "none", listed[1].GlobalRole)
	assert.Equal(t, map[string]string{"chernarus_1": "moderator"}, listed[1].InstanceRoles)
	assert.Equal(t, "inativo", listed[1].TOTP)
	assert.False(t, listed[1].HasTOTP)

	// 2. reset-password: erros de usuario inexistente, senha curta e ausencia de terminal.
	_, code = run("senha-nova-valida-123\n", "auth", "reset-password", "inexistente", "--password-stdin")
	assert.Equal(t, cli.ExitUsage, code, "usuario inexistente")

	_, code = run("curta\n", "auth", "reset-password", "mod", "--password-stdin")
	assert.Equal(t, cli.ExitUsage, code, "senha abaixo do minimo")

	_, code = run("", "auth", "reset-password", "mod")
	assert.Equal(t, cli.ExitUsage, code, "sem terminal exige --password-stdin")

	// Abre sessao antes do reset para validar que refresh antigo tambem cai.
	cfg, err := config.Load(nil, nil)
	require.NoError(t, err)
	box, err := secrets.NewBox(key)
	require.NoError(t, err)
	svc := newAuth(cfg, st, box)
	oldSess, err := svc.Login(ctx, "mod", "senha-mod-antiga-123", "127.0.0.1")
	require.NoError(t, err)

	// Redefine senha via --password-stdin (com BOM UTF-8) e --json.
	const novaSenha = "senha-mod-redefinida-99"
	out, code = run("\uFEFF"+novaSenha+"\r\n", "auth", "reset-password", "mod", "--password-stdin", "--json")
	require.Zero(t, code, out)
	assert.NotContains(t, out, novaSenha)
	var pwRes struct {
		UserID   string `json:"user_id"`
		Username string `json:"username"`
		Reset    bool   `json:"reset"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &pwRes))
	assert.Equal(t, "mod", pwRes.Username)
	assert.True(t, pwRes.Reset)

	// Login falha com a senha antiga e funciona com a nova; refresh antigo revogado.
	_, err = svc.Login(ctx, "mod", "senha-mod-antiga-123", "127.0.0.1")
	require.ErrorIs(t, err, auth.ErrUnauthenticated, "senha antiga nao deve mais funcionar")
	_, err = svc.Login(ctx, "mod", novaSenha, "127.0.0.1")
	require.NoError(t, err, "nova senha deve autenticar")
	_, err = svc.Refresh(ctx, oldSess.RefreshToken)
	require.ErrorIs(t, err, auth.ErrUnauthenticated, "refresh antigo revogado")

	// 3. reset-totp: erro para usuario inexistente e rotacao real para usuario existente.
	_, code = run("", "auth", "reset-totp", "inexistente")
	assert.Equal(t, cli.ExitUsage, code, "usuario inexistente")

	// Texto padrao exibe segredo e URI otpauth:// uma vez.
	totpTextOut, code := run("", "auth", "reset-totp", "mod")
	require.Zero(t, code, totpTextOut)
	assert.Contains(t, totpTextOut, "otpauth://totp/ToxicLoopZ:mod")
	assert.Contains(t, totpTextOut, "segredo:")

	// JSON para o owner que ja tinha TOTP: substitui o segredo anterior.
	totpJSONOut, code := run("", "auth", "reset-totp", "dono", "--json")
	require.Zero(t, code, totpJSONOut)
	var resetRes struct {
		UserID   string          `json:"user_id"`
		Username string          `json:"username"`
		TOTP     auth.Enrollment `json:"totp"`
	}
	require.NoError(t, json.Unmarshal([]byte(totpJSONOut), &resetRes))
	assert.Equal(t, ownerInit.UserID, resetRes.UserID)
	assert.Equal(t, "dono", resetRes.Username)
	assert.Contains(t, resetRes.TOTP.URL, "otpauth://totp/ToxicLoopZ:dono")
	require.NotEmpty(t, resetRes.TOTP.Secret)
	assert.NotEqual(t, ownerInit.TOTP.Secret, resetRes.TOTP.Secret, "novo segredo substitui o anterior")

	// Valida que codigo do segredo antigo falha e do novo passa.
	now := time.Now()
	oldCode, err := totp.GenerateCode(ownerInit.TOTP.Secret, now)
	require.NoError(t, err)
	newCode, err := totp.GenerateCode(resetRes.TOTP.Secret, now)
	require.NoError(t, err)
	if oldCode != newCode {
		require.Error(t, svc.VerifyOTP(ctx, ownerInit.UserID, oldCode), "segredo antigo nao deve validar")
	}
	require.NoError(t, svc.VerifyOTP(ctx, ownerInit.UserID, newCode), "novo segredo deve validar")

	// Agora "mod" tambem aparece com TOTP ativo no user-list.
	jsonOut, code = run("", "auth", "user-list", "--json")
	require.Zero(t, code, jsonOut)
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &listed))
	assert.Equal(t, "ativo", listed[1].TOTP)
	assert.True(t, listed[1].HasTOTP)

	// 4. Auditoria: registra reset-password e reset-totp sem vazar senha nem segredo, mantendo cadeia integra.
	rows, err := st.R.ListAuditChain(ctx)
	require.NoError(t, err)
	var actions []string
	for _, r := range rows {
		actions = append(actions, r.Action)
		assert.NotContains(t, r.MetadataJson, novaSenha, "nova senha nunca na auditoria")
		assert.NotContains(t, r.MetadataJson, "senha-mod-antiga", "senha antiga nunca na auditoria")
		assert.NotContains(t, r.MetadataJson, resetRes.TOTP.Secret, "segredo TOTP nunca na auditoria")
		assert.NotContains(t, r.MetadataJson, ownerInit.TOTP.Secret, "segredo TOTP antigo nunca na auditoria")
		assert.NotContains(t, r.MetadataJson, "otpauth://", "URI TOTP nunca na auditoria")
	}
	assert.Contains(t, actions, "user.password_reset")
	assert.Contains(t, actions, "user.totp_reset")

	auditKey, err := audit.DeriveKey(key)
	require.NoError(t, err)
	n, err := audit.Verify(ctx, st, auditKey)
	require.NoError(t, err, "cadeia de auditoria integra")
	assert.Equal(t, len(rows), n)
	for _, r := range rows {
		assert.True(t, strings.HasPrefix(r.Hash, audit.HMACPrefix), "registros de ordd auth devem ser assinados com HMAC")
	}
}
