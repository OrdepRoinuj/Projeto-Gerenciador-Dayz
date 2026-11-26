package firewall_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/firewall"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

func inst() dbq.Instance {
	return dbq.Instance{ID: "chernarus_1", RootPath: filepath.Join(`C:\ToxicLoopZ\instances`, "chernarus_1"),
		GamePort: 2302, QueryPort: 27016, RconPort: 2310}
}

func TestRulesAndCommands(t *testing.T) {
	rules := firewall.RulesFor(inst())
	require.Len(t, rules, 2)
	assert.Equal(t, "allow", rules[0].Action)
	assert.Equal(t, []int{2302, 2304, 27016}, rules[0].Ports, "so P, P+2 e query; P+1, P+3 e P+4 ficam fechadas")
	assert.Equal(t, `C:\ToxicLoopZ\instances\chernarus_1\server\DayZServer_x64.exe`, rules[0].Program, "Allow amarrado ao executavel")
	assert.Equal(t, "block", rules[1].Action)
	assert.Equal(t, []int{2310}, rules[1].Ports)
	assert.Empty(t, rules[1].Program, "o Block vale para qualquer programa")

	cmds := firewall.Commands(rules)
	require.Len(t, cmds, 4)
	assert.Equal(t, []string{"advfirewall", "firewall", "delete", "rule", "name=ToxicLoopZ chernarus_1 jogo"}, cmds[0])
	add := strings.Join(cmds[1], " ")
	for _, want := range []string{"dir=in", "action=allow", "protocol=UDP", "localport=2302,2304,27016", "profile=any", "program="} {
		assert.Contains(t, add, want)
	}
	assert.Contains(t, strings.Join(cmds[3], " "), "action=block")
}

func TestSync(t *testing.T) {
	var ran [][]string
	run := func(_ context.Context, args []string) (string, error) {
		ran = append(ran, args)
		if args[2] == "delete" {
			return "No rules match the specified criteria.", errors.New("exit status 1")
		}
		return "Ok.", nil
	}
	lines, err := firewall.Sync(context.Background(), []dbq.Instance{inst()}, run, false)
	require.NoError(t, err, "apagar regra inexistente nao e erro")
	assert.Len(t, ran, 4)
	assert.Contains(t, lines[1], `program=C:\ToxicLoopZ\instances\chernarus_1\server\DayZServer_x64.exe`)
	assert.Contains(t, lines[1], `name="ToxicLoopZ chernarus_1 jogo"`, "valores com espaco entre aspas")

	ran = nil
	_, err = firewall.Sync(context.Background(), []dbq.Instance{inst()}, run, true)
	require.NoError(t, err)
	assert.Empty(t, ran, "dry-run nao executa nada")

	denied := func(_ context.Context, args []string) (string, error) {
		return "The requested operation requires elevation (Run as administrator).", errors.New("exit status 1")
	}
	_, err = firewall.Sync(context.Background(), []dbq.Instance{inst()}, denied, false)
	require.ErrorIs(t, err, firewall.ErrNotElevated)
}
