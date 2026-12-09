package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/gamecfg"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/keys"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/platform"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/supervisor/bootdiag"
)

// prepared e o que o boot precisa depois de gerar os arquivos.
type prepared struct {
	cmd      gamecfg.Command
	affinity uint64
}

// prepare gera serverDZ.cfg, BEServer_x64.cfg e launch_params.txt a partir do banco (spec §4.5, §4.6)
// e confere as pre-condicoes do boot. Erros vem com o diagnostico ja classificado.
func (s *Supervisor) prepare(ctx context.Context, inst *dbq.Instance) (prepared, *bootdiag.Diagnosis, error) {
	root := inst.RootPath
	server := filepath.Join(root, "server")
	diag := func(code, format string, a ...any) (prepared, *bootdiag.Diagnosis, error) {
		msg := fmt.Sprintf(format, a...)
		return prepared{}, &bootdiag.Diagnosis{Code: code, Message: msg}, precondition("%s", msg)
	}

	if _, err := os.Stat(filepath.Join(server, platform.ServerBinary)); err != nil {
		return diag(bootdiag.Unknown, "servidor nao instalado em %s (rode o deploy/app_update)", server)
	}
	// §4.6 passo 1: so verificar; o proprio DayZ copia a DLL para o -BEpath (S-4).
	if _, err := os.Stat(filepath.Join(server, "battleye", platform.BattlEyeLib)); err != nil {
		return diag(bootdiag.BattlEyeInit, "server/battleye/%s ausente: rode app_update validate", platform.BattlEyeLib)
	}
	// C4: promove troca de missao agendada enquanto a instancia rodava antes de regerar serverDZ.cfg.
	if inst.PendingMissionFolder != "" {
		if _, err := os.Stat(filepath.Join(server, "mpmissions", inst.PendingMissionFolder)); err != nil {
			return diag(bootdiag.Unknown, "missao pendente %s ausente em server/mpmissions", inst.PendingMissionFolder)
		}
		if err := s.st.W.PromotePendingMissionFolder(ctx, dbq.PromotePendingMissionFolderParams{
			UpdatedAt: s.opt.Now().UnixMilli(),
			ID:        inst.ID,
		}); err != nil {
			return prepared{}, nil, fmt.Errorf("supervisor: promovendo missao pendente de %s: %w", inst.ID, err)
		}
		s.log.Info("missao pendente promovida no boot", "instance", inst.ID, "from", inst.MissionFolder, "to", inst.PendingMissionFolder)
		inst.MissionFolder = inst.PendingMissionFolder
		inst.PendingMissionFolder = ""
	}
	if _, err := os.Stat(filepath.Join(server, "mpmissions", inst.MissionFolder)); err != nil {
		return diag(bootdiag.Unknown, "missao da instancia %s ausente em server/mpmissions", inst.MissionFolder)
	}

	scfg, err := s.st.R.GetServerCfg(ctx, inst.ID)
	if err != nil {
		return prepared{}, nil, fmt.Errorf("supervisor: lendo instance_server_cfg de %s: %w", inst.ID, err)
	}
	adminPw, err := s.box.Decrypt(scfg.AdminPasswordEnc)
	if err != nil {
		return prepared{}, nil, fmt.Errorf("supervisor: senha de admin de %s: %w", inst.ID, err)
	}
	var joinPw string
	if scfg.PasswordEnc != nil {
		if joinPw, err = s.box.Decrypt(*scfg.PasswordEnc); err != nil {
			return prepared{}, nil, fmt.Errorf("supervisor: senha de entrada de %s: %w", inst.ID, err)
		}
	}
	rconPw, err := s.box.Decrypt(inst.RconPasswordEnc)
	if err != nil {
		return prepared{}, nil, fmt.Errorf("supervisor: senha RCon de %s: %w", inst.ID, err)
	}

	mods, err := s.st.R.ListEnabledMods(ctx, inst.ID)
	if err != nil {
		return prepared{}, nil, fmt.Errorf("supervisor: mods de %s: %w", inst.ID, err)
	}
	// Com a instancia parada, cada mod passa para a versao alvo: a fixada (pin) ou, com auto_update,
	// a mais recente publicada. E aqui que uma versao nova baixada "entra" (spec §4.3).
	// Versoes com status != 'ready' (ex.: gc_pending) sao recusadas antes de alterar links (C11).
	var changed []string
	for i, m := range mods {
		target := m.ActiveVersion
		switch {
		case m.PinnedVersion != nil:
			target = m.PinnedVersion
		case m.AutoUpdate == 1:
			if v, err := s.st.R.LatestReadyVersion(ctx, m.WorkshopID); err == nil {
				target = &v
			}
		}
		if target != nil {
			mv, err := s.st.R.GetModVersion(ctx, dbq.GetModVersionParams{WorkshopID: m.WorkshopID, Version: *target})
			if err != nil {
				return diag(bootdiag.MissingAddon, "versao %s de %s ausente no deposito", *target, m.WorkshopID)
			}
			if mv.Status != "ready" {
				return diag(bootdiag.MissingAddon, "versao %s de %s esta marcada para remocao (%s) e nao pode ser usada no boot", *target, m.WorkshopID, mv.Status)
			}
		}
		if target != nil && (m.ActiveVersion == nil || *m.ActiveVersion != *target) {
			if err := s.st.W.SetActiveVersion(ctx, dbq.SetActiveVersionParams{ActiveVersion: target, InstanceID: inst.ID, WorkshopID: m.WorkshopID}); err != nil {
				return prepared{}, nil, err
			}
			s.log.Info("mod atualizado para o boot", "instance", inst.ID, "mod", m.WorkshopID, "from", deref(m.ActiveVersion), "to", *target)
			mods[i].ActiveVersion = target
			changed = append(changed, m.WorkshopID)
		}
	}
	if len(changed) > 0 && s.opt.OnEvent != nil {
		s.opt.OnEvent(inst.ID, "instance.mods_changed", map[string]any{"mods": changed}) // dispara a validacao do conteudo (spec §13.5)
	}

	// §4.3: as junctions server/@<NomeDoMod> sao recriadas a partir do banco a cada boot (instancia parada).
	links := make([]depot.ModLink, 0, len(mods))
	for _, m := range mods {
		v := ""
		if m.ActiveVersion != nil {
			v = *m.ActiveVersion
		}
		links = append(links, depot.ModLink{WorkshopID: m.WorkshopID, Name: m.Name, ActiveVersion: v})
	}
	linkNames := depot.ResolveLinkNames(links)
	if _, err := depot.Relink(server, s.cfg.DepotDir, links); err != nil {
		return diag(bootdiag.MissingAddon, "junctions de mods: %v", err)
	}
	// §4.7: server/keys/ e totalmente gerenciada.
	var keySources []keys.Source
	for _, m := range mods {
		if m.CopyKeys != 1 || m.ActiveVersion == nil {
			continue
		}
		mv, err := s.st.R.GetModVersion(ctx, dbq.GetModVersionParams{WorkshopID: m.WorkshopID, Version: *m.ActiveVersion})
		if err != nil {
			return prepared{}, nil, fmt.Errorf("supervisor: versao %s de %s: %w", *m.ActiveVersion, m.WorkshopID, err)
		}
		if mv.Status != "ready" {
			return diag(bootdiag.MissingAddon, "versao %s de %s esta marcada para remocao (%s) e nao pode ser usada no boot", *m.ActiveVersion, m.WorkshopID, mv.Status)
		}
		var idx []depot.BiKey
		_ = json.Unmarshal([]byte(mv.BikeysJson), &idx)
		for _, k := range idx {
			keySources = append(keySources, keys.Source{Origin: "mod " + m.WorkshopID, Path: filepath.Join(mv.Path, filepath.FromSlash(k.Rel)), File: k.File, SHA256: k.SHA256})
		}
	}
	if _, err := keys.Sync(filepath.Join(server, "keys"), keySources, filepath.Join(root, "keys_extra")); err != nil {
		var ce *keys.ConflictError
		if errors.As(err, &ce) {
			return prepared{}, &bootdiag.Diagnosis{Code: bootdiag.BiKeyConflict, Message: ce.Error()}, err
		}
		return prepared{}, nil, err
	}

	var clientMods, serverMods []string
	for _, m := range mods {
		dir := linkNames[m.WorkshopID]
		if m.ModType == "servermod" {
			serverMods = append(serverMods, dir)
		} else {
			clientMods = append(clientMods, dir)
		}
	}

	var extra []string
	if err := json.Unmarshal([]byte(inst.ExtraCliFlagsJson), &extra); err != nil {
		return prepared{}, nil, fmt.Errorf("supervisor: extra_cli_flags_json de %s: %w", inst.ID, err)
	}

	cfgText, err := gamecfg.ServerDZ{
		Hostname: scfg.Hostname, Password: joinPw, AdminPassword: adminPw,
		MaxPlayers: int(scfg.MaxPlayers), InstanceID: int(scfg.InstanceIDCfg), VerifySignatures: int(scfg.VerifySignatures),
		Disable3rdPerson: scfg.Disable3rdPerson == 1, DisableCrosshair: scfg.DisableCrosshair == 1,
		ServerTime: scfg.ServerTime, TimeAccel: scfg.ServerTimeAccel, NightAccel: scfg.ServerNightAccel,
		SteamQueryPort: int(inst.QueryPort), MissionFolder: inst.MissionFolder, ExtraJSON: scfg.ExtraJson,
	}.Render()
	if err != nil {
		return diag(bootdiag.ServerCfgSyntax, "serverDZ.cfg: %v", err)
	}
	beText, err := gamecfg.BattlEye{RConPassword: rconPw, RConPort: int(inst.RconPort), GamePort: int(inst.GamePort)}.Render()
	if err != nil {
		return diag(bootdiag.BattlEyeInit, "BEServer_x64.cfg: %v", err)
	}
	cmd, err := gamecfg.Launch{
		Root: root, GamePort: int(inst.GamePort), CPUCount: int(inst.CpuCount), LimitFPS: int(inst.LimitFps),
		Mods: clientMods, ServerMods: serverMods, ExtraFlags: extra,
	}.Build()
	if err != nil {
		return diag(bootdiag.Unknown, "linha de comando: %v", err)
	}
	var affinity uint64
	if inst.CpuAffinityMask != nil && *inst.CpuAffinityMask != "" {
		if affinity, err = strconv.ParseUint(strings.TrimPrefix(strings.ToLower(*inst.CpuAffinityMask), "0x"), 16, 64); err != nil {
			return diag(bootdiag.Unknown, "cpu_affinity_mask %q invalida", *inst.CpuAffinityMask)
		}
	}

	beDir := filepath.Join(root, "battleye")
	for _, d := range []string{filepath.Join(root, "configs"), filepath.Join(root, "profiles"), beDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return prepared{}, nil, fmt.Errorf("supervisor: criando %s: %w", d, err)
		}
	}
	// §4.6 passo 2: o BattlEye renomeia o cfg para *_active_<hex>.cfg (com a senha) e so o apaga na parada limpa.
	removeActiveCfgs(beDir)
	// §3.6: as senhas ficam em texto puro nesses arquivos; so Administrators, SYSTEM e o dono leem.
	for _, d := range []string{filepath.Join(root, "configs"), beDir} {
		if err := acl.Restrict(d); err != nil {
			return prepared{}, nil, err
		}
	}
	files := map[string][]byte{
		filepath.Join(root, "configs", "serverDZ.cfg"): cfgText,
		filepath.Join(beDir, platform.BattlEyeCfg):     beText,
	}
	if cmd.ParPath != "" {
		files[cmd.ParPath] = cmd.ParContent
	}
	for path, data := range files {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return prepared{}, nil, fmt.Errorf("supervisor: gravando %s: %w", path, err)
		}
	}
	_ = s.st.W.ClearConfigPending(ctx, inst.ID) // os arquivos acabaram de ser regerados a partir do banco
	return prepared{cmd: cmd, affinity: affinity}, nil, nil
}

func deref(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}

func removeActiveCfgs(beDir string) {
	old, _ := filepath.Glob(filepath.Join(beDir, platform.BattlEyeActiveGlob()))
	for _, f := range old {
		_ = os.Remove(f)
	}
}
