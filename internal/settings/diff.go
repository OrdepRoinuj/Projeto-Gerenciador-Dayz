package settings

import (
	"context"
	"fmt"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/gamecfg"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

const masked = "<senha>"

// render gera o serverDZ.cfg e a linha de comando de um snapshot, com senhas mascaradas.
func render(s Snapshot, inst dbq.Instance) (string, error) {
	pw := ""
	if s.Secrets.HasPassword {
		pw = masked
	}
	extra := string(s.Server.Extra)
	mission := s.Instance.PendingMissionFolder
	if mission == "" {
		mission = s.Instance.MissionFolder
	}
	if mission == "" {
		mission = inst.MissionFolder
	}
	cfg, err := gamecfg.ServerDZ{
		Hostname: s.Server.Hostname, Password: pw, AdminPassword: masked, MaxPlayers: int(s.Server.MaxPlayers),
		InstanceID: int(s.Server.InstanceID), VerifySignatures: int(s.Server.VerifySignatures), Disable3rdPerson: s.Server.Disable3rdPerson,
		DisableCrosshair: s.Server.DisableCrosshair, ServerTime: s.Server.ServerTime, TimeAccel: s.Server.TimeAccel, NightAccel: s.Server.NightAccel,
		SteamQueryPort: int(inst.QueryPort), MissionFolder: mission, ExtraJSON: extra,
	}.Render()
	if err != nil {
		return "", err
	}
	var mods, smods []string
	for _, m := range s.Mods {
		if !m.Enabled {
			continue
		}
		if m.Type == "servermod" {
			smods = append(smods, "@"+m.WorkshopID)
		} else {
			mods = append(mods, "@"+m.WorkshopID)
		}
	}
	cmd, err := gamecfg.Launch{Root: inst.RootPath, GamePort: int(inst.GamePort), CPUCount: int(s.Instance.CPUCount),
		LimitFPS: int(s.Instance.LimitFPS), Mods: mods, ServerMods: smods, ExtraFlags: s.Instance.ExtraFlags}.Build()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("## serverDZ.cfg\n")
	b.WriteString(strings.ReplaceAll(string(cfg), "\r\n", "\n"))
	b.WriteString("## linha de comando\n")
	for _, a := range splitArgs(cmd.CommandLine) {
		b.WriteString(a + "\n")
	}
	if len(cmd.ParContent) > 0 {
		b.WriteString("## launch_params.txt\n")
		b.WriteString(strings.ReplaceAll(string(cmd.ParContent), "\r\n", "\n"))
	}
	b.WriteString("## automacao\n")
	in := s.Instance
	fmt.Fprintf(&b, "auto_restart=%v update_mode=%s restart_cron=%s warn=%v backup_before_update=%v backup_cron=%s\n",
		in.AutoRestart, in.UpdateMode, deref(in.RestartCron), in.ShutdownWarnMins, in.BackupBeforeUpdate, deref(in.BackupCron))
	b.WriteString("## mods\n")
	for _, m := range s.Mods {
		fmt.Fprintf(&b, "%s %d %s ativa=%s fixada=%s keys=%v habilitado=%v\n", m.Type, m.LoadOrder, m.WorkshopID,
			deref(m.ActiveVersion), deref(m.PinnedVersion), m.CopyKeys, m.Enabled)
	}
	return b.String(), nil
}

func deref(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}

// Diff compara a revisao a com b (b = 0: configuracao atual) em formato de linhas -/+.
func (s *Service) Diff(ctx context.Context, id string, a, b int64) (string, error) {
	_, inst, err := s.Current(ctx, id)
	if err != nil {
		return "", err
	}
	snapA, err := s.revision(ctx, id, a)
	if err != nil {
		return "", err
	}
	var snapB Snapshot
	labelB := "atual"
	if b > 0 {
		if snapB, err = s.revision(ctx, id, b); err != nil {
			return "", err
		}
		labelB = fmt.Sprintf("rev %d", b)
	} else if snapB, _, err = s.Current(ctx, id); err != nil {
		return "", err
	}
	ra, err := render(snapA, inst)
	if err != nil {
		return "", err
	}
	rb, err := render(snapB, inst)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "--- rev %d\n+++ %s\n", a, labelB)
	for _, n := range secretNotes(snapA.Secrets, snapB.Secrets) {
		out.WriteString("! " + n + "\n")
	}
	out.WriteString(lineDiff(ra, rb))
	return out.String(), nil
}

func secretNotes(a, b SecretState) []string {
	var n []string
	if a.HasPassword != b.HasPassword || a.PasswordVer != b.PasswordVer {
		n = append(n, "senha de entrada alterada")
	}
	if a.AdminPasswordVer != b.AdminPasswordVer {
		n = append(n, "senha de admin alterada")
	}
	if a.RConPasswordVer != b.RConPasswordVer {
		n = append(n, "senha RCon alterada")
	}
	return n
}

// lineDiff faz um diff por LCS; linhas iguais aparecem com dois espacos de prefixo so perto das mudancas.
func lineDiff(a, b string) string {
	x := strings.Split(strings.TrimRight(a, "\n"), "\n")
	y := strings.Split(strings.TrimRight(b, "\n"), "\n")
	n, m := len(x), len(y)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if x[i] == y[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	type op struct {
		kind byte
		line string
	}
	var ops []op
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case x[i] == y[j]:
			ops = append(ops, op{' ', x[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			ops = append(ops, op{'-', x[i]})
			i++
		default:
			ops = append(ops, op{'+', y[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, op{'-', x[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, op{'+', y[j]})
	}
	var out strings.Builder
	changed := false
	for k, o := range ops {
		near := false
		for d := -1; d <= 1; d++ {
			if k+d >= 0 && k+d < len(ops) && ops[k+d].kind != ' ' {
				near = true
			}
		}
		if o.kind != ' ' {
			changed = true
		}
		if o.kind != ' ' || near || strings.HasPrefix(o.line, "## ") {
			out.WriteString(string(o.kind) + " " + o.line + "\n")
		}
	}
	if !changed {
		return "(sem diferencas)\n"
	}
	return out.String()
}

// splitArgs separa a linha de comando em argumentos (aspas agrupam), um por linha no diff.
func splitArgs(s string) []string {
	var out []string
	var cur strings.Builder
	inQ := false
	for _, r := range s {
		switch {
		case r == '"':
			inQ = !inQ
		case r == ' ' && !inQ:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
