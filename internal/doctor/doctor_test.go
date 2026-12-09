package doctor_test

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/doctor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/firewall"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/platform"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

func find(fs []doctor.Finding, check string) (doctor.Finding, bool) {
	for _, f := range fs {
		if f.Check == check {
			return f, true
		}
	}
	return doctor.Finding{}, false
}

func TestDoctor(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	defer func() { _ = st.Close() }()

	key, _ := secrets.GenerateKey()
	cfg := &config.Config{DataDir: dir, DepotDir: filepath.Join(dir, "depot"), SteamCMDPath: filepath.Join(dir, "nao", "steamcmd.exe"),
		MasterKey: hex.EncodeToString(key), Env: "development"}

	fs := doctor.Run(ctx, cfg, st, doctor.Options{})
	f, _ := find(fs, "migrations")
	assert.Equal(t, doctor.Error, f.Level, "banco sem migracao")
	require.True(t, doctor.HasErrors(fs))

	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	// instancia parada com mod cuja junction nao existe, messages.xml com shutdown e outro gerenciador
	root := filepath.Join(dir, "instances", "i1")
	server := filepath.Join(root, "server")
	require.NoError(t, os.MkdirAll(filepath.Join(server, "battleye"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(server, platform.ServerBinary), []byte("x"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(server, "battleye", platform.BattlEyeLib), []byte("x"), 0o640))
	msgDir := filepath.Join(server, "mpmissions", "ord.chernarusplus", "db")
	require.NoError(t, os.MkdirAll(msgDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(msgDir, "messages.xml"), []byte("<messages><message><deadline>240</deadline><shutdown>1</shutdown></message></messages>"), 0o640))
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".dayz-manager"), 0o750))
	require.NoError(t, os.MkdirAll(depot.VersionDir(cfg.DepotDir, "111", "1"), 0o750))
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{ID: "i1", Name: "i1", RootPath: root,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus", PortSlot: 0, GamePort: 32302,
		QueryPort: 32316, RconPort: 32310, RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1}))
	_, _ = st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('111','CF','steam')`)
	_, _ = st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('111','1',?,1,'h',1)`, depot.VersionDir(cfg.DepotDir, "111", "1"))
	_, _ = st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('i1','111','mod',1,1,'1')`)

	fs = doctor.Run(ctx, cfg, st, doctor.Options{})
	for check, level := range map[string]string{"master_key": doctor.OK, "audit_chain": doctor.OK, "steamcmd": doctor.Warn,
		"junctions": doctor.Error, "other_manager": doctor.Warn, "messages_xml": doctor.Warn} {
		f, ok := find(fs, check)
		require.True(t, ok, check)
		assert.Equal(t, level, f.Level, "%s: %s", check, f.Message)
	}

	fs = doctor.Run(ctx, cfg, st, doctor.Options{Fix: true})
	f, _ = find(fs, "junctions")
	assert.Equal(t, doctor.Fixed, f.Level)
	got, err := depot.ReadJunction(filepath.Join(server, "@CF"))
	require.NoError(t, err)
	assert.Equal(t, depot.VersionDir(cfg.DepotDir, "111", "1"), got)
	fs = doctor.Run(ctx, cfg, st, doctor.Options{})
	f, _ = find(fs, "junctions")
	assert.Equal(t, doctor.OK, f.Level)

	// regra Allow generica do executavel: aviso ate existir o Block do RCon
	exe := filepath.Join(server, platform.ServerBinary)
	rules := []firewall.AppRule{{Name: "DayZ dedicated server", Program: exe, Action: "Allow", Direction: "Inbound", Enabled: "True", LocalPort: "Any"}}
	list := func(context.Context) ([]firewall.AppRule, error) { return rules, nil }
	fs = doctor.Run(ctx, cfg, st, doctor.Options{ListRules: list})
	f, ok := find(fs, "firewall_generic")
	require.True(t, ok)
	assert.Equal(t, doctor.Warn, f.Level, f.Message)
	assert.Contains(t, f.Message, "32310")
	rules = append(rules, firewall.AppRule{Name: "ToxicLoopZ i1 RCon bloqueio", Program: exe, Action: "Block", Direction: "Inbound", Enabled: "True", LocalPort: "32310"})
	fs = doctor.Run(ctx, cfg, st, doctor.Options{ListRules: list})
	f, _ = find(fs, "firewall_generic")
	assert.Equal(t, doctor.OK, f.Level, f.Message)
}

func TestDoctorSubsystemsPaused(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	key, _ := secrets.GenerateKey()
	cfg := &config.Config{DataDir: root, DBPath: filepath.Join(root, "ord.db"), Env: "development", MasterKey: hex.EncodeToString(key)}
	st, err := store.Open(ctx, cfg.DBPath)
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	fs := doctor.Run(ctx, cfg, st, doctor.Options{
		PausedSubsystems: func(context.Context) ([]string, error) { return []string{"updates", "liveness"}, nil },
	})
	f, ok := find(fs, "subsystems_paused")
	require.True(t, ok)
	assert.Equal(t, doctor.Warn, f.Level)
	assert.Contains(t, f.Message, "updates")
	assert.Contains(t, f.Message, "liveness")

	fs = doctor.Run(ctx, cfg, st, doctor.Options{
		PausedSubsystems: func(context.Context) ([]string, error) { return nil, nil },
	})
	f, ok = find(fs, "subsystems_paused")
	require.True(t, ok)
	assert.Equal(t, doctor.OK, f.Level)
}

func TestDoctorLegacyJunctionMigrationStoppedVsRunning(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	key, _ := secrets.GenerateKey()
	cfg := &config.Config{DataDir: dir, DepotDir: filepath.Join(dir, "depot"), SteamCMDPath: filepath.Join(dir, "steamcmd.exe"),
		MasterKey: hex.EncodeToString(key), Env: "development"}

	root := filepath.Join(dir, "instances", "i1")
	server := filepath.Join(root, "server")
	require.NoError(t, os.MkdirAll(filepath.Join(server, "battleye"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(server, platform.ServerBinary), []byte("x"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(server, "battleye", platform.BattlEyeLib), []byte("x"), 0o640))
	verDir := depot.VersionDir(cfg.DepotDir, "111", "1")
	require.NoError(t, os.MkdirAll(verDir, 0o750))

	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{ID: "i1", Name: "i1", RootPath: root,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus", PortSlot: 0, GamePort: 32302,
		QueryPort: 32316, RconPort: 32310, RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1}))
	_, _ = st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('111','Community Online Tools','steam')`)
	_, _ = st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('111','1',?,1,'h',1)`, verDir)
	_, _ = st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('i1','111','mod',1,1,'1')`)

	// Junction legada @111 existente.
	require.NoError(t, depot.CreateJunction(filepath.Join(server, "@111"), verDir))

	// Instancia rodando: apenas Warn mesmo com Fix=true (ADR-03: nao toca em instancia ativa).
	_, _ = st.Write.Exec(`UPDATE instances SET status = 'running' WHERE id = 'i1'`)
	fs := doctor.Run(ctx, cfg, st, doctor.Options{Fix: true, ListRules: func(context.Context) ([]firewall.AppRule, error) { return nil, nil }})
	f, ok := find(fs, "junctions")
	require.True(t, ok)
	assert.Equal(t, doctor.Warn, f.Level)
	assert.True(t, depot.IsJunction(filepath.Join(server, "@111")), "instancia rodando mantem @111 ate o proximo boot")
	assert.False(t, depot.IsJunction(filepath.Join(server, "@Community_Online_Tools")))

	// Instancia parada: Error sem --fix e migra com --fix.
	_, _ = st.Write.Exec(`UPDATE instances SET status = 'stopped' WHERE id = 'i1'`)
	fs = doctor.Run(ctx, cfg, st, doctor.Options{ListRules: func(context.Context) ([]firewall.AppRule, error) { return nil, nil }})
	f, _ = find(fs, "junctions")
	assert.Equal(t, doctor.Error, f.Level)

	fs = doctor.Run(ctx, cfg, st, doctor.Options{Fix: true, ListRules: func(context.Context) ([]firewall.AppRule, error) { return nil, nil }})
	f, _ = find(fs, "junctions")
	assert.Equal(t, doctor.Fixed, f.Level)
	assert.False(t, depot.IsJunction(filepath.Join(server, "@111")))
	got, err := depot.ReadJunction(filepath.Join(server, "@Community_Online_Tools"))
	require.NoError(t, err)
	assert.Equal(t, verDir, got)

	fs = doctor.Run(ctx, cfg, st, doctor.Options{ListRules: func(context.Context) ([]firewall.AppRule, error) { return nil, nil }})
	f, _ = find(fs, "junctions")
	assert.Equal(t, doctor.OK, f.Level)
}

func TestDoctorVerifiesHybridLegacyAndHMACAuditChain(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	cfg := &config.Config{DataDir: root, DBPath: filepath.Join(root, "ord.db"), Env: "development", MasterKey: hex.EncodeToString(key)}
	st, err := store.Open(ctx, cfg.DBPath)
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	// Registro legado SHA-256 + registro novo assinado com HMAC derivado da master_key.
	require.NoError(t, audit.New(st).Record(ctx, audit.Entry{ActorType: audit.ActorSystem, ActorID: "ordd", Action: "legacy.evt", Result: audit.ResultSuccess}))
	hmacAud, err := audit.NewFromMasterKey(st, key)
	require.NoError(t, err)
	require.NoError(t, hmacAud.Record(ctx, audit.Entry{ActorType: audit.ActorSystem, ActorID: "ordd", Action: "hmac.evt", Result: audit.ResultSuccess}))

	fs := doctor.Run(ctx, cfg, st, doctor.Options{})
	f, ok := find(fs, "audit_chain")
	require.True(t, ok)
	assert.Equal(t, doctor.OK, f.Level, f.Message)
	assert.Contains(t, f.Message, "2 linhas")

	// Com outra master_key, o doctor deve detectar falha na assinatura HMAC.
	otherKey, err := secrets.GenerateKey()
	require.NoError(t, err)
	cfgWrong := &config.Config{DataDir: root, DBPath: cfg.DBPath, Env: "development", MasterKey: hex.EncodeToString(otherKey)}
	fsWrong := doctor.Run(ctx, cfgWrong, st, doctor.Options{})
	fWrong, ok := find(fsWrong, "audit_chain")
	require.True(t, ok)
	assert.Equal(t, doctor.Error, fWrong.Level, fWrong.Message)
}
