//go:build windows

// As regras sao do Windows Firewall (netsh); o firewall Linux entra na F4, fatia 3.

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
	lines, err := firewall.Sync(context.Background(), []dbq.Instance{inst()}, nil, run, false)
	require.NoError(t, err, "apagar regra inexistente nao e erro")
	assert.Len(t, ran, 4)
	assert.Contains(t, lines[1], `program=C:\ToxicLoopZ\instances\chernarus_1\server\DayZServer_x64.exe`)
	assert.Contains(t, lines[1], `name="ToxicLoopZ chernarus_1 jogo"`, "valores com espaco entre aspas")

	ran = nil
	_, err = firewall.Sync(context.Background(), []dbq.Instance{inst()}, nil, run, true)
	require.NoError(t, err)
	assert.Empty(t, ran, "dry-run nao executa nada")

	denied := func(_ context.Context, args []string) (string, error) {
		return "The requested operation requires elevation (Run as administrator).", errors.New("exit status 1")
	}
	_, err = firewall.Sync(context.Background(), []dbq.Instance{inst()}, nil, denied, false)
	require.ErrorIs(t, err, firewall.ErrNotElevated)

	ran = nil
	lines, err = firewall.Sync(context.Background(), []dbq.Instance{inst()}, []string{"velha", "chernarus_1"}, run, false)
	require.NoError(t, err)
	assert.Contains(t, lines[0], `name="ToxicLoopZ velha jogo"`, "regras de instancia excluida saem")
	assert.Contains(t, lines[1], `name="ToxicLoopZ velha RCon bloqueio"`)
	assert.Len(t, ran, 6, "2 remocoes de orfas + 4 da instancia viva (slug reaproveitado nao e orfao)")
}

func TestGenericRules(t *testing.T) {
	data := []byte(`[{"Name":"DayZ dedicated server","Program":"C:\\ToxicLoopZ\\instances\\chernarus_1\\server\\DayZServer_x64.exe","Action":"Allow","Direction":"Inbound","Enabled":"True","LocalPort":"Any"},
	{"Name":"ToxicLoopZ chernarus_1 jogo","Program":"C:\\ToxicLoopZ\\instances\\chernarus_1\\server\\DayZServer_x64.exe","Action":"Allow","Direction":"Inbound","Enabled":"True","LocalPort":"2302,2304,27016"},
	{"Name":"outro painel","Program":"C:\\Outro\\DayZServer_x64.exe","Action":"Allow","Direction":"Inbound","Enabled":"True","LocalPort":"Any"},
	{"Name":"desligada","Program":"C:\\ToxicLoopZ\\instances\\chernarus_1\\server\\DayZServer_x64.exe","Action":"Allow","Direction":"Inbound","Enabled":"False","LocalPort":"Any"}]`)
	rules, err := firewall.ParseAppRules(data)
	require.NoError(t, err)
	require.Len(t, rules, 4)
	gen := firewall.Generic(rules, []string{`c:\toxicloopz\instances\chernarus_1\server\DayZServer_x64.exe`})
	require.Len(t, gen, 1, "so a Allow habilitada sem porta do executavel gerenciado")
	assert.Equal(t, "DayZ dedicated server", gen[0].Name)

	one, err := firewall.ParseAppRules([]byte(`{"Name":"x","Program":"p","Action":"Allow","Direction":"Inbound","Enabled":"True","LocalPort":"Any"}`))
	require.NoError(t, err)
	assert.Len(t, one, 1, "ConvertTo-Json devolve objeto quando ha uma regra so")
}

func TestListAppRulesReadOnly(t *testing.T) {
	rules, err := firewall.ListAppRules(context.Background())
	require.NoError(t, err, "leitura sem elevacao")
	t.Logf("%d regra(s) de DayZServer_x64.exe no Windows Firewall", len(rules))
	for _, r := range rules {
		assert.NotEmpty(t, r.Program)
	}
}
