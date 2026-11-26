package secrets_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
)

// seedDB cria um banco com os quatro tipos de segredo cifrados com key.
func seedDB(t *testing.T, key []byte) *store.Store {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	box, err := secrets.NewBox(key)
	require.NoError(t, err)
	enc := func(s string) string {
		v, err := box.Encrypt(s)
		require.NoError(t, err)
		return v
	}
	_, err = st.Write.Exec(`INSERT INTO instances (id, name, root_path, mission_template, mission_folder, port_slot, game_port, query_port, rcon_port, rcon_password_enc, created_at, updated_at)
		VALUES ('chernarus_1','C','/x','t','f',0,2302,27016,2310,?,1,1)`, enc("rcon-1"))
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO instance_server_cfg (instance_id, hostname, password_enc, admin_password_enc) VALUES ('chernarus_1','h',?,?)`, enc("entrada"), enc("admin"))
	require.NoError(t, err)
	_, err = st.Write.Exec(`INSERT INTO users (id, username, password_hash, totp_secret_enc, created_at) VALUES ('u1','dono','x',?,1)`, enc("TOTPSEGREDO"))
	require.NoError(t, err)
	return st
}

func plainOf(t *testing.T, st *store.Store, key []byte) []string {
	t.Helper()
	box, err := secrets.NewBox(key)
	require.NoError(t, err)
	var a, b, c, d string
	require.NoError(t, st.Read.QueryRow(`SELECT i.rcon_password_enc, s.password_enc, s.admin_password_enc, u.totp_secret_enc
		FROM instances i JOIN instance_server_cfg s ON s.instance_id = i.id, users u`).Scan(&a, &b, &c, &d))
	var out []string
	for _, v := range []string{a, b, c, d} {
		p, err := box.Decrypt(v)
		if err != nil {
			return nil
		}
		out = append(out, p)
	}
	return out
}

func TestRotateMasterKeyFileSource(t *testing.T) {
	ctx := context.Background()
	old, err := secrets.GenerateKey()
	require.NoError(t, err)
	st := seedDB(t, old)
	keyPath := filepath.Join(t.TempDir(), "master.key")
	src := secrets.Source{Kind: secrets.SourceFile, Path: keyPath}
	require.NoError(t, secrets.WriteKey(src, old))

	n, err := secrets.Rotate(ctx, st.Write, src, old)
	require.NoError(t, err)
	assert.Equal(t, 4, n, "as quatro colunas *_enc")

	newKey, got, err := secrets.Load(secrets.Sources{KeyFile: keyPath})
	require.NoError(t, err)
	assert.Equal(t, src, got)
	assert.NotEqual(t, old, newKey)
	assert.Equal(t, []string{"rcon-1", "entrada", "admin", "TOTPSEGREDO"}, plainOf(t, st, newKey))
	assert.Nil(t, plainOf(t, st, old), "a chave antiga nao abre mais nada")
	assert.NoFileExists(t, keyPath+secrets.PendingSuffix)
}

func TestRotateAbortsOnForeignValue(t *testing.T) {
	ctx := context.Background()
	old, err := secrets.GenerateKey()
	require.NoError(t, err)
	st := seedDB(t, old)
	other, err := secrets.GenerateKey()
	require.NoError(t, err)
	ob, err := secrets.NewBox(other)
	require.NoError(t, err)
	bad, err := ob.Encrypt("de outra chave")
	require.NoError(t, err)
	_, err = st.Write.Exec(`UPDATE users SET totp_secret_enc = ?`, bad)
	require.NoError(t, err)

	keyPath := filepath.Join(t.TempDir(), "master.key")
	src := secrets.Source{Kind: secrets.SourceFile, Path: keyPath}
	require.NoError(t, secrets.WriteKey(src, old))
	_, err = secrets.Rotate(ctx, st.Write, src, old)
	require.ErrorContains(t, err, "users.totp_secret_enc")

	k, _, err := secrets.Load(secrets.Sources{KeyFile: keyPath})
	require.NoError(t, err)
	assert.Equal(t, old, k, "a chave nao muda")
	assert.NoFileExists(t, keyPath+secrets.PendingSuffix)
	ok, _, err := secrets.Opens(ctx, st.Write, old)
	require.NoError(t, err)
	assert.False(t, ok, "o valor estranho continua la; os demais seguem com a chave antiga")
	box, _ := secrets.NewBox(old)
	var rc string
	require.NoError(t, st.Read.QueryRow(`SELECT rcon_password_enc FROM instances`).Scan(&rc))
	p, err := box.Decrypt(rc)
	require.NoError(t, err)
	assert.Equal(t, "rcon-1", p, "transacao desfeita")

	_, err = secrets.Rotate(ctx, st.Write, secrets.Source{Kind: secrets.SourceEnv}, old)
	require.Error(t, err, "variavel de ambiente nao rotaciona")
}

func TestResumeInterruptedRotation(t *testing.T) {
	ctx := context.Background()
	old, err := secrets.GenerateKey()
	require.NoError(t, err)
	st := seedDB(t, old)
	keyPath := filepath.Join(t.TempDir(), "master.key")
	src := secrets.Source{Kind: secrets.SourceFile, Path: keyPath}
	require.NoError(t, secrets.WriteKey(src, old))
	newKey, err := secrets.GenerateKey()
	require.NoError(t, err)
	pending := secrets.Source{Kind: secrets.SourceFile, Path: keyPath + secrets.PendingSuffix}

	// queda antes de confirmar a transacao: o banco segue com a chave antiga
	require.NoError(t, secrets.WriteKey(pending, newKey))
	_, _, err = secrets.Load(secrets.Sources{KeyFile: keyPath})
	require.ErrorIs(t, err, secrets.ErrRotationPending, "nao abre o daemon no meio da rotacao")
	msg, err := secrets.ResumeRotation(ctx, st.Write, src)
	require.NoError(t, err)
	assert.Contains(t, msg, "desfeita")
	k, _, err := secrets.Load(secrets.Sources{KeyFile: keyPath})
	require.NoError(t, err)
	assert.Equal(t, old, k)

	// queda depois de confirmar e antes da troca do arquivo: conclui com a chave nova
	require.NoError(t, secrets.WriteKey(pending, newKey))
	_, err = secrets.Reencrypt(ctx, st.Write, old, newKey)
	require.NoError(t, err)
	msg, err = secrets.ResumeRotation(ctx, st.Write, src)
	require.NoError(t, err)
	assert.Contains(t, msg, "concluida")
	k, _, err = secrets.Load(secrets.Sources{KeyFile: keyPath})
	require.NoError(t, err)
	assert.Equal(t, newKey, k)
	assert.Equal(t, []string{"rcon-1", "entrada", "admin", "TOTPSEGREDO"}, plainOf(t, st, newKey))

	_, err = secrets.ResumeRotation(ctx, st.Write, src)
	require.Error(t, err, "sem rotacao pendente")
	_ = os.Remove(keyPath)
}
