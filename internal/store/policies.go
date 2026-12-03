package store

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Chaves operacionais nao sensiveis persistidas em daemon_settings (ADR-05).
// As chaves mod_check_interval_sec e server_check_interval_sec continuam sob controle
// exclusivo de internal/updates (fonte unica de verdade de agendamento).
const (
	PolicyClientUpdateMaxDelaySec = "client_update_max_delay_sec"
	PolicyDepotKeepVersions       = "depot_keep_versions"
	PolicyLogRetentionDays        = "log_retention_days"
	PolicyWipeRetentionDays       = "wipe_retention_days"
	PolicySteamCMDRetries         = "steamcmd_retries"

	SourceDefault  = "default"
	SourceOverride = "override"

	// Limites seguros de validacao das politicas operacionais.
	MinClientUpdateMaxDelaySec int64 = 60    // 0 tambem e valido (rollout imediato em scheduled)
	MaxClientUpdateMaxDelaySec int64 = 86400 // 24 h
	MinDepotKeepVersions       int64 = 1
	MaxDepotKeepVersions       int64 = 20
	MinRetentionDays           int64 = 1
	MaxRetentionDays           int64 = 365
	MinSteamCMDRetries         int64 = 0
	MaxSteamCMDRetries         int64 = 10

	// Padroes de seguranca caso Config nao seja informado.
	DefaultClientUpdateMaxDelaySec int64 = 1800 // 30 m
	DefaultDepotKeepVersions       int64 = 2
	DefaultLogRetentionDays        int64 = 14
	DefaultWipeRetentionDays       int64 = 30
	DefaultSteamCMDRetries         int64 = 3
)

type policySpec struct {
	key       string
	subsystem string
	min       int64
	max       int64
	allowZero bool
}

var operationalPolicySpecs = []policySpec{
	{
		key:       PolicyClientUpdateMaxDelaySec,
		subsystem: "updates",
		min:       MinClientUpdateMaxDelaySec,
		max:       MaxClientUpdateMaxDelaySec,
		allowZero: true,
	},
	{
		key:       PolicyDepotKeepVersions,
		subsystem: "maintenance",
		min:       MinDepotKeepVersions,
		max:       MaxDepotKeepVersions,
	},
	{
		key:       PolicyLogRetentionDays,
		subsystem: "maintenance",
		min:       MinRetentionDays,
		max:       MaxRetentionDays,
	},
	{
		key:       PolicyWipeRetentionDays,
		subsystem: "maintenance",
		min:       MinRetentionDays,
		max:       MaxRetentionDays,
	},
	{
		key:       PolicySteamCMDRetries,
		subsystem: "steamcmd_worker",
		min:       MinSteamCMDRetries,
		max:       MaxSteamCMDRetries,
	},
}

func policySpecFor(key string) (policySpec, bool) {
	for _, s := range operationalPolicySpecs {
		if s.key == key {
			return s, true
		}
	}
	return policySpec{}, false
}

// OperationalPolicyKeys devolve as chaves operacionais permitidas em ordem canonica.
func OperationalPolicyKeys() []string {
	out := make([]string, len(operationalPolicySpecs))
	for i, s := range operationalPolicySpecs {
		out[i] = s.key
	}
	return out
}

// IsOperationalPolicyKey informa se key pertence a lista fechada de politicas operacionais.
func IsOperationalPolicyKey(key string) bool {
	_, ok := policySpecFor(key)
	return ok
}

// ValidateOperationalPolicy confere se a chave pertence a lista permitida e o valor esta na faixa segura.
func ValidateOperationalPolicy(key string, val int64) error {
	sp, ok := policySpecFor(key)
	if !ok {
		return cli.Codef(cli.ExitUsage, "politica operacional desconhecida: %q", key)
	}
	if sp.allowZero && val == 0 {
		return nil
	}
	if val < sp.min || val > sp.max {
		if sp.allowZero {
			return cli.Codef(cli.ExitUsage, "%s deve ser 0 ou estar entre %d e %d", key, sp.min, sp.max)
		}
		return cli.Codef(cli.ExitUsage, "%s deve estar entre %d e %d", key, sp.min, sp.max)
	}
	return nil
}

// PolicyEntry descreve o valor efetivo, o padrao de config e a origem de uma politica operacional.
type PolicyEntry struct {
	Key          string `json:"key"`
	Subsystem    string `json:"subsystem"`
	Value        int64  `json:"value"`
	DefaultValue int64  `json:"default_value"`
	Source       string `json:"source"` // "default" | "override"
	Min          int64  `json:"min"`
	Max          int64  `json:"max"`
	AllowZero    bool   `json:"allow_zero,omitempty"`
	UpdatedBy    string `json:"updated_by,omitempty"`
	UpdatedAt    *int64 `json:"updated_at,omitempty"`
}

// OperationalPoliciesSnapshot e o retrato imutavel das 5 politicas operacionais nao sensiveis.
type OperationalPoliciesSnapshot struct {
	ClientUpdateMaxDelaySec PolicyEntry `json:"client_update_max_delay_sec"`
	DepotKeepVersions       PolicyEntry `json:"depot_keep_versions"`
	LogRetentionDays        PolicyEntry `json:"log_retention_days"`
	WipeRetentionDays       PolicyEntry `json:"wipe_retention_days"`
	SteamCMDRetries         PolicyEntry `json:"steamcmd_retries"`
}

// OperationalPoliciesPatch representa um conjunto parcial de overrides a aplicar (nil = manter).
type OperationalPoliciesPatch struct {
	ClientUpdateMaxDelaySec *int64 `json:"client_update_max_delay_sec,omitempty"`
	DepotKeepVersions       *int64 `json:"depot_keep_versions,omitempty"`
	LogRetentionDays        *int64 `json:"log_retention_days,omitempty"`
	WipeRetentionDays       *int64 `json:"wipe_retention_days,omitempty"`
	SteamCMDRetries         *int64 `json:"steamcmd_retries,omitempty"`
}

// PolicyChange descreve uma alteracao efetiva de politica (sem segredos, ADR-05).
type PolicyChange struct {
	Key        string `json:"key"`
	PrevValue  int64  `json:"prev_value"`
	NextValue  int64  `json:"next_value"`
	PrevSource string `json:"prev_source"`
	NextSource string `json:"next_source"`
}

type policyOverride struct {
	value     int64
	updatedBy string
	updatedAt int64
}

// OperationalPolicies mantem em memoria as 5 politicas operacionais nao sensiveis com fallback
// para config.Config e persistencia atomica em daemon_settings (ord.db), sem editar ord.toml.
type OperationalPolicies struct {
	st  *Store
	now func() time.Time

	defaults map[string]int64

	writeMu   sync.Mutex   // serializa escritas/cargas no SQLite sem bloquear leitores
	mu        sync.RWMutex // protege overrides em memoria para leitura concorrente (-race)
	overrides map[string]policyOverride
}

// NewOperationalPolicies cria o provedor de politicas com fallback para os valores de cfg.
func NewOperationalPolicies(st *Store, cfg *config.Config) *OperationalPolicies {
	defs := map[string]int64{
		PolicyClientUpdateMaxDelaySec: DefaultClientUpdateMaxDelaySec,
		PolicyDepotKeepVersions:       DefaultDepotKeepVersions,
		PolicyLogRetentionDays:        DefaultLogRetentionDays,
		PolicyWipeRetentionDays:       DefaultWipeRetentionDays,
		PolicySteamCMDRetries:         DefaultSteamCMDRetries,
	}
	if cfg != nil {
		if sec := int64(cfg.ClientUpdateMaxDelay / time.Second); sec >= 0 {
			defs[PolicyClientUpdateMaxDelaySec] = sec
		}
		if cfg.DepotKeepVersions >= 1 {
			defs[PolicyDepotKeepVersions] = int64(cfg.DepotKeepVersions)
		}
		if cfg.LogRetentionDays >= 1 {
			defs[PolicyLogRetentionDays] = int64(cfg.LogRetentionDays)
		}
		if cfg.WipeRetentionDays >= 1 {
			defs[PolicyWipeRetentionDays] = int64(cfg.WipeRetentionDays)
		}
		if cfg.SteamCMDRetries >= 0 {
			defs[PolicySteamCMDRetries] = int64(cfg.SteamCMDRetries)
		}
	}
	return &OperationalPolicies{
		st:        st,
		now:       time.Now,
		defaults:  defs,
		overrides: map[string]policyOverride{},
	}
}

// Load carrega os overrides permitidos de daemon_settings no SQLite, ignorando chaves
// pertencentes a outros subsistemas (como mod_check_interval_sec/server_check_interval_sec)
// ou valores fora da faixa segura.
func (p *OperationalPolicies) Load(ctx context.Context) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()

	loaded := map[string]policyOverride{}
	if p.st != nil {
		rows, err := p.st.R.ListDaemonSettings(ctx)
		if err != nil {
			return fmt.Errorf("policies: lendo daemon_settings: %w", err)
		}
		for _, r := range rows {
			if !IsOperationalPolicyKey(r.Key) {
				continue
			}
			val, err := strconv.ParseInt(strings.TrimSpace(r.Value), 10, 64)
			if err != nil {
				continue
			}
			if err := ValidateOperationalPolicy(r.Key, val); err != nil {
				continue
			}
			loaded[r.Key] = policyOverride{
				value:     val,
				updatedBy: r.UpdatedBy,
				updatedAt: r.UpdatedAt,
			}
		}
	}

	p.mu.Lock()
	p.overrides = loaded
	p.mu.Unlock()
	return nil
}

// ClientUpdateMaxDelay devolve o atraso maximo efetivo de rollout de mods de cliente e servidor.
func (p *OperationalPolicies) ClientUpdateMaxDelay() time.Duration {
	return time.Duration(p.effective(PolicyClientUpdateMaxDelaySec)) * time.Second
}

// DepotKeepVersions devolve a quantidade efetiva de versoes recentes mantidas por mod no GC.
func (p *OperationalPolicies) DepotKeepVersions() int {
	return int(p.effective(PolicyDepotKeepVersions))
}

// LogRetentionDays devolve a retencao efetiva (em dias) de logs das instancias.
func (p *OperationalPolicies) LogRetentionDays() int {
	return int(p.effective(PolicyLogRetentionDays))
}

// WipeRetentionDays devolve a retencao efetiva (em dias) de snapshots de wipe.
func (p *OperationalPolicies) WipeRetentionDays() int {
	return int(p.effective(PolicyWipeRetentionDays))
}

// SteamCMDRetries devolve o numero efetivo de retentativas do SteamCMD para falhas transitorias.
func (p *OperationalPolicies) SteamCMDRetries() int {
	return int(p.effective(PolicySteamCMDRetries))
}

func (p *OperationalPolicies) effective(key string) int64 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if ov, ok := p.overrides[key]; ok {
		return ov.value
	}
	return p.defaults[key]
}

// Snapshot devolve o retrato completo das 5 politicas operacionais e suas origens.
func (p *OperationalPolicies) Snapshot() OperationalPoliciesSnapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.snapshotLocked()
}

// Entries devolve as 5 politicas operacionais em ordem canonica.
func (p *OperationalPolicies) Entries() []PolicyEntry {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]PolicyEntry, len(operationalPolicySpecs))
	for i, sp := range operationalPolicySpecs {
		out[i] = p.entryLocked(sp)
	}
	return out
}

func (p *OperationalPolicies) snapshotLocked() OperationalPoliciesSnapshot {
	return OperationalPoliciesSnapshot{
		ClientUpdateMaxDelaySec: p.entryLocked(operationalPolicySpecs[0]),
		DepotKeepVersions:       p.entryLocked(operationalPolicySpecs[1]),
		LogRetentionDays:        p.entryLocked(operationalPolicySpecs[2]),
		WipeRetentionDays:       p.entryLocked(operationalPolicySpecs[3]),
		SteamCMDRetries:         p.entryLocked(operationalPolicySpecs[4]),
	}
}

func (p *OperationalPolicies) entryLocked(sp policySpec) PolicyEntry {
	def := p.defaults[sp.key]
	entry := PolicyEntry{
		Key:          sp.key,
		Subsystem:    sp.subsystem,
		Value:        def,
		DefaultValue: def,
		Source:       SourceDefault,
		Min:          sp.min,
		Max:          sp.max,
		AllowZero:    sp.allowZero,
	}
	if ov, ok := p.overrides[sp.key]; ok {
		ts := ov.updatedAt
		entry.Value = ov.value
		entry.Source = SourceOverride
		entry.UpdatedBy = ov.updatedBy
		entry.UpdatedAt = &ts
	}
	return entry
}

type policyUpdateItem struct {
	key string
	val int64
}

func collectPatchItems(patch OperationalPoliciesPatch) ([]policyUpdateItem, error) {
	items := make([]policyUpdateItem, 0, len(operationalPolicySpecs))
	add := func(key string, ptr *int64) error {
		if ptr == nil {
			return nil
		}
		if err := ValidateOperationalPolicy(key, *ptr); err != nil {
			return err
		}
		items = append(items, policyUpdateItem{key: key, val: *ptr})
		return nil
	}
	if err := add(PolicyClientUpdateMaxDelaySec, patch.ClientUpdateMaxDelaySec); err != nil {
		return nil, err
	}
	if err := add(PolicyDepotKeepVersions, patch.DepotKeepVersions); err != nil {
		return nil, err
	}
	if err := add(PolicyLogRetentionDays, patch.LogRetentionDays); err != nil {
		return nil, err
	}
	if err := add(PolicyWipeRetentionDays, patch.WipeRetentionDays); err != nil {
		return nil, err
	}
	if err := add(PolicySteamCMDRetries, patch.SteamCMDRetries); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, cli.Codef(cli.ExitUsage, "nenhuma politica operacional informada para atualizar")
	}
	return items, nil
}

// Update valida, persiste atomicamente (InTx) em daemon_settings e aplica em memoria os overrides
// informados no patch, sem reiniciar o daemon nem tocar em instancias DayZ.
func (p *OperationalPolicies) Update(ctx context.Context, patch OperationalPoliciesPatch, actor string) (OperationalPoliciesSnapshot, []PolicyChange, error) {
	items, err := collectPatchItems(patch)
	if err != nil {
		return OperationalPoliciesSnapshot{}, nil, err
	}
	actor = normalizePolicyActor(actor)

	p.writeMu.Lock()
	defer p.writeMu.Unlock()

	nowMs := p.now().UnixMilli()
	if p.st != nil {
		if err := p.st.InTx(ctx, func(q *dbq.Queries) error {
			for _, it := range items {
				if err := q.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
					Key:       it.key,
					Value:     strconv.FormatInt(it.val, 10),
					UpdatedBy: actor,
					UpdatedAt: nowMs,
				}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return OperationalPoliciesSnapshot{}, nil, fmt.Errorf("policies: salvando daemon_settings: %w", err)
		}
	}

	p.mu.Lock()
	changes := make([]PolicyChange, 0, len(items))
	for _, it := range items {
		prevVal := p.defaults[it.key]
		prevSrc := SourceDefault
		if cur, ok := p.overrides[it.key]; ok {
			prevVal = cur.value
			prevSrc = SourceOverride
		}
		p.overrides[it.key] = policyOverride{
			value:     it.val,
			updatedBy: actor,
			updatedAt: nowMs,
		}
		if prevVal != it.val || prevSrc != SourceOverride {
			changes = append(changes, PolicyChange{
				Key:        it.key,
				PrevValue:  prevVal,
				NextValue:  it.val,
				PrevSource: prevSrc,
				NextSource: SourceOverride,
			})
		}
	}
	snap := p.snapshotLocked()
	p.mu.Unlock()
	return snap, changes, nil
}

// Reset remove overrides de daemon_settings (DeleteDaemonSetting em InTx) restaurando o padrao de
// config.Config. Sem chaves informadas, restaura todas as 5 politicas operacionais (nunca remove
// chaves de agendamento de internal/updates).
func (p *OperationalPolicies) Reset(ctx context.Context, keys ...string) (OperationalPoliciesSnapshot, []PolicyChange, error) {
	target := keys
	if len(target) == 0 {
		target = OperationalPolicyKeys()
	} else {
		seen := make(map[string]struct{}, len(keys))
		dedup := make([]string, 0, len(keys))
		for _, k := range keys {
			if !IsOperationalPolicyKey(k) {
				return OperationalPoliciesSnapshot{}, nil, cli.Codef(cli.ExitUsage, "politica operacional desconhecida: %q", k)
			}
			if _, ok := seen[k]; ok {
				continue
			}
			seen[k] = struct{}{}
			dedup = append(dedup, k)
		}
		target = dedup
	}

	p.writeMu.Lock()
	defer p.writeMu.Unlock()

	if p.st != nil {
		if err := p.st.InTx(ctx, func(q *dbq.Queries) error {
			for _, k := range target {
				if err := q.DeleteDaemonSetting(ctx, k); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return OperationalPoliciesSnapshot{}, nil, fmt.Errorf("policies: removendo override de daemon_settings: %w", err)
		}
	}

	p.mu.Lock()
	changes := make([]PolicyChange, 0, len(target))
	for _, k := range target {
		if cur, ok := p.overrides[k]; ok {
			delete(p.overrides, k)
			changes = append(changes, PolicyChange{
				Key:        k,
				PrevValue:  cur.value,
				NextValue:  p.defaults[k],
				PrevSource: SourceOverride,
				NextSource: SourceDefault,
			})
		}
	}
	snap := p.snapshotLocked()
	p.mu.Unlock()
	return snap, changes, nil
}

func normalizePolicyActor(actor string) string {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return "system"
	}
	return actor
}
