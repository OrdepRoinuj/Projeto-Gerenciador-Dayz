//go:build windows

package main

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
)

func TestPrepareServiceAccess(t *testing.T) {
	dir := t.TempDir()
	depot := filepath.Join(t.TempDir(), "depot-fora") // fora do ORD_DATA_DIR: tambem recebe acesso
	cfg := &config.Config{DataDir: dir, DepotDir: depot, InstancesDir: filepath.Join(dir, "instances"), DBPath: filepath.Join(dir, "data", "ord.db")}
	configs := filepath.Join(cfg.InstancesDir, "chernarus_1", "configs")
	require.NoError(t, os.MkdirAll(configs, 0o750))
	svc := acl.ServiceSID("ToxicLoopZDaemon")
	var out bytes.Buffer

	err := prepareServiceAccess(cfg, &out)
	require.Error(t, err)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err), "sem chave o servico nem sobe")

	key, _ := secrets.GenerateKey()
	cfg.MasterKey = hex.EncodeToString(key)
	err = prepareServiceAccess(cfg, &out)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err), "chave so na variavel nao serve para o servico")
	cfg.MasterKey = ""

	require.NoError(t, secrets.WriteKey(secrets.Source{Kind: secrets.SourceDPAPI, Path: secrets.DPAPIPath(dir)}, key))
	require.NoError(t, prepareServiceAccess(cfg, &out))
	t.Log(out.String())
	for _, p := range []string{dir, depot, configs, secrets.DPAPIPath(dir)} {
		sddl, err := acl.Describe(p)
		require.NoError(t, err)
		assert.Contains(t, sddl, svc, p)
	}
	assert.Contains(t, out.String(), "ACL restrita reaplicada em 1 pasta(s)")
	assert.Equal(t, []string{dir, depot}, serviceDirs(cfg), "instancias e banco dentro do ORD_DATA_DIR nao se repetem")
}
