package firewall_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/firewall"
)

func TestAPIRuleOnlyOffLoopbackAndOnlyLocalSubnet(t *testing.T) {
	for _, bind := range []string{"127.0.0.1:8740", "localhost:8740", "[::1]:8740"} {
		_, ok, err := firewall.APIRule(bind, `C:\Program Files\ToxicLoopZ\ordd.exe`)
		require.NoError(t, err, bind)
		assert.False(t, ok, "loopback (ou tunel/proxy local) nao precisa de regra: %s", bind)
	}
	r, ok, err := firewall.APIRule("0.0.0.0:8740", `C:\Program Files\ToxicLoopZ\ordd.exe`)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, firewall.Rule{Name: "ToxicLoopZ painel web", Action: "allow", Protocol: "TCP", Ports: []int{8740},
		Program: `C:\Program Files\ToxicLoopZ\ordd.exe`, RemoteIP: "localsubnet"}, r)

	add := firewall.Commands([]firewall.Rule{r})[1]
	assert.Contains(t, add, "remoteip=localsubnet", "so a rede local, nunca a internet")
	assert.Contains(t, add, "protocol=TCP")
	assert.Contains(t, add, "localport=8740")

	_, _, err = firewall.APIRule("sem-porta", "x")
	require.Error(t, err)
	_, _, err = firewall.APIRule("0.0.0.0:99999", "x")
	require.Error(t, err)
}

func TestSyncAPI(t *testing.T) {
	var calls []string
	run := func(_ context.Context, args []string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		if args[2] == "delete" {
			return "No rules match", errors.New("exit 1") // apagar regra inexistente nao e erro
		}
		return "Ok.", nil
	}
	r, _, _ := firewall.APIRule("0.0.0.0:8740", `C:\ordd.exe`)
	lines, err := firewall.SyncAPI(context.Background(), &r, run, false)
	require.NoError(t, err)
	require.Len(t, calls, 2)
	assert.Contains(t, lines[1], `remoteip=localsubnet`)

	calls = nil
	lines, err = firewall.SyncAPI(context.Background(), nil, run, false)
	require.NoError(t, err, "API so no loopback: a regra sai, inexistente ou nao")
	assert.Equal(t, []string{`advfirewall firewall delete rule name=ToxicLoopZ painel web`}, calls)
	assert.Contains(t, lines[0], `name="ToxicLoopZ painel web"`)

	denied := func(_ context.Context, args []string) (string, error) {
		if args[2] == "add" {
			return "The requested operation requires elevation (Run as administrator).", errors.New("exit 1")
		}
		return "", nil
	}
	_, err = firewall.SyncAPI(context.Background(), &r, denied, false)
	require.ErrorIs(t, err, firewall.ErrNotElevated)

	calls = nil
	_, err = firewall.SyncAPI(context.Background(), &r, run, true)
	require.NoError(t, err)
	assert.Empty(t, calls, "dry-run nao executa nada")
}
