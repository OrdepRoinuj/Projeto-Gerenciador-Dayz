package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
)

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	dir := t.TempDir()
	c, err := config.Load(nil, envOf(map[string]string{"ORD_DATA_DIR": dir}))
	require.NoError(t, err)
	assert.Equal(t, "production", c.Env)
	assert.Equal(t, filepath.Join(dir, "data", "ord.db"), c.DBPath)
	assert.Equal(t, filepath.Join(dir, "instances"), c.InstancesDir)
	assert.Equal(t, 90*time.Second, c.ShutdownTimeout)
	assert.Equal(t, 600*time.Second, c.ReadyTimeout)
	assert.Equal(t, config.SlotPorts{Game: 2402, Query: 27026, RCon: 2410}, c.Ports.ForSlot(1))
	assert.Equal(t, "none", c.TrustedProxy)
	assert.Empty(t, c.ConfigFile)
}

func TestPrecedenceFlagEnvFileDefault(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "config"), 0o750))
	toml := "shutdown_timeout_sec = 120\nready_timeout_sec = 300\nlog_level = \"warn\"\nport_max_slots = 5\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config", "ord.toml"), []byte(toml), 0o600))

	fs := pflag.NewFlagSet("t", pflag.ContinueOnError)
	config.RegisterFlags(fs)
	require.NoError(t, fs.Parse([]string{"--log-level", "debug"}))

	c, err := config.Load(fs, envOf(map[string]string{
		"ORD_DATA_DIR":          dir,
		"ORD_READY_TIMEOUT_SEC": "900", // ambiente vence o arquivo
	}))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "config", "ord.toml"), c.ConfigFile)
	assert.Equal(t, 120*time.Second, c.ShutdownTimeout, "arquivo vence o padrao")
	assert.Equal(t, 900*time.Second, c.ReadyTimeout, "ambiente vence o arquivo")
	assert.Equal(t, "debug", c.LogLevel, "flag vence tudo")
	assert.Equal(t, 5, c.Ports.MaxSlots)
}

func TestUnknownKeyInFileIsRejected(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "ord.toml")
	require.NoError(t, os.WriteFile(f, []byte("shutdwon_timeout_sec = 60\n"), 0o600))
	_, err := config.Load(nil, envOf(map[string]string{"ORD_DATA_DIR": dir, "ORD_CONFIG_FILE": f}))
	require.ErrorIs(t, err, config.ErrInvalid)
	assert.Contains(t, err.Error(), "shutdwon_timeout_sec")
}

func TestExplicitMissingFileIsError(t *testing.T) {
	dir := t.TempDir()
	_, err := config.Load(nil, envOf(map[string]string{"ORD_DATA_DIR": dir, "ORD_CONFIG_FILE": filepath.Join(dir, "nao.toml")}))
	require.ErrorIs(t, err, config.ErrInvalid)
}

func TestValidation(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]map[string]string{
		"shutdown abaixo de 30":       {"ORD_SHUTDOWN_TIMEOUT_SEC": "20"},
		"shutdown acima de 240":       {"ORD_SHUTDOWN_TIMEOUT_SEC": "300"},
		"chave mestra em producao":    {"ORD_MASTER_KEY": "00"},
		"rcon na faixa do motor":      {"ORD_PORT_RCON_OFFSET": "2"},
		"query colide com game":       {"ORD_PORT_BASE_QUERY": "2402", "ORD_PORT_STRIDE_QUERY": "100"}, // T-8
		"stride pequeno sobrepoe":     {"ORD_PORT_STRIDE_GAME": "3"},
		"env desconhecido":            {"ORD_ENV": "staging"},
		"formato de log desconhecido": {"ORD_LOG_FORMAT": "xml"},
		"trusted proxy invalido":      {"ORD_TRUSTED_PROXY": "nginx"},
	}
	for name, env := range cases {
		env["ORD_DATA_DIR"] = dir
		_, err := config.Load(nil, envOf(env))
		require.ErrorIs(t, err, config.ErrInvalid, name)
	}

	for _, mode := range []string{"none", "cloudflare", "xff", "CLOUDFLARE", "XFF"} {
		c, err := config.Load(nil, envOf(map[string]string{"ORD_DATA_DIR": dir, "ORD_TRUSTED_PROXY": mode}))
		require.NoError(t, err, mode)
		assert.Equal(t, strings.ToLower(mode), c.TrustedProxy)
	}

	_, err := config.Load(nil, envOf(map[string]string{"ORD_DATA_DIR": "relativo"}))
	require.ErrorIs(t, err, config.ErrInvalid, "data dir relativo")

	c, err := config.Load(nil, envOf(map[string]string{"ORD_DATA_DIR": dir, "ORD_ENV": "development", "ORD_MASTER_KEY": "00"}))
	require.NoError(t, err, "chave em ambiente e aceita em development")
	assert.True(t, c.Development())
}

func TestSlotPortsAll(t *testing.T) {
	sp := config.SlotPorts{Game: 2302, Query: 27016, RCon: 2310}
	assert.Equal(t, []int{2302, 2303, 2304, 2305, 2306, 27016, 2310}, sp.All())
}
