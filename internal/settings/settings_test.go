package settings_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/settings"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

type fakeDL struct{ ids []string }

func (f *fakeDL) EnqueueDownload(_ context.Context, id, _ string) (string, error) {
	f.ids = append(f.ids, id)
	return "job", nil
}

type env struct {
	st  *store.Store
	box *secrets.Box
	svc *settings.Service
	dl  *fakeDL
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	rcon, _ := box.Encrypt("RconOriginal123")
	adm, _ := box.Encrypt("adm")
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{ID: "i1", Name: "DIE", RootPath: filepath.Join(dir, "i1"),
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus", PortSlot: 0, GamePort: 2302,
		QueryPort: 27016, RconPort: 2310, RconPasswordEnc: rcon, CpuCount: 4, LimitFps: 200, CreatedAt: 1, UpdatedAt: 1}))
	require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{InstanceID: "i1", Hostname: "DIE #1", AdminPasswordEnc: adm, MaxPlayers: 60}))
	dl := &fakeDL{}
	return &env{st: st, box: box, dl: dl, svc: &settings.Service{Cfg: &config.Config{ConfigHistoryMax: 100}, Store: st, Box: box, Mods: dl}}
}

func TestSetValidatesAndRecords(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	res, err := e.svc.Set(ctx, "i1", []string{"max_players=10", "restart_cron=0 */4 * * *", "shutdown_warn_mins=15,5,1",
		"extra.disableVoN=true", "extra.motd=Bem-vindo", "update_mode=immediate"}, "ajuste", "admin")
	require.NoError(t, err)
	assert.EqualValues(t, 1, res.Rev)
	assert.False(t, res.PendingRestart, "instancia parada")
	cfg, _ := e.st.R.GetServerCfg(ctx, "i1")
	assert.EqualValues(t, 10, cfg.MaxPlayers)
	assert.JSONEq(t, `{"disableVoN":true,"motd":"Bem-vindo"}`, cfg.ExtraJson)
	inst, _ := e.st.R.GetInstance(ctx, "i1")
	assert.Equal(t, "0 */4 * * *", *inst.RestartCron)
	assert.Equal(t, "[15,5,1]", inst.ShutdownWarnMinsJson)

	for _, bad := range [][]string{
		{"nao_existe=1"}, {"max_players=500"}, {"restart_cron=todo dia"}, {"extra_flags=-config=x.cfg"},
		{"extra.steamQueryPort=1"}, {"update_mode=sempre"}, {"admin_password="}, {"rcon_password=curta"}, {"semigual"},
	} {
		_, err := e.svc.Set(ctx, "i1", bad, "", "admin")
		assert.Equal(t, cli.ExitUsage, cli.Code(err), "%v", bad)
	}
	hist, _ := e.svc.History(ctx, "i1")
	assert.Len(t, hist, 1, "mudancas recusadas nao geram revisao")

	_, _ = e.st.Write.Exec("UPDATE instances SET status='running' WHERE id='i1'")
	res, err = e.svc.Set(ctx, "i1", []string{"limit_fps=60"}, "", "admin")
	require.NoError(t, err)
	assert.True(t, res.PendingRestart)
	inst, _ = e.st.R.GetInstance(ctx, "i1")
	assert.EqualValues(t, 1, inst.ConfigPendingRestart)
}

func TestPasswordsNeverInHistory(t *testing.T) { // T-33
	e := setup(t)
	ctx := context.Background()
	for _, pw := range []string{"Senha1", "Senha2"} {
		_, err := e.svc.Set(ctx, "i1", []string{"password=" + pw}, "", "admin")
		require.NoError(t, err)
	}
	_, err := e.svc.Set(ctx, "i1", []string{"admin_password=NovaAdm", "rcon_password=random"}, "", "admin")
	require.NoError(t, err)

	hist, _ := e.svc.History(ctx, "i1")
	require.Len(t, hist, 3)
	var vers []int64
	for i := len(hist) - 1; i >= 0; i-- {
		h := hist[i]
		for _, secret := range []string{"Senha1", "Senha2", "NovaAdm", "RconOriginal", "_enc"} {
			assert.NotContains(t, h.SnapshotJson, secret)
		}
		var s settings.Snapshot
		require.NoError(t, json.Unmarshal([]byte(h.SnapshotJson), &s))
		assert.True(t, s.Secrets.HasPassword)
		vers = append(vers, s.Secrets.PasswordVer)
	}
	assert.Equal(t, []int64{1, 2, 2}, vers, "contador de versao em vez de qualquer derivado da senha")

	cfg, _ := e.st.R.GetServerCfg(ctx, "i1")
	pw, _ := e.box.Decrypt(*cfg.PasswordEnc)
	assert.Equal(t, "Senha2", pw)
	inst, _ := e.st.R.GetInstance(ctx, "i1")
	rc, _ := e.box.Decrypt(inst.RconPasswordEnc)
	assert.Len(t, rc, 24, "rcon_password=random gera 24 caracteres")
	assert.EqualValues(t, 2, inst.RconPasswordVer)

	diff, err := e.svc.Diff(ctx, "i1", 1, 3)
	require.NoError(t, err)
	assert.Contains(t, diff, "senha de admin alterada")
	assert.Contains(t, diff, "senha RCon alterada")
	assert.NotContains(t, diff, "NovaAdm")
}

func TestDiffAndRestore(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	_, err := e.svc.Set(ctx, "i1", []string{"hostname=DIE Original"}, "base", "admin") // rev 1
	require.NoError(t, err)
	_, err = e.svc.Set(ctx, "i1", []string{"max_players=10", "cpu_count=2", "password=Entrar"}, "evento", "admin") // rev 2
	require.NoError(t, err)

	diff, err := e.svc.Diff(ctx, "i1", 1, 2)
	require.NoError(t, err)
	assert.Contains(t, diff, "- maxPlayers = 60;")
	assert.Contains(t, diff, "+ maxPlayers = 10;")
	assert.Contains(t, diff, "+ -cpuCount=2")
	assert.Contains(t, diff, `+ password = "<senha>";`, "senha mascarada")
	assert.Contains(t, diff, "senha de entrada alterada")

	same, err := e.svc.Diff(ctx, "i1", 2, 0)
	require.NoError(t, err)
	assert.Contains(t, same, "(sem diferencas)")

	res, err := e.svc.Restore(ctx, "i1", 1, "admin")
	require.NoError(t, err)
	assert.EqualValues(t, 3, res.Rev)
	require.Len(t, res.Warnings, 1, "a revisao nao tinha senha, a atual tem")
	cfg, _ := e.st.R.GetServerCfg(ctx, "i1")
	assert.EqualValues(t, 60, cfg.MaxPlayers)
	require.NotNil(t, cfg.PasswordEnc, "restore preserva a senha atual")
	hist, _ := e.svc.History(ctx, "i1")
	require.NotNil(t, hist[0].RestoredFromRev)
	assert.EqualValues(t, 1, *hist[0].RestoredFromRev)
	assert.Len(t, hist, 3, "o historico nunca e reescrito")
}

func TestRestoreWithCollectedVersions(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	_, _ = e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('111','CF','steam')`)
	_, _ = e.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source, local_source_path) VALUES ('local_tw','TW','local','C:\x')`)
	_, _ = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('111','1','p1',1,'h',1)`)
	_, _ = e.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('local_tw','sha256-a','p2',1,'h',1)`)
	_, _ = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('i1','111','mod',1,1,'1')`)
	_, err := e.svc.Record(ctx, "i1", "com CF v1", "admin")
	require.NoError(t, err)

	// a versao 1 do CF foi coletada pelo GC
	_, _ = e.st.Write.Exec(`UPDATE instance_mods SET active_version=NULL`)
	_, _ = e.st.Write.Exec(`DELETE FROM mod_versions WHERE workshop_id='111'`)
	res, err := e.svc.Restore(ctx, "i1", 1, "admin")
	require.NoError(t, err)
	assert.Equal(t, []string{"111"}, e.dl.ids, "versao coletada e baixada de novo")
	require.Len(t, res.Snapshot.Mods, 1)
	assert.Nil(t, res.Snapshot.Mods[0].ActiveVersion)

	// revisao com mod local cuja versao sumiu: exit 9
	_, _ = e.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('i1','local_tw','servermod',1,0,'sha256-a')`)
	rev, _ := e.svc.Record(ctx, "i1", "com local", "admin")
	_, _ = e.st.Write.Exec(`DELETE FROM instance_mods WHERE workshop_id='local_tw'`)
	_, _ = e.st.Write.Exec(`DELETE FROM mod_versions WHERE workshop_id='local_tw'`)
	_, err = e.svc.Restore(ctx, "i1", rev, "admin")
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	assert.Contains(t, err.Error(), "local_tw")
}

func TestHistoryRetention(t *testing.T) {
	e := setup(t)
	e.svc.Cfg.ConfigHistoryMax = 3
	ctx := context.Background()
	for i := range 5 {
		_, err := e.svc.Set(ctx, "i1", []string{"limit_fps=" + strconv.Itoa(60+i)}, "", "admin")
		require.NoError(t, err)
	}
	hist, _ := e.svc.History(ctx, "i1")
	require.Len(t, hist, 3)
	assert.EqualValues(t, 5, hist[0].Rev)
	assert.EqualValues(t, 3, hist[2].Rev)
}

func TestAutoRestartAndJoinPasswordValidation(t *testing.T) {
	e := setup(t)
	ctx := context.Background()

	// Padrao de auto_restart e desligado (false).
	snap, _, err := e.svc.Current(ctx, "i1")
	require.NoError(t, err)
	assert.False(t, snap.Instance.AutoRestart)

	// Instancia rodando: alterar apenas auto_restart NAO marca config_pending_restart.
	_, err = e.st.Write.Exec(`UPDATE instances SET status='running', config_pending_restart=0 WHERE id='i1'`)
	require.NoError(t, err)
	res, err := e.svc.Set(ctx, "i1", []string{"auto_restart=true"}, "ligar no boot", "admin")
	require.NoError(t, err)
	assert.True(t, res.Snapshot.Instance.AutoRestart)
	assert.False(t, res.PendingRestart, "auto_restart nao exige restart do DayZServer")
	inst, err := e.st.R.GetInstance(ctx, "i1")
	require.NoError(t, err)
	assert.EqualValues(t, 1, inst.AutoRestart)
	assert.EqualValues(t, 0, inst.ConfigPendingRestart)

	// Alterar password em instancia rodando marca config_pending_restart e nunca vaza valor.
	res, err = e.svc.Set(ctx, "i1", []string{"password=EntradaSecreta!"}, "senha de entrada", "admin")
	require.NoError(t, err)
	assert.True(t, res.PendingRestart)
	assert.True(t, res.Snapshot.Secrets.HasPassword)
	assert.EqualValues(t, 1, res.Snapshot.Secrets.PasswordVer)

	// Se ja existe pendencia, alternar auto_restart preserva config_pending_restart=1.
	res, err = e.svc.Set(ctx, "i1", []string{"auto_restart=false"}, "desligar no boot", "admin")
	require.NoError(t, err)
	assert.False(t, res.Snapshot.Instance.AutoRestart)
	assert.True(t, res.PendingRestart)
	diff, err := e.svc.Diff(ctx, "i1", 1, 3)
	require.NoError(t, err)
	assert.Contains(t, diff, "auto_restart=true")
	assert.Contains(t, diff, "auto_restart=false")
	assert.NotContains(t, diff, "EntradaSecreta!")

	// Caracteres de controle (ex.: tab) sao rejeitados sem ecoar o segredo no erro.
	_, err = e.svc.Set(ctx, "i1", []string{"password=segredo\tproibido"}, "", "admin")
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))
	assert.NotContains(t, err.Error(), "segredo")
	assert.NotContains(t, err.Error(), "proibido")

	// Remover senha de entrada com valor vazio limpa password_enc.
	res, err = e.svc.Set(ctx, "i1", []string{"password="}, "abrir servidor", "admin")
	require.NoError(t, err)
	assert.False(t, res.Snapshot.Secrets.HasPassword)
	assert.EqualValues(t, 2, res.Snapshot.Secrets.PasswordVer)
	scfg, err := e.st.R.GetServerCfg(ctx, "i1")
	require.NoError(t, err)
	assert.Nil(t, scfg.PasswordEnc)

	// Restore de revisao legada sem o campo auto_restart preserva o valor atual.
	_, err = e.svc.Set(ctx, "i1", []string{"auto_restart=true"}, "religar", "admin")
	require.NoError(t, err)
	legacySnap, _, err := e.svc.Current(ctx, "i1")
	require.NoError(t, err)
	var doc map[string]any
	raw, err := json.Marshal(legacySnap)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &doc))
	delete(doc["instance"].(map[string]any), "auto_restart")
	legacyJSON, err := json.Marshal(doc)
	require.NoError(t, err)
	_, err = e.st.Write.Exec(`INSERT INTO config_revisions (instance_id, rev, snapshot_json, reason, created_by, created_at) VALUES ('i1', 99, ?, 'legado', 'admin', 1)`, string(legacyJSON))
	require.NoError(t, err)
	restored, err := e.svc.Restore(ctx, "i1", 99, "admin")
	require.NoError(t, err)
	assert.True(t, restored.Snapshot.Instance.AutoRestart, "revisao legada sem auto_restart preserva configuracao atual")
}
