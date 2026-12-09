// Package api expoe o daemon para a CLI. Na F1 o transporte e HTTP sobre o Named Pipe \\.\pipe\ordd
// (spec §3.4); na F2 o mesmo handler ganha HTTP/WS com autenticacao.
//
// Os tipos deste arquivo seguem o contrato JSON da spec §8.2. Nenhum campo *_enc ou segredo
// descriptografado e exposto.
package api

import (
	"encoding/json"
	"path/filepath"
	"unicode/utf8"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/platform"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Instance e a representacao canonica de uma instancia.
type Instance struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Runtime   Runtime   `json:"runtime"`
	Paths     Paths     `json:"paths"`
	Network   Network   `json:"network"`
	ServerCfg ServerCfg `json:"server_cfg"`
	Resources Resources `json:"resources"`
	Mods      []Mod     `json:"mods"`
}

type Runtime struct {
	Status               string          `json:"status"`
	DesiredState         string          `json:"desired_state"`
	AutoRestart          bool            `json:"auto_restart"`
	RestartPaused        bool            `json:"restart_paused"`
	CrashCount           int64           `json:"crash_count"`
	ConfigPendingRestart bool            `json:"config_pending_restart"`
	LastBootFailure      json.RawMessage `json:"last_boot_failure"`
	PID                  *int64          `json:"pid"`
	PIDStartedAt         *int64          `json:"pid_started_at"`
	LastReadyMs          *int64          `json:"last_ready_ms"`
	ServerAppID          int64           `json:"server_app_id"`
	ServerBranch         string          `json:"server_branch"`
	ServerBuildID        *string         `json:"server_build_id"`
	Live                 *Live           `json:"live"`            // ultimo A2S (null se parada ou sem leitura recente)
	NextRestartAt        *int64          `json:"next_restart_at"` // proximo disparo do restart_cron (ms), se houver
}

// Live e a leitura ao vivo da instancia: ultimo A2S_INFO e metricas do processo.
type Live struct {
	Players    int     `json:"players"`
	MaxPlayers int     `json:"max_players"`
	At         int64   `json:"at"` // 0 = sem A2S recente (jogadores desconhecidos)
	CPUPercent float64 `json:"cpu_percent"`
	PrivateMB  int64   `json:"private_mb"`
	MetricsAt  int64   `json:"metrics_at"` // 0 = sem metricas recentes
}

type Paths struct {
	Root                 string `json:"root"`
	ServerBin            string `json:"server_bin"`
	Profiles             string `json:"profiles"`
	BattlEye             string `json:"battleye"`
	MissionTemplate      string `json:"mission_template"`
	MissionFolder        string `json:"mission_folder"`
	PendingMissionFolder string `json:"pending_mission_folder,omitempty"`
	Storage              string `json:"storage"`
}

type Network struct {
	PortSlot   int64  `json:"port_slot"`
	GamePort   int64  `json:"game_port"`
	QueryPort  int64  `json:"query_port"`
	RConPort   int64  `json:"rcon_port"`
	RConBindIP string `json:"rcon_bind_ip"`
}

type ServerCfg struct {
	Hostname         string `json:"hostname"`
	HasPassword      bool   `json:"has_password"`
	MaxPlayers       int64  `json:"max_players"`
	InstanceID       int64  `json:"instance_id"`
	VerifySignatures int64  `json:"verify_signatures"`
}

type Resources struct {
	CPUCount        int64    `json:"cpu_count"`
	LimitFPS        int64    `json:"limit_fps"`
	CPUAffinityMask *string  `json:"cpu_affinity_mask"`
	ExtraFlags      []string `json:"extra_flags"`
}

type Mod struct {
	WorkshopID    string  `json:"workshop_id"`
	Name          string  `json:"name"`
	Source        string  `json:"source"`
	Type          string  `json:"type"`
	LoadOrder     int64   `json:"load_order"`
	Enabled       bool    `json:"enabled"`
	CopyKeys      bool    `json:"copy_keys"`
	AutoUpdate    bool    `json:"auto_update"`
	ActiveVersion *string `json:"active_version"`
	PinnedVersion *string `json:"pinned_version"`
	LatestVersion *string `json:"latest_version"`
	SyncStatus    string  `json:"sync_status"`
}

// syncStatus deriva o estado do mod (spec §8.2). Nesta fase a nova versao entra no proximo start.
func syncStatus(source, remote string, active, pinned, latest *string) string {
	switch {
	case source == "local":
		return "local_managed"
	case remote == "removed" || remote == "private":
		return "remote_removed"
	case pinned != nil:
		return "pinned"
	case latest == nil:
		return "downloading"
	case active == nil || *active != *latest:
		return "update_pending"
	default:
		return "up_to_date"
	}
}

// LinkChange e o resultado de um relink.
type LinkChange struct {
	Link   string `json:"link"`
	Action string `json:"action"`
	Target string `json:"target"`
}

// PendingLink indica um mod habilitado que ainda nao possui versao disponivel no deposito.
type PendingLink struct {
	WorkshopID string `json:"workshop_id"`
	Version    string `json:"version,omitempty"`
	Reason     string `json:"reason"`
}

// RelinkSummary resume a operacao de relink.
type RelinkSummary struct {
	Created    int `json:"created"`
	Retargeted int `json:"retargeted"`
	Removed    int `json:"removed"`
	Kept       int `json:"kept"`
	Pending    int `json:"pending"`
}

// RelinkResult e a resposta estruturada de POST /v1/instances/{id}/relink.
type RelinkResult struct {
	Changes []LinkChange  `json:"changes"`
	Pending []PendingLink `json:"pending"`
	Summary RelinkSummary `json:"summary"`
}

// StopRequest e o corpo de POST /v1/instances/{id}/stop.
type StopRequest struct {
	Force    bool   `json:"force"`
	WarnMins []int  `json:"warn_mins,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// ForceAfterSec e o --force-after: espera ate N s depois do #shutdown antes de encerrar a forca
	// (minimo ORD_SHUTDOWN_TIMEOUT_SEC, spec §5.6).
	ForceAfterSec int `json:"force_after_sec,omitempty"`
}

// Validate valida os limites de borda de StopRequest (C2).
func (r StopRequest) Validate() error {
	if r.ForceAfterSec < 0 || r.ForceAfterSec > 600 {
		return cli.Codef(cli.ExitUsage, "force_after_sec fora da faixa 0..600: %d", r.ForceAfterSec)
	}
	if err := validateWarnMins(r.WarnMins); err != nil {
		return err
	}
	return validateReason(r.Reason)
}

// RestartRequest e o corpo de POST /v1/instances/{id}/restart. Sem warn_mins usa os da instancia.
type RestartRequest struct {
	Reason   string `json:"reason,omitempty"`
	WarnMins *[]int `json:"warn_mins,omitempty"`
}

// Validate valida os limites de borda de RestartRequest (C2).
func (r RestartRequest) Validate() error {
	if r.WarnMins != nil {
		if err := validateWarnMins(*r.WarnMins); err != nil {
			return err
		}
	}
	return validateReason(r.Reason)
}

func validateWarnMins(mins []int) error {
	if len(mins) > 5 {
		return cli.Codef(cli.ExitUsage, "warn_mins aceita no maximo 5 itens (recebidos %d)", len(mins))
	}
	for _, m := range mins {
		if m < 0 || m > 120 {
			return cli.Codef(cli.ExitUsage, "warn_mins fora da faixa 0..120: %d", m)
		}
	}
	return nil
}

func validateReason(reason string) error {
	if utf8.RuneCountInString(reason) > 120 {
		return cli.Codef(cli.ExitUsage, "reason excede o limite de 120 caracteres")
	}
	for _, r := range reason {
		if r < 0x20 || r == 0x7f {
			return cli.Codef(cli.ExitUsage, "reason contem caractere de controle proibido")
		}
	}
	return nil
}

// Health e a resposta de GET /v1/health.
type Health struct {
	Version string `json:"version"`
}

// AuditVerify e a resposta de GET /v1/audit/verify.
type AuditVerify struct {
	Rows  int    `json:"rows"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Error e o corpo de toda resposta de erro.
type Error struct {
	Message  string          `json:"error"`
	ExitCode int             `json:"exit_code"`
	Details  json.RawMessage `json:"details,omitempty"` // ex.: problemas de validacao, conflitos
}

func b2(v int64) bool { return v != 0 }

func branchOf(appID int64) string {
	if appID == 1042420 {
		return "experimental"
	}
	return "stable"
}

func toInstance(i dbq.Instance, cfg *dbq.InstanceServerCfg, mods []dbq.ListInstanceModsRow) Instance {
	var failure json.RawMessage = []byte("null")
	if i.LastBootFailureJson != nil {
		failure = json.RawMessage(*i.LastBootFailureJson)
	}
	var extra []string
	_ = json.Unmarshal([]byte(i.ExtraCliFlagsJson), &extra)
	if extra == nil {
		extra = []string{}
	}
	out := Instance{
		ID: i.ID, Name: i.Name,
		Runtime: Runtime{
			Status: i.Status, DesiredState: i.DesiredState, AutoRestart: b2(i.AutoRestart), RestartPaused: b2(i.RestartPaused), CrashCount: i.CrashCount,
			ConfigPendingRestart: b2(i.ConfigPendingRestart), LastBootFailure: failure,
			PID: i.Pid, PIDStartedAt: i.PidStartedAt, LastReadyMs: i.LastReadyMs,
			ServerAppID: i.ServerAppID, ServerBranch: branchOf(i.ServerAppID), ServerBuildID: i.ServerBuildID,
		},
		Paths: Paths{
			Root: i.RootPath, ServerBin: filepath.Join("server", platform.ServerBinary), Profiles: "profiles", BattlEye: "battleye",
			MissionTemplate: i.MissionTemplate, MissionFolder: i.MissionFolder, PendingMissionFolder: i.PendingMissionFolder,
		},
		Network:   Network{PortSlot: i.PortSlot, GamePort: i.GamePort, QueryPort: i.QueryPort, RConPort: i.RconPort, RConBindIP: "127.0.0.1"},
		Resources: Resources{CPUCount: i.CpuCount, LimitFPS: i.LimitFps, CPUAffinityMask: i.CpuAffinityMask, ExtraFlags: extra},
		Mods:      []Mod{},
	}
	storageID := int64(1)
	if cfg != nil {
		storageID = cfg.InstanceIDCfg
		out.ServerCfg = ServerCfg{Hostname: cfg.Hostname, HasPassword: cfg.PasswordEnc != nil, MaxPlayers: cfg.MaxPlayers,
			InstanceID: cfg.InstanceIDCfg, VerifySignatures: cfg.VerifySignatures}
	}
	out.Paths.Storage = filepath.Join("server", "mpmissions", i.MissionFolder, "storage_"+itoa(storageID))
	for _, m := range mods {
		mv := Mod{WorkshopID: m.WorkshopID, Name: m.Name, Source: m.Source, Type: m.ModType, LoadOrder: m.LoadOrder, Enabled: b2(m.Enabled),
			CopyKeys: b2(m.CopyKeys), AutoUpdate: b2(m.AutoUpdate), ActiveVersion: m.ActiveVersion, PinnedVersion: m.PinnedVersion}
		if m.LatestVersion != "" {
			lv := m.LatestVersion
			mv.LatestVersion = &lv
		}
		mv.SyncStatus = syncStatus(m.Source, m.RemoteStatus, m.ActiveVersion, m.PinnedVersion, mv.LatestVersion)
		out.Mods = append(out.Mods, mv)
	}
	return out
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
