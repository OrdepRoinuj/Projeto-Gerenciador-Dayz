package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
