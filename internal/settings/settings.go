// Package settings altera a configuracao das instancias e mantem o historico (spec §4.8).
//
// Toda mudanca vai so para o banco; os arquivos sao regerados no proximo boot. Cada mudanca grava
// uma revisao com o snapshot completo da configuracao NAO sensivel: senhas nunca entram, nem
// derivadas; so has_password e os contadores de versao de cada senha.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/gamecfg"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// ErrMissionExclusive indica tentativa de alterar a missao pelo fluxo generico de configuracao.
var ErrMissionExclusive = errors.New("settings: o diretorio da missao so pode ser alterado pela operacao exclusiva de troca de missao")

// InstanceSettings sao os campos de instances que afetam o boot ou a automacao.
type InstanceSettings struct {
	Name                 string   `json:"name"`
	MissionFolder        string   `json:"mission_folder,omitempty"`
	PendingMissionFolder string   `json:"pending_mission_folder,omitempty"`
	CPUCount             int64    `json:"cpu_count"`
	LimitFPS             int64    `json:"limit_fps"`
	CPUAffinityMask      *string  `json:"cpu_affinity_mask"`
	ExtraFlags           []string `json:"extra_flags"`
	AutoRestart          bool     `json:"auto_restart"`
	AutoUpdateServer     bool     `json:"auto_update_server"`
	AutoUpdateMods       bool     `json:"auto_update_mods"`
	UpdateMode           string   `json:"update_mode"`
	RestartCron          *string  `json:"restart_cron"`
	ShutdownWarnMins     []int    `json:"shutdown_warn_mins"`
	KickBeforeShutdown   bool     `json:"kick_before_shutdown"`
	BackupBeforeUpdate   bool     `json:"backup_before_update"`
	BackupRetention      int64    `json:"backup_retention"`
	BackupCron           *string  `json:"backup_cron"`
	ReadyTimeoutSec      *int64   `json:"ready_timeout_sec"`
	RestartWhenEmpty     bool     `json:"restart_when_empty"`
	RestartMaxDeferMin   int64    `json:"restart_max_defer_min"`
	MemRestartMB         *int64   `json:"mem_restart_mb"`
}

// ServerSettings sao os campos nao sensiveis do serverDZ.cfg.
type ServerSettings struct {
	Hostname         string          `json:"hostname"`
	MaxPlayers       int64           `json:"max_players"`
	InstanceID       int64           `json:"instance_id"`
	VerifySignatures int64           `json:"verify_signatures"`
	Disable3rdPerson bool            `json:"disable_3rd_person"`
	DisableCrosshair bool            `json:"disable_crosshair"`
	ServerTime       string          `json:"server_time"`
	TimeAccel        float64         `json:"server_time_accel"`
	NightAccel       float64         `json:"server_night_accel"`
	Extra            json.RawMessage `json:"extra"`
}

// SecretState registra so a existencia e as versoes das senhas.
type SecretState struct {
	HasPassword      bool  `json:"has_password"`
	PasswordVer      int64 `json:"password_ver"`
	AdminPasswordVer int64 `json:"admin_password_ver"`
	RConPasswordVer  int64 `json:"rcon_password_ver"`
}

// SnapMod e um mod no snapshot.
type SnapMod struct {
	WorkshopID    string  `json:"workshop_id"`
	Type          string  `json:"type"`
	LoadOrder     int64   `json:"load_order"`
	Enabled       bool    `json:"enabled"`
	CopyKeys      bool    `json:"copy_keys"`
	AutoUpdate    bool    `json:"auto_update"`
	ActiveVersion *string `json:"active_version"`
	PinnedVersion *string `json:"pinned_version"`
}

// Snapshot e a configuracao completa (nao sensivel) gravada em config_revisions.
type Snapshot struct {
	Instance InstanceSettings `json:"instance"`
	Server   ServerSettings   `json:"server_cfg"`
	Mods     []SnapMod        `json:"mods"`
	Secrets  SecretState      `json:"secrets"`
}

// Downloader re-enfileira o download de versoes coletadas (mods.Manager).
type Downloader interface {
	EnqueueDownload(ctx context.Context, workshopID, requestedBy string) (string, error)
}

// InstanceLocker serializa operacoes que exigem a instancia parada (satisfeito por *supervisor.Supervisor).
type InstanceLocker interface {
	WithStopped(ctx context.Context, id string, fn func(inst dbq.Instance) error) error
}

// Service implementa as operacoes.
type Service struct {
	Cfg   *config.Config
	Store *store.Store
	Box   *secrets.Box
	Mods  Downloader
	Sup   InstanceLocker // opcional nos testes; no daemon e *supervisor.Supervisor (C4)
	Log   *slog.Logger
	Now   func() time.Time

	mu          sync.Mutex
	instMu      map[string]*sync.Mutex
	beforeWrite func(instanceID string) // gancho interno para testes de concorrencia
}

func (s *Service) instanceMutex(id string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.instMu == nil {
		s.instMu = map[string]*sync.Mutex{}
	}
	m := s.instMu[id]
	if m == nil {
		m = &sync.Mutex{}
		s.instMu[id] = m
	}
	return m
}

func (s *Service) enterMutation(id string) (func(), error) {
	leave, ok := s.Store.InstanceLocks().TryEnterMutation(id)
	if !ok {
		return nil, cli.Codef(cli.ExitConflict, "troca de missao em andamento na instancia %s; tente novamente apos a conclusao", id)
	}
	im := s.instanceMutex(id)
	im.Lock()
	return func() {
		im.Unlock()
		leave()
	}, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func usage(format string, a ...any) error { return cli.Codef(cli.ExitUsage, format, a...) }

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// Current monta o snapshot da configuracao atual.
func (s *Service) Current(ctx context.Context, id string) (Snapshot, dbq.Instance, error) {
	return current(ctx, s.Store.R, id)
}

func current(ctx context.Context, q *dbq.Queries, id string) (Snapshot, dbq.Instance, error) {
	inst, err := q.GetInstance(ctx, id)
	if err != nil {
		return Snapshot{}, inst, usage("instancia %s nao existe", id)
	}
	cfg, err := q.GetServerCfg(ctx, id)
	if err != nil {
		return Snapshot{}, inst, err
	}
	var warn []int
	var flags []string
	_ = json.Unmarshal([]byte(inst.ExtraCliFlagsJson), &flags)
	_ = json.Unmarshal([]byte(inst.ShutdownWarnMinsJson), &warn)
	if flags == nil {
		flags = []string{}
	}
	if warn == nil {
		warn = []int{}
	}
	snap := Snapshot{
		Instance: InstanceSettings{
			Name: inst.Name, MissionFolder: inst.MissionFolder, PendingMissionFolder: inst.PendingMissionFolder, CPUCount: inst.CpuCount, LimitFPS: inst.LimitFps, CPUAffinityMask: inst.CpuAffinityMask, ExtraFlags: flags,
			AutoRestart: inst.AutoRestart == 1, AutoUpdateServer: inst.AutoUpdateServer == 1, AutoUpdateMods: inst.AutoUpdateMods == 1, UpdateMode: inst.UpdateMode,
			RestartCron: inst.RestartCron, ShutdownWarnMins: warn, KickBeforeShutdown: inst.KickBeforeShutdown == 1,
			BackupBeforeUpdate: inst.BackupBeforeUpd == 1, BackupRetention: inst.BackupRetention, BackupCron: inst.BackupCron,
			ReadyTimeoutSec: inst.ReadyTimeoutSec, RestartWhenEmpty: inst.RestartWhenEmpty == 1, RestartMaxDeferMin: inst.RestartMaxDeferMin,
			MemRestartMB: inst.MemRestartMb,
		},
		Server: ServerSettings{
			Hostname: cfg.Hostname, MaxPlayers: cfg.MaxPlayers, InstanceID: cfg.InstanceIDCfg, VerifySignatures: cfg.VerifySignatures,
			Disable3rdPerson: cfg.Disable3rdPerson == 1, DisableCrosshair: cfg.DisableCrosshair == 1, ServerTime: cfg.ServerTime,
			TimeAccel: cfg.ServerTimeAccel, NightAccel: cfg.ServerNightAccel, Extra: json.RawMessage(cfg.ExtraJson),
		},
		Mods: []SnapMod{},
		Secrets: SecretState{HasPassword: cfg.PasswordEnc != nil, PasswordVer: cfg.PasswordVer, AdminPasswordVer: cfg.AdminPasswordVer,
			RConPasswordVer: inst.RconPasswordVer},
	}
	mods, err := q.ListInstanceMods(ctx, id)
	if err != nil {
		return Snapshot{}, inst, err
	}
	for _, m := range mods {
		snap.Mods = append(snap.Mods, SnapMod{WorkshopID: m.WorkshopID, Type: m.ModType, LoadOrder: m.LoadOrder, Enabled: m.Enabled == 1,
			CopyKeys: m.CopyKeys == 1, AutoUpdate: m.AutoUpdate == 1, ActiveVersion: m.ActiveVersion, PinnedVersion: m.PinnedVersion})
	}
	return snap, inst, nil
}

// Keys lista as chaves aceitas por "config set" (alem de extra.<chave> e das senhas).
func Keys() []string {
	k := make([]string, 0, len(setters))
	for name := range setters {
		k = append(k, name)
	}
	slices.Sort(k)
	return append(k, "extra.<chave>", "password", "admin_password", "rcon_password")
}

func parseBool(v string) (bool, error) {
	switch strings.ToLower(v) {
	case "1", "true", "sim", "yes", "on":
		return true, nil
	case "0", "false", "nao", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("booleano invalido %q", v)
}

func parseInt(v string, minV, maxV int64) (int64, error) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < minV || n > maxV {
		return 0, fmt.Errorf("inteiro entre %d e %d", minV, maxV)
	}
	return n, nil
}

func optional(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func csv(v string) []string {
	out := []string{}
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var maskRe = regexp.MustCompile(`^(0x)?[0-9a-fA-F]{1,16}$`)

type setter func(s *Snapshot, v string) error

var setters = map[string]setter{
	"name": func(s *Snapshot, v string) error {
		if strings.TrimSpace(v) == "" || len(v) > 80 {
			return errors.New("obrigatorio, ate 80 caracteres")
		}
		s.Instance.Name = v
		return nil
	},
	"cpu_count": func(s *Snapshot, v string) (err error) { s.Instance.CPUCount, err = parseInt(v, 1, 64); return },
	"limit_fps": func(s *Snapshot, v string) (err error) { s.Instance.LimitFPS, err = parseInt(v, 1, 1000); return },
	"cpu_affinity_mask": func(s *Snapshot, v string) error {
		if v != "" && !maskRe.MatchString(v) {
			return errors.New("mascara hexadecimal, ex.: 0x0F")
		}
		s.Instance.CPUAffinityMask = optional(v)
		return nil
	},
	"extra_flags": func(s *Snapshot, v string) error {
		f := csv(v)
		if err := gamecfg.ValidateExtraFlags(f); err != nil {
			return err
		}
		s.Instance.ExtraFlags = f
		return nil
	},
	"auto_restart":       func(s *Snapshot, v string) (err error) { s.Instance.AutoRestart, err = parseBool(v); return },
	"auto_update_server": func(s *Snapshot, v string) (err error) { s.Instance.AutoUpdateServer, err = parseBool(v); return },
	"auto_update_mods":   func(s *Snapshot, v string) (err error) { s.Instance.AutoUpdateMods, err = parseBool(v); return },
	"update_mode": func(s *Snapshot, v string) error {
		if v != "immediate" && v != "scheduled" && v != "manual" {
			return errors.New("immediate, scheduled ou manual")
		}
		s.Instance.UpdateMode = v
		return nil
	},
	"restart_cron": func(s *Snapshot, v string) error {
		if v != "" {
			if _, err := cron.ParseStandard(v); err != nil {
				return fmt.Errorf("cron invalido: %w", err)
			}
		}
		s.Instance.RestartCron = optional(v)
		return nil
	},
	"shutdown_warn_mins": func(s *Snapshot, v string) error {
		out := []int{}
		for _, p := range csv(v) {
			n, err := strconv.Atoi(p)
			if err != nil || n < 0 || n > 120 {
				return errors.New("minutos separados por virgula, ex.: 10,5,1")
			}
			out = append(out, n)
		}
		s.Instance.ShutdownWarnMins = out
		return nil
	},
	"kick_before_shutdown": func(s *Snapshot, v string) (err error) { s.Instance.KickBeforeShutdown, err = parseBool(v); return },
	"backup_before_update": func(s *Snapshot, v string) (err error) { s.Instance.BackupBeforeUpdate, err = parseBool(v); return },
	"backup_retention": func(s *Snapshot, v string) (err error) {
		s.Instance.BackupRetention, err = parseInt(v, 1, 1000)
		return
	},
	"backup_cron": func(s *Snapshot, v string) error {
		if v != "" {
			if _, err := cron.ParseStandard(v); err != nil {
				return fmt.Errorf("cron invalido: %w", err)
			}
		}
		s.Instance.BackupCron = optional(v)
		return nil
	},
	"ready_timeout_sec": func(s *Snapshot, v string) error {
		if v == "" {
			s.Instance.ReadyTimeoutSec = nil
			return nil
		}
		n, err := parseInt(v, 30, 7200)
		s.Instance.ReadyTimeoutSec = &n
		return err
	},
	"restart_when_empty": func(s *Snapshot, v string) (err error) { s.Instance.RestartWhenEmpty, err = parseBool(v); return },
	"restart_max_defer_min": func(s *Snapshot, v string) (err error) {
		s.Instance.RestartMaxDeferMin, err = parseInt(v, 0, 1440)
		return
	},
	"mem_restart_mb": func(s *Snapshot, v string) error {
		if v == "" {
			s.Instance.MemRestartMB = nil
			return nil
		}
		n, err := parseInt(v, 256, 1<<20)
		s.Instance.MemRestartMB = &n
		return err
	},
	"hostname": func(s *Snapshot, v string) error {
		if strings.TrimSpace(v) == "" {
			return errors.New("obrigatorio")
		}
		s.Server.Hostname = v
		return nil
	},
	"max_players":        func(s *Snapshot, v string) (err error) { s.Server.MaxPlayers, err = parseInt(v, 1, 127); return },
	"instance_id":        func(s *Snapshot, v string) (err error) { s.Server.InstanceID, err = parseInt(v, 1, 9999); return },
	"verify_signatures":  func(s *Snapshot, v string) (err error) { s.Server.VerifySignatures, err = parseInt(v, 0, 2); return },
	"disable_3rd_person": func(s *Snapshot, v string) (err error) { s.Server.Disable3rdPerson, err = parseBool(v); return },
	"disable_crosshair":  func(s *Snapshot, v string) (err error) { s.Server.DisableCrosshair, err = parseBool(v); return },
	"server_time": func(s *Snapshot, v string) error {
		if v == "" {
			return errors.New("SystemTime ou AAAA/MM/DD/HH/MM")
		}
		s.Server.ServerTime = v
		return nil
	},
	"server_time_accel": func(s *Snapshot, v string) error {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f <= 0 || f > 24 {
			return errors.New("numero em (0, 24]")
		}
		s.Server.TimeAccel = f
		return nil
	},
	"server_night_accel": func(s *Snapshot, v string) error {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f <= 0 || f > 64 {
			return errors.New("numero em (0, 64]")
		}
		s.Server.NightAccel = f
		return nil
	},
}

// setExtra altera uma chave de extra_json; valor vazio remove. Numeros e booleanos viram literais.
func setExtra(s *Snapshot, key, v string) error {
	m := map[string]any{}
	if len(s.Server.Extra) > 0 {
		dec := json.NewDecoder(strings.NewReader(string(s.Server.Extra)))
		dec.UseNumber()
		if err := dec.Decode(&m); err != nil {
			return err
		}
	}
	switch v {
	case "":
		delete(m, key)
	case "true", "false":
		m[key] = v == "true"
	default:
		if _, err := strconv.ParseFloat(v, 64); err == nil {
			m[key] = json.Number(v)
		} else {
			m[key] = v
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	s.Server.Extra = b
	return nil
}

// validate confere o snapshot gerando os arquivos de mentira (senhas ficticias).
func validate(s Snapshot, inst dbq.Instance) error {
	if _, err := render(s, inst); err != nil {
		return cli.WithCode(cli.ExitUsage, err)
	}
	return nil
}

// Result descreve o resultado de uma mudanca.
type Result struct {
	Rev            int64    `json:"rev"`
	PendingRestart bool     `json:"pending_restart"`
	Warnings       []string `json:"warnings"`
	Snapshot       Snapshot `json:"snapshot"`
}

var rconPwRe = regexp.MustCompile(`^[A-Za-z0-9]{8,64}$`)

func isMissionKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "mission", "mission_folder", "mission_template", "template",
		"extra.mission", "extra.mission_folder", "extra.mission_template", "extra.template", "extra.missions":
		return true
	}
	return false
}

// Set aplica "chave=valor" (varios de uma vez, atomico) e grava uma revisao.
func (s *Service) Set(ctx context.Context, id string, assignments []string, reason, by string) (Result, error) {
	if len(assignments) == 0 {
		return Result{}, usage("nada para alterar: use chave=valor")
	}
	for _, a := range assignments {
		key, _, ok := strings.Cut(a, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		if ok && isMissionKey(key) {
			return Result{}, cli.WithCode(cli.ExitUsage, fmt.Errorf("%w (chave %q)", ErrMissionExclusive, key))
		}
	}
	leave, err := s.enterMutation(id)
	if err != nil {
		return Result{}, err
	}
	defer leave()

	snap, inst, err := s.Current(ctx, id)
	if err != nil {
		return Result{}, err
	}
	type secret struct{ key, value string }
	var secretsSet []secret
	needsRestart := false
	for _, a := range assignments {
		key, val, ok := strings.Cut(a, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		if !ok || key == "" {
			return Result{}, usage("%q nao esta no formato chave=valor", a)
		}
		if key != "auto_restart" {
			needsRestart = true
		}
		switch {
		case key == "password" || key == "admin_password" || key == "rcon_password":
			secretsSet = append(secretsSet, secret{key, val})
		case strings.HasPrefix(key, "extra."):
			if err := setExtra(&snap, strings.TrimPrefix(a[:strings.Index(a, "=")], "extra."), val); err != nil {
				return Result{}, usage("%s: %v", key, err)
			}
		default:
			fn, ok := setters[key]
			if !ok {
				return Result{}, usage("chave desconhecida %q; use uma de: %s", key, strings.Join(Keys(), ", "))
			}
			if err := fn(&snap, val); err != nil {
				return Result{}, usage("%s: %v", key, err)
			}
		}
	}
	for _, sc := range secretsSet {
		switch sc.key {
		case "admin_password":
			if sc.value == "" || strings.ContainsRune(sc.value, '"') || hasControlChar(sc.value) {
				return Result{}, usage("admin_password nao pode ser vazia nem ter aspas ou caracteres de controle")
			}
		case "password":
			if strings.ContainsRune(sc.value, '"') || hasControlChar(sc.value) {
				return Result{}, usage("password nao pode ter aspas nem caracteres de controle")
			}
		case "rcon_password":
			if sc.value != "random" && !rconPwRe.MatchString(sc.value) {
				return Result{}, usage("rcon_password: 8 a 64 letras e numeros, ou 'random'")
			}
		}
	}
	if err := validate(snap, inst); err != nil {
		return Result{}, err
	}

	var res Result
	err = s.Store.InTx(ctx, func(q *dbq.Queries) error {
		if err := writeSettings(ctx, q, id, snap, s.now()); err != nil {
			return err
		}
		for _, sc := range secretsSet {
			if err := s.writeSecret(ctx, q, id, sc.key, sc.value); err != nil {
				return err
			}
		}
		if needsRestart {
			if err := q.MarkConfigPending(ctx, dbq.MarkConfigPendingParams{UpdatedAt: s.now().UnixMilli(), ID: id}); err != nil {
				return err
			}
		}
		rev, snapAfter, err := s.record(ctx, q, id, reason, by, nil)
		res.Rev, res.Snapshot = rev, snapAfter
		return err
	})
	if err != nil {
		return Result{}, err
	}
	active := inst.Status != "stopped" && inst.Status != "crashed" && inst.Status != "crash_loop"
	res.PendingRestart = inst.ConfigPendingRestart == 1 || (needsRestart && active)
	res.Warnings = []string{}
	return res, nil
}

func (s *Service) writeSecret(ctx context.Context, q *dbq.Queries, id, key, value string) error {
	switch key {
	case "password":
		var enc *string
		if value != "" {
			e, err := s.Box.Encrypt(value)
			if err != nil {
				return err
			}
			enc = &e
		}
		return q.SetJoinPassword(ctx, dbq.SetJoinPasswordParams{PasswordEnc: enc, InstanceID: id})
	case "admin_password":
		e, err := s.Box.Encrypt(value)
		if err != nil {
			return err
		}
		return q.SetAdminPassword(ctx, dbq.SetAdminPasswordParams{AdminPasswordEnc: e, InstanceID: id})
	default: // rcon_password
		if value == "random" {
			v, err := secrets.RandomPassword(24)
			if err != nil {
				return err
			}
			value = v
		}
		e, err := s.Box.Encrypt(value)
		if err != nil {
			return err
		}
		return q.SetRconPassword(ctx, dbq.SetRconPasswordParams{RconPasswordEnc: e, ID: id})
	}
}

func writeSettings(ctx context.Context, q *dbq.Queries, id string, snap Snapshot, now time.Time) error {
	flags, _ := json.Marshal(snap.Instance.ExtraFlags)
	warn, _ := json.Marshal(snap.Instance.ShutdownWarnMins)
	in := snap.Instance
	if err := q.UpdateInstanceSettings(ctx, dbq.UpdateInstanceSettingsParams{
		Name: in.Name, CpuCount: in.CPUCount, LimitFps: in.LimitFPS, CpuAffinityMask: in.CPUAffinityMask, ExtraCliFlagsJson: string(flags),
		AutoRestart: b2i(in.AutoRestart), AutoUpdateServer: b2i(in.AutoUpdateServer), AutoUpdateMods: b2i(in.AutoUpdateMods), UpdateMode: in.UpdateMode, RestartCron: in.RestartCron,
		ShutdownWarnMinsJson: string(warn), KickBeforeShutdown: b2i(in.KickBeforeShutdown), BackupBeforeUpd: b2i(in.BackupBeforeUpdate),
		BackupRetention: in.BackupRetention, BackupCron: in.BackupCron, ReadyTimeoutSec: in.ReadyTimeoutSec, RestartWhenEmpty: b2i(in.RestartWhenEmpty),
		RestartMaxDeferMin: in.RestartMaxDeferMin, MemRestartMb: in.MemRestartMB, UpdatedAt: now.UnixMilli(), ID: id,
	}); err != nil {
		return err
	}
	sv := snap.Server
	extra := string(sv.Extra)
	if extra == "" {
		extra = "{}"
	}
	return q.UpdateServerSettings(ctx, dbq.UpdateServerSettingsParams{
		Hostname: sv.Hostname, MaxPlayers: sv.MaxPlayers, InstanceIDCfg: sv.InstanceID, VerifySignatures: sv.VerifySignatures,
		Disable3rdPerson: b2i(sv.Disable3rdPerson), DisableCrosshair: b2i(sv.DisableCrosshair), ServerTime: sv.ServerTime,
		ServerTimeAccel: sv.TimeAccel, ServerNightAccel: sv.NightAccel, ExtraJson: extra, InstanceID: id,
	})
}

// Record grava uma revisao com o estado atual (ex.: depois de mudancas de mods feitas fora de Set).
func (s *Service) Record(ctx context.Context, id, reason, by string) (int64, error) {
	var rev int64
	err := s.Store.InTx(ctx, func(q *dbq.Queries) error {
		var err error
		rev, _, err = s.record(ctx, q, id, reason, by, nil)
		return err
	})
	return rev, err
}

func (s *Service) record(ctx context.Context, q *dbq.Queries, id, reason, by string, restoredFrom *int64) (int64, Snapshot, error) {
	snap, _, err := current(ctx, q, id)
	if err != nil {
		return 0, snap, err
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return 0, snap, err
	}
	rev, err := q.NextRevision(ctx, id)
	if err != nil {
		return 0, snap, err
	}
	var rsn *string
	if reason != "" {
		rsn = &reason
	}
	if err := q.InsertRevision(ctx, dbq.InsertRevisionParams{InstanceID: id, Rev: rev, SnapshotJson: string(b), Reason: rsn,
		RestoredFromRev: restoredFrom, CreatedBy: by, CreatedAt: s.now().UnixMilli()}); err != nil {
		return 0, snap, err
	}
	keep := int64(100)
	if s.Cfg != nil && s.Cfg.ConfigHistoryMax > 0 {
		keep = int64(s.Cfg.ConfigHistoryMax)
	}
	if err := q.PruneRevisions(ctx, dbq.PruneRevisionsParams{InstanceID: id, Cutoff: rev - keep}); err != nil {
		return 0, snap, err
	}
	return rev, snap, nil
}

// History lista as revisoes.
func (s *Service) History(ctx context.Context, id string) ([]dbq.ConfigRevision, error) {
	return s.Store.R.ListRevisions(ctx, id)
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7F {
			return true
		}
	}
	return false
}

func (s *Service) revisionWithRaw(ctx context.Context, id string, rev int64) (Snapshot, string, error) {
	r, err := s.Store.R.GetRevision(ctx, dbq.GetRevisionParams{InstanceID: id, Rev: rev})
	if err != nil {
		return Snapshot{}, "", usage("revisao %d de %s nao existe", rev, id)
	}
	var snap Snapshot
	if err := json.Unmarshal([]byte(r.SnapshotJson), &snap); err != nil {
		return Snapshot{}, "", fmt.Errorf("revisao %d ilegivel: %w", rev, err)
	}
	return snap, r.SnapshotJson, nil
}

func (s *Service) revision(ctx context.Context, id string, rev int64) (Snapshot, error) {
	snap, _, err := s.revisionWithRaw(ctx, id, rev)
	return snap, err
}

func snapshotHasInstanceField(raw, field string) bool {
	var doc struct {
		Instance map[string]json.RawMessage `json:"instance"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil || doc.Instance == nil {
		return false
	}
	_, ok := doc.Instance[field]
	return ok
}

// Restore cria uma revisao nova igual a rev, preservando as senhas atuais (spec §4.8).
func (s *Service) Restore(ctx context.Context, id string, rev int64, by string) (Result, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return Result{}, err
	}
	defer leave()

	snap, rawSnap, err := s.revisionWithRaw(ctx, id, rev)
	if err != nil {
		return Result{}, err
	}
	cur, inst, err := s.Current(ctx, id)
	if err != nil {
		return Result{}, err
	}
	if !snapshotHasInstanceField(rawSnap, "auto_restart") {
		snap.Instance.AutoRestart = cur.Instance.AutoRestart
	}
	warnings := []string{}
	if snap.Instance.MissionFolder != "" && snap.Instance.MissionFolder != cur.Instance.MissionFolder {
		warnings = append(warnings, fmt.Sprintf("a revisao usava a missao %q; a missao atual %q foi mantida (troque pela operacao exclusiva de missao)",
			snap.Instance.MissionFolder, cur.Instance.MissionFolder))
	}
	snap.Instance.MissionFolder = cur.Instance.MissionFolder
	if snap.Secrets.HasPassword != cur.Secrets.HasPassword {
		warnings = append(warnings, "a revisao tinha senha de entrada "+map[bool]string{true: "definida", false: "vazia"}[snap.Secrets.HasPassword]+
			"; as senhas atuais foram mantidas (use 'config set password=' para mudar)")
	}
	// Mods: versao coletada pelo GC volta sem versao e e baixada de novo; mod local ausente e erro.
	var redownload []string
	var missingLocal []string
	for i, m := range snap.Mods {
		mod, err := s.Store.R.GetMod(ctx, m.WorkshopID)
		local := strings.HasPrefix(m.WorkshopID, "local_")
		if err != nil {
			if local {
				missingLocal = append(missingLocal, m.WorkshopID)
				continue
			}
			return Result{}, cli.Codef(cli.ExitPrecondition, "o mod %s da revisao nao existe mais; adicione-o com 'ord mod add'", m.WorkshopID)
		}
		for _, v := range []*string{m.ActiveVersion, m.PinnedVersion} {
			if v == nil {
				continue
			}
			if _, err := s.Store.R.GetModVersion(ctx, dbq.GetModVersionParams{WorkshopID: m.WorkshopID, Version: *v}); err == nil {
				continue
			}
			if mod.Source == "local" {
				missingLocal = append(missingLocal, m.WorkshopID+"@"+*v)
				continue
			}
			snap.Mods[i].ActiveVersion, snap.Mods[i].PinnedVersion = nil, nil
			redownload = append(redownload, m.WorkshopID)
			warnings = append(warnings, fmt.Sprintf("a versao %s de %s foi coletada pelo GC; o mod sera baixado de novo", *v, m.WorkshopID))
			break
		}
	}
	if len(missingLocal) > 0 {
		return Result{}, cli.Codef(cli.ExitPrecondition, "mods locais ausentes no deposito: %s (reimporte com 'ord mod import-local')", strings.Join(missingLocal, ", "))
	}
	snap.Secrets = cur.Secrets
	if err := validate(snap, inst); err != nil {
		return Result{}, err
	}

	var res Result
	err = s.Store.InTx(ctx, func(q *dbq.Queries) error {
		if err := writeSettings(ctx, q, id, snap, s.now()); err != nil {
			return err
		}
		if err := q.DeleteInstanceMods(ctx, id); err != nil {
			return err
		}
		for _, m := range snap.Mods {
			if err := q.RestoreInstanceMod(ctx, dbq.RestoreInstanceModParams{InstanceID: id, WorkshopID: m.WorkshopID, ModType: m.Type,
				LoadOrder: m.LoadOrder, Enabled: b2i(m.Enabled), CopyKeys: b2i(m.CopyKeys), AutoUpdate: b2i(m.AutoUpdate),
				ActiveVersion: m.ActiveVersion, PinnedVersion: m.PinnedVersion}); err != nil {
				return err
			}
		}
		if err := q.MarkConfigPending(ctx, dbq.MarkConfigPendingParams{UpdatedAt: s.now().UnixMilli(), ID: id}); err != nil {
			return err
		}
		from := rev
		newRev, after, err := s.record(ctx, q, id, fmt.Sprintf("restore da revisao %d", rev), by, &from)
		res.Rev, res.Snapshot = newRev, after
		return err
	})
	if err != nil {
		return Result{}, err
	}
	for _, m := range redownload {
		if s.Mods != nil {
			if _, err := s.Mods.EnqueueDownload(ctx, m, by); err != nil {
				warnings = append(warnings, "falha ao re-enfileirar "+m+": "+err.Error())
			}
		}
	}
	res.Warnings = warnings
	res.PendingRestart = inst.Status != "stopped" && inst.Status != "crashed" && inst.Status != "crash_loop"
	return res, nil
}
