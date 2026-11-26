//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
)

// runOrddErr e o runOrdd com a mensagem de erro junto (quem imprime o erro e o main).
func runOrddErr(t *testing.T, stdin string, args ...string) (string, int) {
	t.Helper()
	var out bytes.Buffer
	root := newRoot(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	if err != nil {
		out.WriteString(err.Error())
	}
	return out.String(), cli.Code(err)
}

func noDaemon(t *testing.T) {
	t.Helper()
	orig := daemonRunning
	daemonRunning = func(context.Context) bool { return false }
	t.Cleanup(func() { daemonRunning = orig })
}

// opensDB confere que a chave da DPAPI abre os segredos do banco.
func opensDB(t *testing.T, dir string) (key []byte, n int) {
	t.Helper()
	key, src, err := secrets.Load(secrets.SourcesFor(dir, "", ""))
	require.NoError(t, err)
	require.Equal(t, secrets.SourceDPAPI, src.Kind)
	st, err := store.Open(context.Background(), filepath.Join(dir, "data", "ord.db"))
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	ok, n, err := secrets.Opens(context.Background(), st.Write, key)
	require.NoError(t, err)
	require.True(t, ok, "a chave da DPAPI abre os segredos do banco")
	return key, n
}

func TestSecretsInitMigratesAndRotates(t *testing.T) {
	noDaemon(t)
	dir := t.TempDir()
	key, _ := secrets.GenerateKey()
	t.Setenv("ORD_ENV", "development")
	t.Setenv("ORD_DATA_DIR", dir)
	t.Setenv("ORD_MASTER_KEY", hex.EncodeToString(key))
	t.Setenv("ORD_JWT_SECRET", strings.Repeat("s", 32))
	_, code := runOrdd(t, "", "migrate", "up")
	require.Zero(t, code)
	out, code := runOrdd(t, "senha-do-dono-123\n", "auth", "init-owner", "--username", "dono", "--password-stdin")
	require.Zero(t, code, out) // grava o segredo TOTP cifrado com a chave da variavel

	out, code = runOrdd(t, "", "secrets", "init")
	require.Zero(t, code, out)
	assert.Contains(t, out, "chave atual (env) protegida pela DPAPI")
	_, code = runOrdd(t, "", "secrets", "init")
	assert.Equal(t, cli.ExitConflict, code, "nunca sobrescreve a chave")

	// sem a variavel o banco abre pela DPAPI, com a mesma chave migrada
	t.Setenv("ORD_MASTER_KEY", "")
	got, n := opensDB(t, dir)
	assert.Equal(t, key, got)
	assert.Equal(t, 1, n)

	_, code = runOrdd(t, "", "secrets", "rotate-master-key")
	assert.Equal(t, cli.ExitUsage, code, "exige --yes")
	out, code = runOrdd(t, "", "secrets", "rotate-master-key", "--yes")
	require.Zero(t, code, out)
	assert.Contains(t, out, "1 segredo(s) recifrado(s)")
	rotated, _ := opensDB(t, dir)
	assert.NotEqual(t, key, rotated)

	// o daemon continua usando a chave nova: um comando que cifra e outro que le funcionam
	out, code = runOrdd(t, "senha-do-mod-1234\n", "auth", "user-add", "--username", "mod", "--password-stdin")
	require.Zero(t, code, out)
	_, n = opensDB(t, dir)
	assert.Equal(t, 2, n)

	daemonRunning = func(context.Context) bool { return true }
	out, code = runOrddErr(t, "", "secrets", "rotate-master-key", "--yes")
	assert.Equal(t, cli.ExitPrecondition, code, out)
	assert.Contains(t, out, "pare o servico")
}

func TestSecretsInitRefusesToOrphanSecrets(t *testing.T) {
	noDaemon(t)
	dir := t.TempDir()
	key, _ := secrets.GenerateKey()
	t.Setenv("ORD_ENV", "development")
	t.Setenv("ORD_DATA_DIR", dir)
	t.Setenv("ORD_MASTER_KEY", hex.EncodeToString(key))
	t.Setenv("ORD_JWT_SECRET", strings.Repeat("s", 32))
	_, code := runOrdd(t, "", "migrate", "up")
	require.Zero(t, code)
	_, code = runOrdd(t, "senha-do-dono-123\n", "auth", "init-owner", "--username", "dono", "--password-stdin")
	require.Zero(t, code)

	t.Setenv("ORD_MASTER_KEY", "")
	out, code := runOrddErr(t, "", "secrets", "init")
	assert.Equal(t, cli.ExitPrecondition, code, out)
	assert.Contains(t, out, "uma chave nova os perderia")
	assert.NoFileExists(t, secrets.DPAPIPath(dir))

	// chave errada configurada: tambem recusa
	other, _ := secrets.GenerateKey()
	t.Setenv("ORD_MASTER_KEY", hex.EncodeToString(other))
	out, code = runOrdd(t, "", "secrets", "init")
	assert.Equal(t, cli.ExitPrecondition, code, out)
	assert.NoFileExists(t, secrets.DPAPIPath(dir))
}

func TestSecretsInitFreshInstall(t *testing.T) {
	noDaemon(t)
	dir := t.TempDir()
	t.Setenv("ORD_ENV", "development")
	t.Setenv("ORD_DATA_DIR", dir)
	t.Setenv("ORD_MASTER_KEY", "")
	out, code := runOrdd(t, "", "secrets", "init")
	require.Zero(t, code, out)
	assert.Contains(t, out, "chave mestra nova gerada")
	k, src, err := secrets.Load(secrets.SourcesFor(dir, "", ""))
	require.NoError(t, err)
	assert.Equal(t, secrets.SourceDPAPI, src.Kind)
	assert.Len(t, k, secrets.KeySize)
}

// Copia de seguranca e restauracao: o servidor "some" (o master.key.dpapi se perde) e a copia
// exportada devolve o acesso aos segredos do banco.
func TestSecretsExportAndRestore(t *testing.T) {
	noDaemon(t)
	dir := t.TempDir()
	t.Setenv("ORD_ENV", "development")
	t.Setenv("ORD_DATA_DIR", dir)
	t.Setenv("ORD_MASTER_KEY", "")
	t.Setenv("ORD_JWT_SECRET", strings.Repeat("s", 32))
	_, code := runOrdd(t, "", "migrate", "up")
	require.Zero(t, code)
	_, code = runOrdd(t, "", "secrets", "init")
	require.Zero(t, code)
	out, code := runOrdd(t, "senha-do-dono-123\n", "auth", "init-owner", "--username", "dono", "--password-stdin")
	require.Zero(t, code, out)
	original, n := opensDB(t, dir)
	require.Equal(t, 1, n)

	backup := filepath.Join(t.TempDir(), "chave-toxicloopz.txt")
	out, code = runOrddErr(t, "", "secrets", "export", "--out", backup)
	assert.Equal(t, cli.ExitUsage, code, "exige --yes: %s", out)
	assert.NoFileExists(t, backup)
	_, code = runOrddErr(t, "", "secrets", "export", "--yes")
	assert.Equal(t, cli.ExitUsage, code, "exige --out: a chave nunca vai para a tela")

	out, code = runOrdd(t, "", "secrets", "export", "--out", backup, "--yes")
	require.Zero(t, code, out)
	assert.NotContains(t, out, hex.EncodeToString(original), "a chave nao aparece na saida")
	data, err := os.ReadFile(backup)
	require.NoError(t, err)
	assert.Equal(t, hex.EncodeToString(original)+"\n", string(data))
	sddl, err := acl.Describe(backup)
	require.NoError(t, err)
	assert.NotContains(t, sddl, ";;;BU)", "a copia tem a ACL restrita da chave")

	_, code = runOrddErr(t, "", "secrets", "export", "--out", backup, "--yes")
	assert.Equal(t, cli.ExitConflict, code, "nunca sobrescreve")

	// "servidor perdido": sem o master.key.dpapi o banco nao abre mais
	require.NoError(t, os.Remove(secrets.DPAPIPath(dir)))
	_, _, err = secrets.Load(secrets.SourcesFor(dir, "", ""))
	require.ErrorIs(t, err, secrets.ErrNoKey)

	// restauracao pela copia: ORD_MASTER_KEY_FILE + secrets init
	t.Setenv("ORD_MASTER_KEY_FILE", backup)
	out, code = runOrdd(t, "", "secrets", "init")
	require.Zero(t, code, out)
	assert.Contains(t, out, "chave atual (file) protegida pela DPAPI")
	t.Setenv("ORD_MASTER_KEY_FILE", "")
	restored, n := opensDB(t, dir)
	assert.Equal(t, original, restored)
	assert.Equal(t, 1, n, "o segredo TOTP volta a abrir")

	st, err := store.Open(context.Background(), filepath.Join(dir, "data", "ord.db"))
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	var actions []string
	rows, err := st.Read.Query(`SELECT action FROM audit_logs ORDER BY id`)
	require.NoError(t, err)
	for rows.Next() {
		var a string
		require.NoError(t, rows.Scan(&a))
		actions = append(actions, a)
	}
	require.NoError(t, rows.Err())
	assert.Contains(t, actions, "secrets.export", "a copia fica auditada")
}
