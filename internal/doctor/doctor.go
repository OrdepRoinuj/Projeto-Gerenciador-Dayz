// Package doctor verifica a saude da instalacao (spec §6.2 "ordd doctor"): chave mestra, banco,
// cadeia de auditoria, SteamCMD, disco, e por instancia binarios, junctions, portas, sinais de outro
// gerenciador e messages.xml. Roda direto no ordd, sem depender do daemon estar no ar.
package doctor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/firewall"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/netcheck"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/platform"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Niveis.
const (
	OK    = "ok"
	Warn  = "warn"
	Error = "error"
	Fixed = "fixed"
)

// Finding e um resultado de verificacao.
type Finding struct {
	Level    string `json:"level"`
	Check    string `json:"check"`
	Instance string `json:"instance,omitempty"`
	Message  string `json:"message"`
}

// Options controla a execucao.
type Options struct {
	Fix bool // recria junctions quebradas de instancias paradas
	// ListRules le as regras do Windows Firewall; nil usa firewall.ListAppRules (so leitura).
	ListRules func(ctx context.Context) ([]firewall.AppRule, error)
	// PausedSubsystems devolve os subsistemas pausados em memoria no ordd ativo (CR-001 §12.9).
	PausedSubsystems func(ctx context.Context) ([]string, error)
}

// Run executa todas as verificacoes.
func Run(ctx context.Context, cfg *config.Config, st *store.Store, opt Options) []Finding {
	var out []Finding
	add := func(level, check, inst, format string, a ...any) {
		out = append(out, Finding{Level: level, Check: check, Instance: inst, Message: fmt.Sprintf(format, a...)})
	}

	masterKey, src, err := secrets.Load(secrets.SourcesFor(cfg.DataDir, cfg.MasterKeyFile, cfg.MasterKey))
	if err != nil {
		add(Error, "master_key", "", "%v", err)
	} else {
		where := src.Kind
		if src.Path != "" {
			where += " " + src.Path
		}
		add(OK, "master_key", "", "chave mestra carregada (%s)", where)
		if src.Kind != secrets.SourceDPAPI && secrets.DPAPIAvailable {
			add(Warn, "master_key", "", "a chave nao esta protegida pela DPAPI: rode 'ordd secrets init' para migrar (spec 3.6)")
		}
	}

	pending := 0
	if status, err := st.Status(ctx); err != nil {
		add(Error, "migrations", "", "%v", err)
	} else {
		for _, m := range status {
			if !m.Applied {
				pending++
			}
		}
		if pending > 0 {
			add(Error, "migrations", "", "%d migracao(oes) pendente(s): rode 'ordd migrate up'", pending)
		} else {
			add(OK, "migrations", "", "banco atualizado")
		}
	}
	if pending > 0 {
		return out // sem o esquema completo as demais consultas falham
	}

	var auditKey []byte
	if len(masterKey) > 0 {
		auditKey, _ = audit.DeriveKey(masterKey)
	}
	if n, err := audit.Verify(ctx, st, auditKey); err != nil {
		add(Error, "audit_chain", "", "%v", err)
	} else {
		add(OK, "audit_chain", "", "cadeia de auditoria integra (%d linhas)", n)
	}

	if _, err := os.Stat(cfg.SteamCMDPath); err != nil {
		add(Warn, "steamcmd", "", "SteamCMD nao encontrado em %s (ORD_STEAMCMD_PATH): deploy e mods nao funcionam", cfg.SteamCMDPath)
	} else {
		add(OK, "steamcmd", "", "SteamCMD em %s", cfg.SteamCMDPath)
	}

	if open, who, err := acl.OpenToUsers(cfg.DataDir); err == nil {
		if open {
			add(Warn, "data_dir_acl", "", "%s esta aberto a contas comuns (%s): qualquer usuario local le o ord.toml e troca o que o servico executa; rode 'ordd service install' num console elevado para restringir", cfg.DataDir, strings.Join(who, ", "))
		} else {
			add(OK, "data_dir_acl", "", "%s restrito a administradores e ao servico", cfg.DataDir)
		}
	}

	if free, total, err := diskFree(cfg.DataDir); err == nil && total > 0 {
		pct := float64(free) / float64(total) * 100
		level := OK
		if pct < 10 {
			level = Warn
		}
		add(level, "disk", "", "%.1f%% livre em %s (%.1f GB)", pct, cfg.DataDir, float64(free)/(1<<30))
	}

	if opt.PausedSubsystems != nil {
		if paused, err := opt.PausedSubsystems(ctx); err == nil {
			if len(paused) > 0 {
				add(Warn, "subsystems_paused", "", "subsistema(s) pausado(s) em memoria no ordd: %s (voltam ativos no restart ou em /ops/services)", strings.Join(paused, ", "))
			} else {
				add(OK, "subsystems_paused", "", "todos os subsistemas internos ativos")
			}
		}
	}

	insts, err := st.R.ListInstances(ctx)
	if err != nil {
		add(Error, "instances", "", "%v", err)
		return out
	}
	for _, inst := range insts {
		out = append(out, checkInstance(ctx, cfg, st, inst, opt)...)
	}
	out = append(out, checkFirewall(ctx, insts, opt)...)
	return out
}

// checkFirewall avisa sobre regras Allow genericas (sem porta) para o executavel de uma instancia,
// como as que o Windows cria no primeiro "Permitir acesso". Elas liberam tambem a porta RCon; o
// Block de "ordd firewall sync" tem precedencia e as neutraliza (spec §4.2).
func checkFirewall(ctx context.Context, insts []dbq.Instance, opt Options) []Finding {
	if len(insts) == 0 {
		return nil
	}
	list := opt.ListRules
	if list == nil {
		list = firewall.ListAppRules
	}
	lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rules, err := list(lctx)
	if err != nil {
		return []Finding{{Level: Warn, Check: "firewall", Message: fmt.Sprintf("nao foi possivel ler as regras do Windows Firewall: %v", err)}}
	}
	var out []Finding
	for _, inst := range insts {
		exe, _ := filepath.Abs(platform.ServerPath(inst.RootPath))
		generic := firewall.Generic(rules, []string{exe})
		if len(generic) == 0 {
			continue
		}
		blockName := fmt.Sprintf("%s %s RCon bloqueio", firewall.Prefix, inst.ID)
		blocked := false
		for _, r := range rules {
			if r.Name == blockName && strings.EqualFold(r.Action, "Block") && strings.EqualFold(r.Enabled, "True") {
				blocked = true
			}
		}
		f := Finding{Check: "firewall_generic", Instance: inst.ID}
		if blocked {
			f.Level = OK
			f.Message = fmt.Sprintf("%d regra(s) Allow generica(s) (ex.: %q), neutralizadas pelo Block do RCon", len(generic), generic[0].Name)
		} else {
			f.Level = Warn
			f.Message = fmt.Sprintf("%d regra(s) Allow generica(s) para o executavel (ex.: %q) liberam tambem a porta RCon %d: rode 'ordd firewall sync' (console elevado) ou remova-as", len(generic), generic[0].Name, inst.RconPort)
		}
		out = append(out, f)
	}
	return out
}

func checkInstance(ctx context.Context, cfg *config.Config, st *store.Store, inst dbq.Instance, opt Options) []Finding {
	var out []Finding
	add := func(level, check, format string, a ...any) {
		out = append(out, Finding{Level: level, Check: check, Instance: inst.ID, Message: fmt.Sprintf(format, a...)})
	}
	server := filepath.Join(inst.RootPath, "server")
	stopped := inst.Status == "stopped" || inst.Status == "crashed" || inst.Status == "crash_loop"

	if inst.Status != "updating" {
		if _, err := os.Stat(filepath.Join(server, platform.ServerBinary)); err != nil {
			add(Error, "server_bin", "%s ausente: rode 'ord instance deploy %s'", platform.ServerBinary, inst.ID)
		}
		if _, err := os.Stat(filepath.Join(server, "battleye", platform.BattlEyeLib)); err != nil {
			add(Error, "battleye", "server/battleye/%s ausente (sem ela o servidor nao cria a partida)", platform.BattlEyeLib)
		}
	}

	// Junctions dos mods (spec §4.1: mover ORD_DATA_DIR quebra todos os links).
	mods, err := st.R.ListEnabledMods(ctx, inst.ID)
	if err == nil {
		links := make([]depot.ModLink, 0, len(mods))
		for _, m := range mods {
			v := ""
			if m.ActiveVersion != nil {
				v = *m.ActiveVersion
			}
			links = append(links, depot.ModLink{WorkshopID: m.WorkshopID, Name: m.Name, ActiveVersion: v})
		}
		linkNames := depot.ResolveLinkNames(links)
		wantKeys := make(map[string]bool, len(mods))
		broken := 0
		for _, m := range mods {
			if m.ActiveVersion == nil {
				continue
			}
			linkName := linkNames[m.WorkshopID]
			wantKeys[strings.ToLower(linkName)] = true
			link := filepath.Join(server, linkName)
			want := depot.VersionDir(cfg.DepotDir, m.WorkshopID, *m.ActiveVersion)
			got, err := depot.ReadJunction(link)
			_, terr := os.Stat(want)
			if err != nil || !strings.EqualFold(filepath.Clean(got), filepath.Clean(want)) || terr != nil {
				broken++
			}
		}
		// Detecta tambem junctions legadas/orfas (ex.: @<ID>) apontando para o deposito gerenciado.
		if entries, rerr := os.ReadDir(server); rerr == nil {
			for _, e := range entries {
				name := e.Name()
				if !strings.HasPrefix(name, "@") || wantKeys[strings.ToLower(name)] {
					continue
				}
				link := filepath.Join(server, name)
				if !depot.IsJunction(link) {
					continue
				}
				if cur, jerr := depot.ReadJunction(link); jerr == nil && depot.IsManagedTarget(cur, cfg.DepotDir) {
					broken++
				}
			}
		}
		switch {
		case broken == 0:
			if len(mods) > 0 {
				add(OK, "junctions", "%d junction(s) de mods corretas", len(mods))
			}
		case opt.Fix && stopped:
			if _, err := depot.Relink(server, cfg.DepotDir, links); err != nil {
				add(Error, "junctions", "%d junction(s) quebradas; relink falhou: %v", broken, err)
			} else {
				add(Fixed, "junctions", "%d junction(s) recriadas a partir do banco", broken)
			}
		case stopped:
			add(Error, "junctions", "%d junction(s) quebradas ou desatualizadas: rode 'ordd doctor --fix' ou 'ord instance relink %s'", broken, inst.ID)
		default:
			add(Warn, "junctions", "%d junction(s) divergentes; serao recriadas no proximo boot", broken)
		}
	}

	// Outro gerenciador na mesma pasta (spec §2.3).
	for _, d := range []string{filepath.Join(inst.RootPath, ".dayz-manager"), filepath.Join(server, ".dayz-manager")} {
		if _, err := os.Stat(d); err == nil {
			add(Warn, "other_manager", "pasta %s indica outro gerenciador; o ToxicLoopZ deve ser o unico supervisor", d)
		}
	}

	// messages.xml com shutdown concorrendo com o agendamento (spec §4.4).
	msgs := filepath.Join(server, "mpmissions", inst.MissionFolder, "db", "messages.xml")
	if b, err := os.ReadFile(msgs); err == nil && strings.Contains(strings.ToLower(strings.ReplaceAll(string(b), " ", "")), "<shutdown>1") {
		add(Warn, "messages_xml", "%s agenda shutdown pelo proprio servidor, concorrendo com o restart_cron do ToxicLoopZ", msgs)
	}

	// Portas de instancias paradas (spec §4.2).
	if stopped {
		ports := []int{int(inst.GamePort), int(inst.GamePort) + 1, int(inst.GamePort) + 2, int(inst.GamePort) + 3, int(inst.GamePort) + 4,
			int(inst.QueryPort), int(inst.RconPort)}
		if err := netcheck.CheckFree(ports); err != nil {
			add(Warn, "ports", "%v", err)
		}
	}

	if inst.LastReadyMs != nil {
		limit := cfg.ReadyTimeout
		if inst.ReadyTimeoutSec != nil {
			limit = time.Duration(*inst.ReadyTimeoutSec) * time.Second
		}
		if limit > 0 && time.Duration(*inst.LastReadyMs)*time.Millisecond > limit*7/10 {
			add(Warn, "ready_timeout", "o ultimo boot levou %s, mais de 70%% do prazo (%s); aumente ready_timeout_sec",
				(time.Duration(*inst.LastReadyMs) * time.Millisecond).Round(time.Second), limit)
		}
	}
	if inst.ConfigPendingRestart == 1 {
		add(Warn, "config_pending", "ha mudancas de configuracao que so valem no proximo restart")
	}
	if inst.Status == "crash_loop" {
		add(Error, "crash_loop", "instancia em crash_loop; veja 'ord instance inspect %s' e rode 'ord instance start %s' depois de corrigir", inst.ID, inst.ID)
	}
	if len(out) == 0 {
		add(OK, "instance", "sem problemas")
	}
	return out
}

// HasErrors informa se algum achado e erro.
func HasErrors(fs []Finding) bool {
	for _, f := range fs {
		if f.Level == Error {
			return true
		}
	}
	return false
}
