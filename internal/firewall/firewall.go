// Package firewall alinha as regras do Windows Firewall as portas do banco (spec §4.2, §3.6).
// Exige console elevado; o daemon em execucao nunca altera regras.
package firewall

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/platform"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Prefix identifica as regras do ToxicLoopZ.
const Prefix = "ToxicLoopZ"

// Rule e uma regra de entrada.
type Rule struct {
	Name     string
	Action   string // allow ou block
	Ports    []int
	Program  string // vazio = qualquer programa
	Protocol string
	RemoteIP string // vazio = qualquer origem; "localsubnet" = so a rede local
}

// RulesFor monta as regras de uma instancia:
//  1. Allow UDP so em P, P+2 e query, restrita ao DayZServer_x64.exe da instancia (nunca "programa inteiro");
//  2. Block UDP explicito na porta RCon, em todos os perfis: no Windows Firewall um Block vence qualquer
//     Allow, o que neutraliza regras genericas criadas pelo prompt do Windows ou por outros paineis.
func RulesFor(inst dbq.Instance) []Rule {
	exe := platform.ServerPath(inst.RootPath)
	return []Rule{
		{Name: fmt.Sprintf("%s %s jogo", Prefix, inst.ID), Action: "allow", Protocol: "UDP",
			Ports: []int{int(inst.GamePort), int(inst.GamePort) + 2, int(inst.QueryPort)}, Program: exe},
		{Name: fmt.Sprintf("%s %s RCon bloqueio", Prefix, inst.ID), Action: "block", Protocol: "UDP",
			Ports: []int{int(inst.RconPort)}},
	}
}

func joinPorts(ps []int) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = strconv.Itoa(p)
	}
	return strings.Join(s, ",")
}

// Commands devolve os comandos netsh: apaga a regra de mesmo nome e recria. Os argumentos do netsh
// nao dependem do idioma do Windows.
func Commands(rules []Rule) [][]string {
	var out [][]string
	for _, r := range rules {
		out = append(out, []string{"advfirewall", "firewall", "delete", "rule", "name=" + r.Name})
		add := []string{"advfirewall", "firewall", "add", "rule", "name=" + r.Name, "dir=in", "action=" + r.Action,
			"protocol=" + r.Protocol, "localport=" + joinPorts(r.Ports), "profile=any", "enable=yes"}
		if r.Program != "" {
			add = append(add, "program="+r.Program)
		}
		if r.RemoteIP != "" {
			add = append(add, "remoteip="+r.RemoteIP)
		}
		out = append(out, add)
	}
	return out
}

// Runner executa um comando netsh e devolve a saida.
type Runner func(ctx context.Context, args []string) (string, error)

// Netsh executa netsh.exe.
func Netsh(ctx context.Context, args []string) (string, error) {
	out, err := exec.CommandContext(ctx, "netsh", args...).CombinedOutput() //nolint:gosec // binario fixo; argumentos montados por Commands
	return string(out), err
}

// ErrNotElevated indica falta de privilegio administrativo.
var ErrNotElevated = errors.New("firewall: precisa de console elevado (Executar como administrador)")

// OrphanCommands apaga as regras de instancias ja excluidas (pelo nome, independente do idioma).
func OrphanCommands(deleted []string) [][]string {
	var out [][]string
	for _, id := range deleted {
		for _, suffix := range []string{"jogo", "RCon bloqueio"} {
			out = append(out, []string{"advfirewall", "firewall", "delete", "rule", fmt.Sprintf("name=%s %s %s", Prefix, id, suffix)})
		}
	}
	return out
}

// Sync aplica as regras de todas as instancias e remove as de instancias excluidas (deleted).
// Com dryRun so devolve os comandos.
func Sync(ctx context.Context, insts []dbq.Instance, deleted []string, run Runner, dryRun bool) ([]string, error) {
	var applied []string
	live := map[string]bool{}
	for _, i := range insts {
		live[i.ID] = true
	}
	var orphans []string
	for _, id := range deleted {
		if !live[id] { // slug reaproveitado por uma instancia nova: as regras dela sao recriadas abaixo
			orphans = append(orphans, id)
		}
	}
	for _, args := range OrphanCommands(orphans) {
		applied = append(applied, "netsh "+quoteArgs(args))
		if !dryRun {
			_, _ = run(ctx, args) // regra inexistente nao e erro
		}
	}
	for _, inst := range insts {
		for i, args := range Commands(RulesFor(inst)) {
			line := "netsh " + quoteArgs(args)
			applied = append(applied, line)
			if dryRun {
				continue
			}
			out, err := run(ctx, args)
			isDelete := i%2 == 0
			if err != nil && !isDelete { // apagar regra inexistente nao e erro
				if strings.Contains(strings.ToLower(out), "elev") || strings.Contains(out, "(Run as administrator)") ||
					strings.Contains(strings.ToLower(out), "administrador") {
					return applied, ErrNotElevated
				}
				return applied, fmt.Errorf("firewall: %s: %w: %s", line, err, strings.TrimSpace(out))
			}
		}
	}
	return applied, nil
}

// APIRuleName e a regra do painel web (spec 15.6, W4.7).
const APIRuleName = Prefix + " painel web"

// APIRule monta a regra do painel quando ORD_API_BIND sai do loopback: TCP so na porta da API, so
// para o ordd e so a partir da rede local (remoteip=localsubnet). Para a internet o caminho e tunel ou
// proxy em 127.0.0.1 (spec 3.4), que nao precisa de regra. ok=false: a API esta so no loopback.
func APIRule(bind, exe string) (Rule, bool, error) {
	host, port, err := net.SplitHostPort(bind)
	if err != nil {
		return Rule{}, false, fmt.Errorf("firewall: ORD_API_BIND %q invalido: %w", bind, err)
	}
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return Rule{}, false, nil
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return Rule{}, false, fmt.Errorf("firewall: porta invalida em ORD_API_BIND %q", bind)
	}
	return Rule{Name: APIRuleName, Action: "allow", Protocol: "TCP", Ports: []int{p}, Program: exe, RemoteIP: "localsubnet"}, true, nil
}

// SyncAPI cria (ou, com api nil, apaga) a regra do painel.
func SyncAPI(ctx context.Context, api *Rule, run Runner, dryRun bool) ([]string, error) {
	if api == nil {
		args := []string{"advfirewall", "firewall", "delete", "rule", "name=" + APIRuleName}
		if !dryRun {
			_, _ = run(ctx, args) // regra inexistente nao e erro
		}
		return []string{"netsh " + quoteArgs(args)}, nil
	}
	var applied []string
	for i, args := range Commands([]Rule{*api}) {
		line := "netsh " + quoteArgs(args)
		applied = append(applied, line)
		if dryRun {
			continue
		}
		out, err := run(ctx, args)
		if err != nil && i%2 == 1 { // apagar regra inexistente nao e erro
			if strings.Contains(strings.ToLower(out), "elev") || strings.Contains(strings.ToLower(out), "administrador") {
				return applied, ErrNotElevated
			}
			return applied, fmt.Errorf("firewall: %s: %w: %s", line, err, strings.TrimSpace(out))
		}
	}
	return applied, nil
}

func quoteArgs(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, " \t") {
			k, v, ok := strings.Cut(a, "=")
			if ok {
				a = k + "=\"" + v + "\""
			} else {
				a = "\"" + a + "\""
			}
		}
		q[i] = a
	}
	return strings.Join(q, " ")
}
