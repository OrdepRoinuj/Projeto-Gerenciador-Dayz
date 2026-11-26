//go:build windows

package secrets_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
)

func TestDPAPIKeyRoundTripAndPrecedence(t *testing.T) {
	data := t.TempDir()
	path := secrets.DPAPIPath(data)
	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	require.NoError(t, secrets.WriteKey(secrets.Source{Kind: secrets.SourceDPAPI, Path: path}, key))

	blob, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(blob), string(key), "o arquivo guarda o blob da DPAPI, nao a chave")
	sddl, err := acl.Describe(path)
	require.NoError(t, err)
	assert.Contains(t, sddl, "D:P")
	assert.NotContains(t, sddl, ";;;BU)", "Users sem acesso ao arquivo da chave")

	other := filepath.Join(t.TempDir(), "outra.key")
	require.NoError(t, os.WriteFile(other, []byte(strings.Repeat("cd", 32)), 0o600))
	got, src, err := secrets.Load(secrets.Sources{DPAPIFile: path, KeyFile: other})
	require.NoError(t, err)
	assert.Equal(t, key, got)
	assert.Equal(t, secrets.SourceDPAPI, src.Kind, "a DPAPI vem antes do ORD_MASTER_KEY_FILE (spec 3.6)")

	// sem o arquivo da DPAPI cai no arquivo comum
	got, src, err = secrets.Load(secrets.Sources{DPAPIFile: filepath.Join(data, "nao", "existe"), KeyFile: other})
	require.NoError(t, err)
	assert.Equal(t, secrets.SourceFile, src.Kind)
	assert.Len(t, got, secrets.KeySize)

	// blob alterado nao abre
	blob[len(blob)-1] ^= 0xFF
	require.NoError(t, os.WriteFile(path, blob, 0o600))
	_, _, err = secrets.Load(secrets.Sources{DPAPIFile: path})
	require.Error(t, err)
}

func TestRotateDPAPISource(t *testing.T) {
	ctx := context.Background()
	old, err := secrets.GenerateKey()
	require.NoError(t, err)
	st := seedDB(t, old)
	src := secrets.Source{Kind: secrets.SourceDPAPI, Path: secrets.DPAPIPath(t.TempDir())}
	require.NoError(t, secrets.WriteKey(src, old))

	n, err := secrets.Rotate(ctx, st.Write, src, old)
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	k, got, err := secrets.Load(secrets.Sources{DPAPIFile: src.Path})
	require.NoError(t, err)
	assert.Equal(t, src, got)
	assert.Equal(t, []string{"rcon-1", "entrada", "admin", "TOTPSEGREDO"}, plainOf(t, st, k))
	sddl, err := acl.Describe(src.Path)
	require.NoError(t, err)
	assert.Contains(t, sddl, acl.ServiceSID("ToxicLoopZDaemon"), "a ACL vale para o arquivo novo tambem")
}
