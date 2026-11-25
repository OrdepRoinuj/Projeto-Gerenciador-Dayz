package secrets_test

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
)

func TestRoundTrip(t *testing.T) {
	k, err := secrets.GenerateKey()
	require.NoError(t, err)
	b, err := secrets.NewBox(k)
	require.NoError(t, err)

	enc1, err := b.Encrypt("Abc123")
	require.NoError(t, err)
	enc2, err := b.Encrypt("Abc123")
	require.NoError(t, err)
	assert.NotEqual(t, enc1, enc2, "nonce aleatorio")

	plain, err := b.Decrypt(enc1)
	require.NoError(t, err)
	assert.Equal(t, "Abc123", plain)

	other, _ := secrets.GenerateKey()
	ob, _ := secrets.NewBox(other)
	_, err = ob.Decrypt(enc1)
	require.ErrorIs(t, err, secrets.ErrDecrypt)
	_, err = b.Decrypt("nao-base64!")
	require.ErrorIs(t, err, secrets.ErrDecrypt)
}

func TestLoadKey(t *testing.T) {
	k, _ := secrets.GenerateKey()
	dir := t.TempDir()

	hexFile := filepath.Join(dir, "master.key")
	require.NoError(t, os.WriteFile(hexFile, []byte(hex.EncodeToString(k)+"\n"), 0o600))
	got, err := secrets.LoadKey(hexFile, "")
	require.NoError(t, err)
	assert.Equal(t, k, got)

	rawFile := filepath.Join(dir, "raw.key")
	require.NoError(t, os.WriteFile(rawFile, k, 0o600))
	got, err = secrets.LoadKey(rawFile, "ignorado")
	require.NoError(t, err)
	assert.Equal(t, k, got, "arquivo tem precedencia")

	got, err = secrets.LoadKey("", hex.EncodeToString(k))
	require.NoError(t, err)
	assert.Equal(t, k, got)

	_, err = secrets.LoadKey("", "")
	require.ErrorIs(t, err, secrets.ErrNoKey)
	_, err = secrets.LoadKey("", "abcd")
	require.Error(t, err)
}

func TestRandomPassword(t *testing.T) {
	p, err := secrets.RandomPassword(24)
	require.NoError(t, err)
	assert.Len(t, p, 24)
	assert.Empty(t, strings.Trim(p, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"))
	q, _ := secrets.RandomPassword(24)
	assert.NotEqual(t, p, q)
}
