package settings_test

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/backup"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/doctor"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/firewall"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/settings"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

type fakeLifecycle struct {
	st          *store.Store
	withStopped func(ctx context.Context, id string, fn func(dbq.Instance) error) error
}

func (f *fakeLifecycle) WithStopped(ctx context.Context, id string, fn func(dbq.Instance) error) error {
	if f.withStopped != nil {
		return f.withStopped(ctx, id, fn)
	}
	inst, err := f.st.R.GetInstance(ctx, id)
	if err != nil {
		return err
	}
	return fn(inst)
}

func (f *fakeLifecycle) RestartBefore(ctx context.Context, _ string, _ string, before func(context.Context) error) error {
	return before(ctx)
}

func writeMissionFile(t *testing.T, p, data string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
	require.NoError(t, os.WriteFile(p, []byte(data), 0o600))
}

type missionEnv struct {
	dir  string
	root string
	mp   string
	st   *store.Store
	box  *secrets.Box
	cfg  *config.Config
	svc  *settings.Service
	cs   *content.Service
	bk   *backup.Service
	life *fakeLifecycle
}

func setupMissionEnv(t *testing.T) *missionEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	box, err := secrets.NewBox(key)
	require.NoError(t, err)
	rcon, err := box.Encrypt("RconOriginal123")
	require.NoError(t, err)
	adm, err := box.Encrypt("adm")
	require.NoError(t, err)

	root := filepath.Join(dir, "instances", "i1")
	mp := filepath.Join(root, "server", "mpmissions")
	require.NoError(t, os.MkdirAll(mp, 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "configs"), 0o750))

	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "i1", Name: "DIE", RootPath: root,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus",
		PortSlot: 0, GamePort: 2302, QueryPort: 27016, RconPort: 2310,
		RconPasswordEnc: rcon, CpuCount: 4, LimitFps: 200, CreatedAt: 1, UpdatedAt: 1,
	}))
	require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
		InstanceID: "i1", Hostname: "DIE #1", AdminPasswordEnc: adm, MaxPlayers: 60,
	}))

	cfg := &config.Config{
		DataDir:           dir,
		DepotDir:          filepath.Join(dir, "depot"),
		ConfigHistoryMax:  100,
		ContentMaxFileMB:  10,
		ContentHistoryMax: 50,
	}
	life := &fakeLifecycle{st: st}
	svc := &settings.Service{Cfg: cfg, Store: st, Box: box, Sup: life}
	cs := &content.Service{Cfg: cfg, Store: st, Life: life}
	bk := &backup.Service{Cfg: cfg, Store: st, Lock: life}
	return &missionEnv{dir: dir, root: root, mp: mp, st: st, box: box, cfg: cfg, svc: svc, cs: cs, bk: bk, life: life}
}

func TestT51ListMissionsDiscoveryAndMetadata(t *testing.T) {
	e := setupMissionEnv(t)
	ctx := context.Background()

	// 1. Pasta completa (todas as 4 flags true)
	m1 := filepath.Join(e.mp, "ord.chernarusplus")
	writeMissionFile(t, filepath.Join(m1, "init.c"), "void main() {}")
	writeMissionFile(t, filepath.Join(m1, "cfgeconomycore.xml"), "<economycore/>")
	writeMissionFile(t, filepath.Join(m1, "db", "types.xml"), "<types><type name=\"AKM\"><nominal>5</nominal></type></types>")
	require.NoError(t, os.MkdirAll(filepath.Join(m1, "storage_1"), 0o750))

	// 2. Pasta parcial (apenas init.c e db/types.xml)
	m2 := filepath.Join(e.mp, "dayzOffline.enoch")
	writeMissionFile(t, filepath.Join(m2, "init.c"), "void main() {}")
	writeMissionFile(t, filepath.Join(m2, "db", "types.xml"), "<types/>")

	// 3. Pasta vazia (todas as 4 flags false)
	m3 := filepath.Join(e.mp, "empty.sakhal")
	require.NoError(t, os.MkdirAll(m3, 0o750))

	// 4. Arquivos soltos em mpmissions/ devem ser ignorados
	writeMissionFile(t, filepath.Join(e.mp, "README.txt"), "ignorar")
	writeMissionFile(t, filepath.Join(e.mp, "mission.pbo"), "pbo")

	// 5. Link externo (junction e/ou symlink apontando para fora de mpmissions/) deve ser ignorado
	outside := filepath.Join(e.dir, "outside_mission")
	writeMissionFile(t, filepath.Join(outside, "init.c"), "void main() {}")
	if err := depot.CreateJunction(filepath.Join(e.mp, "ext_junction.enoch"), outside); err != nil {
		t.Logf("CreateJunction indisponivel neste ambiente: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(e.mp, "ext_symlink.enoch")); err != nil {
		t.Logf("os.Symlink indisponivel neste ambiente: %v", err)
	}

	view, err := e.svc.ListMissions(ctx, "i1")
	require.NoError(t, err)
	assert.Equal(t, "ord.chernarusplus", view.Current)
	assert.False(t, view.HasContentDraft)
	require.Equal(t, []settings.MissionInfo{
		{Name: "dayzOffline.enoch", HasInit: true, HasEconomyCore: false, HasTypes: true, HasStorage: false},
		{Name: "empty.sakhal", HasInit: false, HasEconomyCore: false, HasTypes: false, HasStorage: false},
		{Name: "ord.chernarusplus", HasInit: true, HasEconomyCore: true, HasTypes: true, HasStorage: true},
	}, view.Missions)

	// Rascunho aberto em internal/content reflete em has_content_draft.
	_, err = e.cs.Save(ctx, "i1", "db/types.xml", []byte("<types><type name=\"M4A1\"><nominal>2</nominal></type></types>"), 0, "admin")
	require.NoError(t, err)
	view, err = e.svc.ListMissions(ctx, "i1")
	require.NoError(t, err)
	assert.True(t, view.HasContentDraft)

	_, err = e.cs.Discard(ctx, "i1")
	require.NoError(t, err)
	view, err = e.svc.ListMissions(ctx, "i1")
	require.NoError(t, err)
	assert.False(t, view.HasContentDraft)
}

func TestT51SetMissionRejectsPathTraversalAndExternalLinks(t *testing.T) {
	e := setupMissionEnv(t)
	ctx := context.Background()

	m1 := filepath.Join(e.mp, "ord.chernarusplus")
	require.NoError(t, os.MkdirAll(m1, 0o750))
	writeMissionFile(t, filepath.Join(e.mp, "solto.txt"), "arquivo")
	cfgPath := filepath.Join(e.root, "configs", "serverDZ.cfg")
	origCfg := "hostname = \"DIE #1\";\r\nclass Missions\r\n{\r\n\tclass DayZ\r\n\t{\r\n\t\ttemplate = \"ord.chernarusplus\";\r\n\t};\r\n};\r\n"
	writeMissionFile(t, cfgPath, origCfg)

	outside := filepath.Join(e.dir, "outside.enoch")
	writeMissionFile(t, filepath.Join(outside, "init.c"), "void main() {}")

	badNames := []string{
		"",
		"   ",
		".",
		"..",
		"../outra",
		`..\outra`,
		"a/b",
		`a\b`,
		outside,
		`C:\Windows\System32`,
		"/etc/passwd",
		"inexistente.enoch",
		"solto.txt",
		"bad\"quote.enoch",
		"bad\nline.enoch",
	}

	// Junction externa (NTFS)
	if err := depot.CreateJunction(filepath.Join(e.mp, "ext_junction.enoch"), outside); err == nil {
		badNames = append(badNames, "ext_junction.enoch")
	} else {
		t.Logf("CreateJunction indisponivel neste ambiente: %v", err)
	}
	// Symlink externo
	if err := os.Symlink(outside, filepath.Join(e.mp, "ext_symlink.enoch")); err == nil {
		badNames = append(badNames, "ext_symlink.enoch")
	} else {
		t.Logf("os.Symlink indisponivel neste ambiente: %v", err)
	}

	for _, bad := range badNames {
		_, err := e.svc.SetMission(ctx, "i1", bad, "admin")
		require.Error(t, err, "deveria rejeitar %q", bad)
		assert.Equal(t, cli.ExitUsage, cli.Code(err), "esperado ExitUsage (400) para %q: %v", bad, err)
	}

	inst, err := e.st.R.GetInstance(ctx, "i1")
	require.NoError(t, err)
	assert.Equal(t, "ord.chernarusplus", inst.MissionFolder)
	hist, err := e.svc.History(ctx, "i1")
	require.NoError(t, err)
	assert.Empty(t, hist)
	gotCfg, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, origCfg, string(gotCfg))
}

func TestT52GenericSetRejectsMissionParameters(t *testing.T) {
	e := setupMissionEnv(t)
	ctx := context.Background()

	cases := [][]string{
		{"mission_folder=dayzOffline.enoch"},
		{"max_players=40", "mission_folder=dayzOffline.enoch"},
		{"hostname=Outro", "mission=dayzOffline.enoch"},
		{"limit_fps=120", "mission_template=dayzOffline.enoch"},
		{"limit_fps=120", "template=dayzOffline.enoch"},
		{"limit_fps=120", "extra.template=dayzOffline.enoch"},
		{"limit_fps=120", "extra.mission_folder=dayzOffline.enoch"},
		{"limit_fps=120", "extra.Missions=dayzOffline.enoch"},
	}
	for _, assigns := range cases {
		_, err := e.svc.Set(ctx, "i1", assigns, "tentativa", "admin")
		require.Error(t, err, "assigns=%v", assigns)
		assert.Equal(t, cli.ExitUsage, cli.Code(err), "esperado ExitUsage (400) para %v", assigns)
		assert.ErrorIs(t, err, settings.ErrMissionExclusive, "erro tipado esperado para %v", assigns)
	}

	inst, err := e.st.R.GetInstance(ctx, "i1")
	require.NoError(t, err)
	assert.Equal(t, "ord.chernarusplus", inst.MissionFolder)
	assert.EqualValues(t, 200, inst.LimitFps)
	cfg, err := e.st.R.GetServerCfg(ctx, "i1")
	require.NoError(t, err)
	assert.EqualValues(t, 60, cfg.MaxPlayers)
	hist, err := e.svc.History(ctx, "i1")
	require.NoError(t, err)
	assert.Empty(t, hist)
}

func TestT52SetMissionBlockedByContentDraftAndApplyingBatch(t *testing.T) {
	e := setupMissionEnv(t)
	ctx := context.Background()

	writeMissionFile(t, filepath.Join(e.mp, "ord.chernarusplus", "db", "types.xml"), "<types/>")
	writeMissionFile(t, filepath.Join(e.mp, "dayzOffline.enoch", "db", "types.xml"), "<types/>")

	// 1. Rascunho com arquivo pendente bloqueia SetMission com ExitConflict (409).
	_, err := e.cs.Save(ctx, "i1", "db/types.xml", []byte("<types><type name=\"AKM\"/></types>"), 0, "admin")
	require.NoError(t, err)

	_, err = e.svc.SetMission(ctx, "i1", "dayzOffline.enoch", "admin")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))
	assert.Contains(t, strings.ToLower(err.Error()), "rascunho")

	// 2. Status pending_publish tambem bloqueia.
	require.NoError(t, e.st.W.SetDraftStatus(ctx, dbq.SetDraftStatusParams{Status: "pending_publish", UpdatedAt: 10, InstanceID: "i1"}))
	_, err = e.svc.SetMission(ctx, "i1", "dayzOffline.enoch", "admin")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))

	// 3. Descarta rascunho, mas ha um lote de publicacao em estado 'applying'.
	_, err = e.cs.Discard(ctx, "i1")
	require.NoError(t, err)
	require.NoError(t, e.st.W.InsertBatch(ctx, dbq.InsertBatchParams{
		BatchID: "01TESTBATCHAPPLYING0000001", InstanceID: "i1", Trigger: "manual", FileCount: 1, PublishedBy: "admin", CreatedAt: 10,
	}))
	_, err = e.svc.SetMission(ctx, "i1", "dayzOffline.enoch", "admin")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))

	// 4. Ao concluir o lote, SetMission passa normalmente.
	fin := int64(20)
	require.NoError(t, e.st.W.FinishBatch(ctx, dbq.FinishBatchParams{Status: "applied", FinishedAt: &fin, BatchID: "01TESTBATCHAPPLYING0000001"}))
	res, err := e.svc.SetMission(ctx, "i1", "dayzOffline.enoch", "admin")
	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.Equal(t, "dayzOffline.enoch", res.Mission)
}

func TestT52ConcurrentExclusivityAndRace(t *testing.T) {
	e := setupMissionEnv(t)
	ctx := context.Background()

	// Segunda instancia para comprovar que o lock e por instanceID.
	rcon2, err := e.box.Encrypt("RconOriginal456")
	require.NoError(t, err)
	adm2, err := e.box.Encrypt("adm2")
	require.NoError(t, err)
	root2 := filepath.Join(e.dir, "instances", "i2")
	require.NoError(t, os.MkdirAll(filepath.Join(root2, "server", "mpmissions", "ord.chernarusplus"), 0o750))
	require.NoError(t, e.st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "i2", Name: "DIE2", RootPath: root2,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus",
		PortSlot: 1, GamePort: 2402, QueryPort: 27026, RconPort: 2410,
		RconPasswordEnc: rcon2, CpuCount: 4, LimitFps: 200, CreatedAt: 1, UpdatedAt: 1,
	}))
	require.NoError(t, e.st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
		InstanceID: "i2", Hostname: "DIE #2", AdminPasswordEnc: adm2, MaxPlayers: 60,
	}))

	writeMissionFile(t, filepath.Join(e.mp, "ord.chernarusplus", "db", "types.xml"), "<types/>")
	writeMissionFile(t, filepath.Join(e.mp, "dayzOffline.enoch", "db", "types.xml"), "<types/>")

	// Parte 1: Barreira deterministica com SetMission segurando o lock exclusivo de i1.
	entered := make(chan struct{})
	release := make(chan struct{})
	e.svc.SetBeforeWriteHook(func(instanceID string) {
		if instanceID == "i1" {
			close(entered)
			<-release
		}
	})

	setMissionDone := make(chan error, 1)
	go func() {
		_, err := e.svc.SetMission(ctx, "i1", "dayzOffline.enoch", "admin")
		setMissionDone <- err
	}()
	<-entered

	// Todas as mutacoes concorrentes em i1 devem ser rejeitadas com 409 (ExitConflict).
	_, err = e.svc.SetMission(ctx, "i1", "ord.chernarusplus", "admin2")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err), "segunda SetMission simultanea")

	_, err = e.svc.Set(ctx, "i1", []string{"limit_fps=120"}, "concorrente", "admin2")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err), "settings.Set durante SetMission")

	_, err = e.cs.Save(ctx, "i1", "db/types.xml", []byte("<types><type name=\"X\"/></types>"), 0, "admin2")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err), "content.Save durante SetMission")

	_, err = e.cs.Publish(ctx, "i1", "admin2", false)
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err), "content.Publish durante SetMission")

	// Instancia i2 continua operando sem bloqueio.
	_, err = e.svc.Set(ctx, "i2", []string{"limit_fps=90"}, "outra instancia", "admin")
	require.NoError(t, err)

	close(release)
	require.NoError(t, <-setMissionDone)
	e.svc.SetBeforeWriteHook(nil)

	// Parte 2: Direcao inversa — content.Publish em curso bloqueia SetMission com 409 (ExitConflict).
	_, err = e.cs.Save(ctx, "i1", "db/types.xml", []byte("<types><type name=\"EnochGun\"><nominal>3</nominal><min>1</min><lifetime>3600</lifetime><restock>0</restock><quantmin>-1</quantmin><quantmax>-1</quantmax><cost>100</cost></type></types>"), 0, "admin")
	require.NoError(t, err)

	pubEntered := make(chan struct{})
	pubRelease := make(chan struct{})
	e.life.withStopped = func(ctx context.Context, id string, fn func(dbq.Instance) error) error {
		close(pubEntered)
		<-pubRelease
		inst, err := e.st.R.GetInstance(ctx, id)
		if err != nil {
			return err
		}
		return fn(inst)
	}
	pubDone := make(chan error, 1)
	go func() {
		_, err := e.cs.Publish(ctx, "i1", "admin", false)
		pubDone <- err
	}()
	<-pubEntered

	_, err = e.svc.SetMission(ctx, "i1", "ord.chernarusplus", "admin2")
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err), "SetMission durante content.Publish")

	close(pubRelease)
	require.NoError(t, <-pubDone)
	e.life.withStopped = nil

	// Parte 3: Estresse concorrente sob -race (SetMission + settings.Set + content.Save/Discard/Publish + ListMissions).
	var wg sync.WaitGroup
	wg.Add(5)
	go func() {
		defer wg.Done()
		missions := []string{"ord.chernarusplus", "dayzOffline.enoch"}
		for i := range 30 {
			_, err := e.svc.SetMission(ctx, "i1", missions[i%2], "race-mission")
			if err != nil {
				assert.Equal(t, cli.ExitConflict, cli.Code(err), "erro inesperado em SetMission: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 30 {
			fps := "100"
			if i%2 == 0 {
				fps = "150"
			}
			_, err := e.svc.Set(ctx, "i1", []string{"limit_fps=" + fps}, "race-set", "race-cfg")
			if err != nil {
				assert.Equal(t, cli.ExitConflict, cli.Code(err), "erro inesperado em Set: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 30 {
			st, err := e.cs.Status(ctx, "i1")
			if err != nil {
				continue
			}
			_, err = e.cs.Save(ctx, "i1", "db/types.xml", []byte("<types><type name=\"RaceItem\"/></types>"), st.DraftRev, "race-save")
			if err != nil {
				assert.Equal(t, cli.ExitConflict, cli.Code(err), "erro inesperado em Save: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 30 {
			_, err := e.cs.Discard(ctx, "i1")
			if err != nil {
				assert.Equal(t, cli.ExitConflict, cli.Code(err), "erro inesperado em Discard: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 30 {
			_, err := e.svc.ListMissions(ctx, "i1")
			assert.NoError(t, err)
		}
	}()
	wg.Wait()

	// Consistencia final: ord.db e configs/serverDZ.cfg apontam exatamente para a mesma missao.
	inst, err := e.st.R.GetInstance(ctx, "i1")
	require.NoError(t, err)
	cfgBytes, err := os.ReadFile(filepath.Join(e.root, "configs", "serverDZ.cfg"))
	require.NoError(t, err)
	assert.Contains(t, string(cfgBytes), `template = "`+inst.MissionFolder+`";`)
}

func TestSetMissionAtomicWriteIsolationAndIdempotency(t *testing.T) {
	e := setupMissionEnv(t)
	ctx := context.Background()

	// Prepara duas missoes com storage_1 e arquivos proprios.
	mOld := filepath.Join(e.mp, "ord.chernarusplus")
	mNew := filepath.Join(e.mp, "dayzOffline.enoch")
	writeMissionFile(t, filepath.Join(mOld, "init.c"), "// cherno init")
	writeMissionFile(t, filepath.Join(mOld, "storage_1", "players.db"), "OLD-STORAGE-DATA")
	writeMissionFile(t, filepath.Join(mNew, "init.c"), "// enoch init")
	writeMissionFile(t, filepath.Join(mNew, "storage_1", "players.db"), "NEW-STORAGE-DATA")

	cfgPath := filepath.Join(e.root, "configs", "serverDZ.cfg")
	initialCfg := strings.Join([]string{
		`// comentario inicial`,
		`hostname = "DIE #1";`,
		`password = "segredo";`,
		`passwordAdmin = "adm";`,
		`maxPlayers = 60;`,
		`motd = "template = nao mexer";`,
		`// template = "comentado.nao.mexer";`,
		``,
		`class Missions`,
		`{`,
		`	class DayZ`,
		`	{`,
		`		template = "ord.chernarusplus";`,
		`	};`,
		`};`,
		``,
	}, "\r\n")
	writeMissionFile(t, cfgPath, initialCfg)

	// 1) Instancia RODANDO (C4): grava apenas pending_mission_folder + config_pending_restart=1 no banco,
	// sem alterar mission_folder em uso nem tocar serverDZ.cfg (Editor, Validador e Backup continuam na missao ativa).
	_, err := e.st.Write.Exec(`UPDATE instances SET status='running' WHERE id='i1'`)
	require.NoError(t, err)

	// Grava revisao base antes da troca para testar o diff depois.
	_, err = e.svc.Record(ctx, "i1", "baseline", "admin")
	require.NoError(t, err)

	res, err := e.svc.SetMission(ctx, "i1", "dayzOffline.enoch", "owner")
	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.Equal(t, "ord.chernarusplus", res.PreviousMission)
	assert.Equal(t, "dayzOffline.enoch", res.Mission)
	assert.EqualValues(t, 2, res.Rev)
	assert.True(t, res.PendingRestart)

	inst, err := e.st.R.GetInstance(ctx, "i1")
	require.NoError(t, err)
	assert.Equal(t, "ord.chernarusplus", inst.MissionFolder, "C4: mission_folder em uso permanece intacta enquanto rodando")
	assert.Equal(t, "dayzOffline.enoch", inst.PendingMissionFolder, "C4: nova missao fica em pending_mission_folder")
	assert.Equal(t, "running", inst.Status, "SetMission nunca para nem reinicia DayZServer_x64.exe")
	assert.EqualValues(t, 1, inst.ConfigPendingRestart)

	// serverDZ.cfg NAO e tocado enquanto a instancia roda (C4).
	gotCfgRunning, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, initialCfg, string(gotCfgRunning), "C4: serverDZ.cfg nao deve ser alterado enquanto a instancia roda")

	mv, err := e.svc.ListMissions(ctx, "i1")
	require.NoError(t, err)
	assert.Equal(t, "ord.chernarusplus", mv.Current)
	assert.Equal(t, "dayzOffline.enoch", mv.PendingMission)

	hist, err := e.svc.History(ctx, "i1")
	require.NoError(t, err)
	require.Len(t, hist, 2)
	require.NotNil(t, hist[0].Reason)
	assert.Contains(t, *hist[0].Reason, "ord.chernarusplus -> dayzOffline.enoch")
	var snap settings.Snapshot
	require.NoError(t, json.Unmarshal([]byte(hist[0].SnapshotJson), &snap))
	assert.Equal(t, "ord.chernarusplus", snap.Instance.MissionFolder)
	assert.Equal(t, "dayzOffline.enoch", snap.Instance.PendingMissionFolder)

	// Diff entre rev 1 e rev 2 mostra exatamente a troca de template pendente.
	diff, err := e.svc.Diff(ctx, "i1", 1, 2)
	require.NoError(t, err)
	assert.Contains(t, diff, `- 		template = "ord.chernarusplus";`)
	assert.Contains(t, diff, `+ 		template = "dayzOffline.enoch";`)

	// Chamar SetMission novamente com a mesma missao pendente e no-op explicito sem nova revisao.
	sameRes, err := e.svc.SetMission(ctx, "i1", "dayzOffline.enoch", "owner")
	require.NoError(t, err)
	assert.False(t, sameRes.Changed)
	assert.Equal(t, "dayzOffline.enoch", sameRes.Mission)
	assert.EqualValues(t, 2, sameRes.Rev)
	histAfter, err := e.svc.History(ctx, "i1")
	require.NoError(t, err)
	assert.Len(t, histAfter, 2, "no-op nao gera revisao duplicada")

	// 2) Instancia PARADA (C4): envolve em Sup.WithStopped e grava serverDZ.cfg atomicamente fora do InTx.
	_, err = e.st.Write.Exec(`UPDATE instances SET status='stopped', pending_mission_folder='' WHERE id='i1'`)
	require.NoError(t, err)
	withStoppedCalled := 0
	e.life.withStopped = func(ctx context.Context, id string, fn func(dbq.Instance) error) error {
		withStoppedCalled++
		i, gerr := e.st.R.GetInstance(ctx, id)
		if gerr != nil {
			return gerr
		}
		return fn(i)
	}
	defer func() { e.life.withStopped = nil }()

	resStopped, err := e.svc.SetMission(ctx, "i1", "dayzOffline.enoch", "owner")
	require.NoError(t, err)
	assert.True(t, resStopped.Changed)
	assert.False(t, resStopped.PendingRestart)
	assert.Equal(t, 1, withStoppedCalled, "C4: troca com instancia parada deve passar por Sup.WithStopped")

	inst, err = e.st.R.GetInstance(ctx, "i1")
	require.NoError(t, err)
	assert.Equal(t, "dayzOffline.enoch", inst.MissionFolder)
	assert.Empty(t, inst.PendingMissionFolder)

	// serverDZ.cfg preservou todos os demais parametros e comentarios byte a byte; nenhum .tmp sobrou.
	gotCfg, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	expectedCfg := strings.Replace(initialCfg, `template = "ord.chernarusplus";`, `template = "dayzOffline.enoch";`, 1)
	assert.Equal(t, expectedCfg, string(gotCfg))
	cfgEntries, err := os.ReadDir(filepath.Dir(cfgPath))
	require.NoError(t, err)
	require.Len(t, cfgEntries, 1, "nenhum arquivo temporario pode sobrar em configs/")
	assert.Equal(t, "serverDZ.cfg", cfgEntries[0].Name())

	// Nenhum arquivo em mpmissions/ (incluindo storage_1) foi alterado, movido ou removido.
	oldStorage, err := os.ReadFile(filepath.Join(mOld, "storage_1", "players.db"))
	require.NoError(t, err)
	assert.Equal(t, "OLD-STORAGE-DATA", string(oldStorage))
	newStorage, err := os.ReadFile(filepath.Join(mNew, "storage_1", "players.db"))
	require.NoError(t, err)
	assert.Equal(t, "NEW-STORAGE-DATA", string(newStorage))

	// Quando serverDZ.cfg ainda nao existe no disco (instancia parada), SetMission cria atomicamente a partir do banco.
	require.NoError(t, os.Remove(cfgPath))
	res3, err := e.svc.SetMission(ctx, "i1", "ord.chernarusplus", "owner")
	require.NoError(t, err)
	assert.True(t, res3.Changed)
	assert.Equal(t, 2, withStoppedCalled)
	createdCfg, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(createdCfg), `hostname = "DIE #1";`)
	assert.Contains(t, string(createdCfg), `template = "ord.chernarusplus";`)
}

func TestDynamicMissionResolutionAcrossContentDoctorAndBackup(t *testing.T) {
	e := setupMissionEnv(t)
	ctx := context.Background()

	mOld := filepath.Join(e.mp, "ord.chernarusplus")
	mNew := filepath.Join(e.mp, "dayzOffline.enoch")

	// Missao antiga (Chernarus): item ChernoOnly e messages.xml com <shutdown>1</shutdown>.
	writeMissionFile(t, filepath.Join(mOld, "db", "types.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<types>
    <type name="ChernoOnly"><nominal>5</nominal><min>1</min><lifetime>3600</lifetime><restock>0</restock><quantmin>-1</quantmin><quantmax>-1</quantmax><cost>100</cost></type>
</types>`)
	writeMissionFile(t, filepath.Join(mOld, "db", "messages.xml"), `<messages><message><shutdown>1</shutdown></message></messages>`)
	writeMissionFile(t, filepath.Join(mOld, "storage_1", "players.db"), "cherno-db")

	// Missao nova (Enoch): item EnochOnly e messages.xml SEM shutdown inicialmente.
	writeMissionFile(t, filepath.Join(mNew, "db", "types.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<types>
    <type name="EnochOnly"><nominal>7</nominal><min>2</min><lifetime>3600</lifetime><restock>0</restock><quantmin>-1</quantmin><quantmax>-1</quantmax><cost>100</cost></type>
</types>`)
	writeMissionFile(t, filepath.Join(mNew, "db", "messages.xml"), `<messages><message><shutdown>0</shutdown></message></messages>`)
	writeMissionFile(t, filepath.Join(mNew, "storage_1", "players.db"), "enoch-db")

	// Antes da troca, doctor acusa messages_xml na missao antiga.
	docOpt := doctor.Options{ListRules: func(context.Context) ([]firewall.AppRule, error) { return nil, nil }}
	hasMsgWarn := func(fs []doctor.Finding) (bool, string) {
		for _, f := range fs {
			if f.Check == "messages_xml" && f.Instance == "i1" {
				return true, f.Message
			}
		}
		return false, ""
	}
	found, msg := hasMsgWarn(doctor.Run(ctx, e.cfg, e.st, docOpt))
	assert.True(t, found)
	assert.Contains(t, msg, "ord.chernarusplus")

	// Troca a missao para dayzOffline.enoch.
	_, err := e.svc.SetMission(ctx, "i1", "dayzOffline.enoch", "owner")
	require.NoError(t, err)

	// 1. internal/content: ResolveCE, MapOf, Map, LookupWorldSize, rascunho e publicacao usam a nova pasta.
	chain, err := e.cs.ResolveCE(ctx, "i1")
	require.NoError(t, err)
	_, okEnoch := chain.LookupType("EnochOnly")
	_, okCherno := chain.LookupType("ChernoOnly")
	assert.True(t, okEnoch, "ResolveCE deve ler db/types.xml da nova missao")
	assert.False(t, okCherno, "ResolveCE nao deve ler a missao antiga")

	world, err := e.cs.MapOf(ctx, "i1")
	require.NoError(t, err)
	assert.Equal(t, "enoch", world, "MapOf deve priorizar MissionFolder ativo sobre MissionTemplate")
	mapInfo, err := e.cs.Map(ctx, world)
	require.NoError(t, err)
	assert.Equal(t, float64(12800), mapInfo.WorldSize)
	sz, ok := content.LookupWorldSize("dayzOffline.enoch")
	assert.True(t, ok)
	assert.Equal(t, float64(12800), sz)

	updatedTypes := `<?xml version="1.0" encoding="UTF-8"?>
<types>
    <type name="EnochPublished"><nominal>10</nominal><min>3</min><lifetime>3600</lifetime><restock>0</restock><quantmin>-1</quantmin><quantmax>-1</quantmax><cost>100</cost></type>
</types>`
	_, err = e.cs.Save(ctx, "i1", "db/types.xml", []byte(updatedTypes), 0, "owner")
	require.NoError(t, err)
	pubRes, err := e.cs.Publish(ctx, "i1", "owner", false)
	require.NoError(t, err)
	assert.NotEmpty(t, pubRes.BatchID)

	newTypesDisk, err := os.ReadFile(filepath.Join(mNew, "db", "types.xml"))
	require.NoError(t, err)
	assert.Contains(t, string(newTypesDisk), "EnochPublished")
	oldTypesDisk, err := os.ReadFile(filepath.Join(mOld, "db", "types.xml"))
	require.NoError(t, err)
	assert.Contains(t, string(oldTypesDisk), "ChernoOnly", "missao antiga nao pode ser tocada na publicacao")

	// 2. internal/doctor: resolve messages.xml dinamicamente da nova pasta.
	found, _ = hasMsgWarn(doctor.Run(ctx, e.cfg, e.st, docOpt))
	assert.False(t, found, "nova missao nao tem shutdown=1")
	writeMissionFile(t, filepath.Join(mNew, "db", "messages.xml"), `<messages><message><shutdown>1</shutdown></message></messages>`)
	found, msg = hasMsgWarn(doctor.Run(ctx, e.cfg, e.st, docOpt))
	assert.True(t, found)
	assert.Contains(t, msg, "dayzOffline.enoch")

	// 3. internal/backup: empacota e restaura mission/ sempre da nova pasta configurada em ord.db.
	bkInfo, err := e.bk.Create(ctx, "i1", backup.KindManual, "pos-troca", false, "owner")
	require.NoError(t, err)
	zr, err := zip.OpenReader(bkInfo.Path)
	require.NoError(t, err)
	var manifest backup.Manifest
	var zipFiles []string
	for _, zf := range zr.File {
		zipFiles = append(zipFiles, zf.Name)
		if zf.Name == "manifest.json" {
			rc, err := zf.Open()
			require.NoError(t, err)
			require.NoError(t, json.NewDecoder(rc).Decode(&manifest))
			_ = rc.Close()
		}
	}
	_ = zr.Close()
	assert.Equal(t, "dayzOffline.enoch", manifest.MissionFolder)
	assert.Contains(t, zipFiles, "mission/db/types.xml")
	assert.Contains(t, zipFiles, "mission/storage_1/players.db")

	// Altera arquivo na nova missao e restaura: deve restaurar dayzOffline.enoch e preservar ord.chernarusplus.
	writeMissionFile(t, filepath.Join(mNew, "storage_1", "players.db"), "enoch-corrompido")
	_, err = e.bk.Restore(ctx, "i1", bkInfo.ID, "owner")
	require.NoError(t, err)

	restoredNew, err := os.ReadFile(filepath.Join(mNew, "storage_1", "players.db"))
	require.NoError(t, err)
	assert.Equal(t, "enoch-db", string(restoredNew))
	untouchedOld, err := os.ReadFile(filepath.Join(mOld, "storage_1", "players.db"))
	require.NoError(t, err)
	assert.Equal(t, "cherno-db", string(untouchedOld))
}

func TestRestorePreservesActiveMissionFolder(t *testing.T) {
	e := setupMissionEnv(t)
	ctx := context.Background()

	writeMissionFile(t, filepath.Join(e.mp, "ord.chernarusplus", "init.c"), "void main() {}")
	writeMissionFile(t, filepath.Join(e.mp, "dayzOffline.enoch", "init.c"), "void main() {}")

	// Rev 1 na missao antiga
	_, err := e.svc.Set(ctx, "i1", []string{"max_players=40"}, "base", "admin")
	require.NoError(t, err)

	// Rev 2 troca missao para enoch
	_, err = e.svc.SetMission(ctx, "i1", "dayzOffline.enoch", "admin")
	require.NoError(t, err)

	// Restore da rev 1 restaura max_players=40 mas mantem a missao exclusiva atual (enoch)
	res, err := e.svc.Restore(ctx, "i1", 1, "admin")
	require.NoError(t, err)
	inst, err := e.st.R.GetInstance(ctx, "i1")
	require.NoError(t, err)
	assert.Equal(t, "dayzOffline.enoch", inst.MissionFolder)
	assert.NotEmpty(t, res.Warnings)
	assert.True(t, errors.Is(cli.WithCode(cli.ExitUsage, settings.ErrMissionExclusive), settings.ErrMissionExclusive))
}
