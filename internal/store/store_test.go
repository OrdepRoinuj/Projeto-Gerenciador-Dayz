package store_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

func TestMain(m *testing.M) {
	// O driver mantem goroutines internas por conexao aberta; os testes fecham os pools.
	goleak.VerifyTestMain(m)
}

func openMigrated(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "data", "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	_, err = s.Migrate(ctx)
	require.NoError(t, err)
	return s
}

func TestDSNCarriesPragmas(t *testing.T) {
	path, prefix := `C:\ToxicLoopZ\data\ord.db`, "file:C:/ToxicLoopZ/data/ord.db?"
	if runtime.GOOS != "windows" {
		path, prefix = "/var/lib/toxicloopz/ord.db", "file:/var/lib/toxicloopz/ord.db?"
	}
	w := store.DSN(path, true)
	assert.True(t, strings.HasPrefix(w, prefix), w)
	for _, p := range []string{"foreign_keys%281%29", "busy_timeout%285000%29", "journal_mode%28WAL%29", "synchronous%28FULL%29", "journal_size_limit%2867108864%29", "_txlock=immediate"} {
		assert.Contains(t, w, p)
	}
	r := store.DSN(path, false)
	for _, p := range []string{"foreign_keys%281%29", "busy_timeout%285000%29", "journal_mode%28WAL%29", "synchronous%28NORMAL%29", "query_only%281%29", "cache_size%28-1024%29"} {
		assert.Contains(t, r, p)
	}
	assert.NotContains(t, r, "_txlock")
}

func TestMigrateIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t)

	again, err := s.Migrate(ctx)
	require.NoError(t, err)
	assert.Empty(t, again, "segunda execucao nao deve aplicar nada")

	st, err := s.Status(ctx)
	require.NoError(t, err)
	require.Len(t, st, 10)
	for _, m := range st {
		assert.True(t, m.Applied, m.Source)
	}
	assert.Equal(t, "00001_init.sql", st[0].Source)
	assert.Equal(t, "00002_auth.sql", st[1].Source)
	assert.Equal(t, "00003_content_base.sql", st[2].Source)
	assert.Equal(t, "00004_map_settings.sql", st[3].Source)
	assert.Equal(t, "00005_instance_auto_restart.sql", st[4].Source)
	assert.Equal(t, "00006_daemon_settings.sql", st[5].Source)
	assert.Equal(t, "00007_validator_pending_rules.sql", st[6].Source)
	assert.Equal(t, "00008_wipes_status.sql", st[7].Source)
	assert.Equal(t, "00009_pending_mission_folder.sql", st[8].Source)
	assert.Equal(t, "00010_stop_reason.sql", st[9].Source)

	insertInstance(t, s, "default_off", 9)
	inst, err := s.R.GetInstance(ctx, "default_off")
	require.NoError(t, err)
	assert.EqualValues(t, 0, inst.AutoRestart, "auto_restart padrao e off (0)")
	assert.Equal(t, "", inst.StopReason, "stop_reason padrao e vazio")
	_, err = s.Write.ExecContext(ctx, `UPDATE instances SET auto_restart = 2 WHERE id = 'default_off'`)
	require.Error(t, err, "CHECK restringe auto_restart a 0 ou 1")
}

func TestPragmasApplyToEveryConnection(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t)

	for name, db := range map[string]*sql.DB{"escrita": s.Write, "leitura": s.Read} {
		var fk int
		var mode string
		var busy int
		var syncMode int
		var queryOnly int
		require.NoError(t, db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk), name)
		require.NoError(t, db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode), name)
		require.NoError(t, db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busy), name)
		require.NoError(t, db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&syncMode), name)
		require.NoError(t, db.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly), name)
		assert.Equal(t, 1, fk, name)
		assert.Equal(t, "wal", mode, name)
		assert.Equal(t, 5000, busy, name)
		if name == "escrita" {
			var journalLimit int64
			require.NoError(t, db.QueryRowContext(ctx, "PRAGMA journal_size_limit").Scan(&journalLimit), name)
			assert.Equal(t, 2, syncMode, "C6: pool de escrita deve operar com PRAGMA synchronous = 2 (FULL)")
			assert.Equal(t, 0, queryOnly, "pool de escrita permite mutacoes")
			assert.EqualValues(t, 67108864, journalLimit, "pool de escrita limita o WAL em 64 MiB")
		} else {
			var cacheSize int
			require.NoError(t, db.QueryRowContext(ctx, "PRAGMA cache_size").Scan(&cacheSize), name)
			assert.Equal(t, 1, syncMode, "pool de leitura mantem synchronous = 1 (NORMAL)")
			assert.Equal(t, 1, queryOnly, "pool de leitura opera em modo somente leitura")
			assert.Equal(t, -1024, cacheSize, "pool de leitura usa cache_size = -1024 (~1 MiB por conexao)")
		}
	}
	assert.Equal(t, 4, s.Read.Stats().MaxOpenConnections, "pool de leitura fixo em 4 conexoes")
	_, err := s.Read.ExecContext(ctx, "DELETE FROM instances")
	require.Error(t, err, "pool de leitura deve recusar escritas")
}

func TestCheckpointTruncateAndCloseOptimize(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "data", "ord.db")
	s, err := store.Open(ctx, dbPath)
	require.NoError(t, err)
	_, err = s.Migrate(ctx)
	require.NoError(t, err)

	// Gera paginas no WAL via escritas e confere que CheckpointTruncate executa sem erro.
	for i := range 20 {
		insertInstance(t, s, strings.Repeat("i", 1)+string(rune('a'+i)), int64(i))
	}
	require.NoError(t, s.CheckpointTruncate(ctx))

	// Apos truncate sem leitores pendentes, o arquivo -wal (se existir) fica truncado em 0 bytes.
	if st, statErr := os.Stat(dbPath + "-wal"); statErr == nil {
		assert.Zero(t, st.Size(), "CheckpointTruncate deve truncar o arquivo -wal")
	}

	// Close roda PRAGMA optimize (best-effort) e fecha ambos os pools sem erro.
	require.NoError(t, s.Close())
	// Reabrir o banco confirma integridade e que os dados sobreviveram ao checkpoint + optimize.
	s2, err := store.Open(ctx, dbPath)
	require.NoError(t, err)
	defer func() { require.NoError(t, s2.Close()) }()
	insts, err := s2.R.ListInstances(ctx)
	require.NoError(t, err)
	assert.Len(t, insts, 20)
}

func TestAuditLogIsAppendOnly(t *testing.T) { // T-10
	ctx := context.Background()
	s := openMigrated(t)

	_, err := s.W.InsertAudit(ctx, dbq.InsertAuditParams{
		CreatedAt: 1, ActorType: "system", ActorID: "system", ActorIp: "local",
		Action: "test.insert", Result: "success", MetadataJson: "{}",
		PrevHash: strings.Repeat("0", 64), Hash: strings.Repeat("a", 64),
	})
	require.NoError(t, err)

	_, err = s.Write.ExecContext(ctx, "UPDATE audit_logs SET action = 'x'")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "append-only")

	_, err = s.Write.ExecContext(ctx, "DELETE FROM audit_logs")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "append-only")
}

func insertInstance(t *testing.T, s *store.Store, id string, slot int64) {
	t.Helper()
	_, err := s.Write.ExecContext(context.Background(), `
		INSERT INTO instances (id, name, root_path, mission_folder, port_slot, game_port, query_port, rcon_port,
		                       rcon_password_enc, created_at, updated_at)
		VALUES (?, ?, ?, 'ord.chernarusplus', ?, ?, ?, ?, 'enc', 1, 1)`,
		id, id, `C:\ToxicLoopZ\instances\`+id, slot, 2302+slot*100, 27016+slot*10, 2310+slot*100)
	require.NoError(t, err)
}

func TestJobQueueOrderAndConstraints(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t)
	insertInstance(t, s, "chernarus_1", 0)

	inst := "chernarus_1"
	add := func(id, typ string, prio int64) {
		_, err := s.W.InsertJob(ctx, dbq.InsertJobParams{
			ID: id, Queue: "steamcmd", JobType: typ, Priority: prio,
			PayloadJson: "{}", RequestedBy: "system", CreatedAt: 1, InstanceID: &inst,
		})
		require.NoError(t, err)
	}
	add("a", "download_mod", 0)
	add("b", "download_mod", 0)
	add("c", "update_server", 1) // urgente (§3.3) passa na frente

	next, err := s.R.NextQueuedJob(ctx, "steamcmd")
	require.NoError(t, err)
	assert.Equal(t, "c", next.ID)

	n, err := s.W.StartJob(ctx, dbq.StartJobParams{StartedAt: ptr(int64(2)), ID: "c"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = s.W.StartJob(ctx, dbq.StartJobParams{StartedAt: ptr(int64(2)), ID: "c"})
	require.NoError(t, err)
	assert.EqualValues(t, 0, n, "job ja iniciado nao pode ser iniciado de novo")

	next, err = s.R.NextQueuedJob(ctx, "steamcmd")
	require.NoError(t, err)
	assert.Equal(t, "a", next.ID, "FIFO entre jobs da mesma prioridade")

	// CHECK composto: job de instancia com tipo da fila steamcmd e rejeitado.
	_, err = s.W.InsertJob(ctx, dbq.InsertJobParams{
		ID: "bad", Queue: "instance", JobType: "download_mod", PayloadJson: "{}", RequestedBy: "system", CreatedAt: 1, InstanceID: &inst,
	})
	require.Error(t, err)
	// instance_id NULL so e aceito em job terminal.
	_, err = s.W.InsertJob(ctx, dbq.InsertJobParams{
		ID: "orphan", Queue: "instance", JobType: "start", PayloadJson: "{}", RequestedBy: "system", CreatedAt: 1,
	})
	require.Error(t, err)
}

func TestInTxRollsBack(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t)
	insertInstance(t, s, "never", 5)

	errBoom := assert.AnError
	err := s.InTx(ctx, func(q *dbq.Queries) error {
		if err := q.SetInstanceStatus(ctx, dbq.SetInstanceStatusParams{Status: "running", UpdatedAt: 9, ID: "never"}); err != nil {
			return err
		}
		return errBoom
	})
	require.ErrorIs(t, err, errBoom)

	got, err := s.R.GetInstance(ctx, "never")
	require.NoError(t, err)
	assert.Equal(t, "stopped", got.Status, "rollback desfaz a mudanca")
}

func ptr[T any](v T) *T { return &v }

// TestPathWithHashAndPercent: "#" e "%" no caminho nao podem cortar nem trocar o arquivo do banco.
func TestPathWithHashAndPercent(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	a := filepath.Join(base, "DayZ #1", "ord.db")
	b := filepath.Join(base, "DayZ #2 100%", "ord.db")
	for _, p := range []string{a, b} {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		s, err := store.Open(ctx, p)
		require.NoError(t, err)
		_, err = s.Write.Exec(`CREATE TABLE marca (v TEXT); INSERT INTO marca VALUES (?)`, p)
		require.NoError(t, err)
		require.NoError(t, s.Close())
		assert.FileExists(t, p, "o banco fica no caminho pedido")
	}
	s, err := store.Open(ctx, a)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	var v string
	require.NoError(t, s.Read.QueryRow(`SELECT v FROM marca`).Scan(&v))
	assert.Equal(t, a, v, "cada caminho e um banco proprio")
}

func TestRevokeActiveRefreshTokens(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t)
	insertInstance(t, s, "chernarus_1", 0)
	_, err := s.Write.ExecContext(ctx, `UPDATE instances SET status = 'running', desired_state = 'running', pid = 99999 WHERE id = 'chernarus_1'`)
	require.NoError(t, err)

	require.NoError(t, s.W.InsertUser(ctx, dbq.InsertUserParams{
		ID: "u1", Username: "dono", PasswordHash: "hash1", CreatedAt: 1,
	}))
	require.NoError(t, s.W.InsertUser(ctx, dbq.InsertUserParams{
		ID: "u2", Username: "admin", PasswordHash: "hash2", CreatedAt: 1,
	}))
	require.NoError(t, s.W.InsertAPIKey(ctx, dbq.InsertAPIKeyParams{
		ID: "k1", Name: "ci", KeyPrefix: "abcdef123456", KeyHash: "keyhash", Role: "viewer", CreatedBy: "u1", CreatedAt: 1,
	}))

	// Dois refresh tokens ativos (usuarios diferentes) e um ja revogado.
	require.NoError(t, s.W.InsertRefreshToken(ctx, dbq.InsertRefreshTokenParams{
		ID: "rt1", FamilyID: "fam1", UserID: "u1", TokenHash: "h1", CreatedAt: 100, ExpiresAt: 9999999999999,
	}))
	require.NoError(t, s.W.InsertRefreshToken(ctx, dbq.InsertRefreshTokenParams{
		ID: "rt2", FamilyID: "fam2", UserID: "u2", TokenHash: "h2", CreatedAt: 100, ExpiresAt: 9999999999999,
	}))
	require.NoError(t, s.W.InsertRefreshToken(ctx, dbq.InsertRefreshTokenParams{
		ID: "rt_old", FamilyID: "fam_old", UserID: "u1", TokenHash: "h3", CreatedAt: 50, ExpiresAt: 9999999999999,
	}))
	oldRevokedAt := int64(1000)
	require.NoError(t, s.W.RevokeRefreshFamily(ctx, dbq.RevokeRefreshFamilyParams{RevokedAt: &oldRevokedAt, FamilyID: "fam_old"}))

	bootAt := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)
	n, err := s.RevokeActiveRefreshTokens(ctx, bootAt)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n, "apenas os refresh tokens ativos sao revogados")

	rt1, err := s.R.GetRefreshByHash(ctx, "h1")
	require.NoError(t, err)
	require.NotNil(t, rt1.RevokedAt)
	assert.Equal(t, bootAt.UnixMilli(), *rt1.RevokedAt)

	rt2, err := s.R.GetRefreshByHash(ctx, "h2")
	require.NoError(t, err)
	require.NotNil(t, rt2.RevokedAt)
	assert.Equal(t, bootAt.UnixMilli(), *rt2.RevokedAt)

	rtOld, err := s.R.GetRefreshByHash(ctx, "h3")
	require.NoError(t, err)
	require.NotNil(t, rtOld.RevokedAt)
	assert.Equal(t, oldRevokedAt, *rtOld.RevokedAt, "timestamp anterior de revogacao preservado")

	// Idempotente em nova chamada.
	n2, err := s.RevokeActiveRefreshTokens(ctx, bootAt.Add(time.Minute))
	require.NoError(t, err)
	assert.Zero(t, n2)

	// Instancias em execucao e API keys permanecem intactas.
	inst, err := s.R.GetInstance(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Equal(t, "running", inst.Status)
	require.NotNil(t, inst.Pid)
	assert.EqualValues(t, 99999, *inst.Pid)

	k, err := s.R.GetAPIKeyByPrefix(ctx, "abcdef123456")
	require.NoError(t, err)
	assert.Nil(t, k.RevokedAt, "API key nao e revogada no boot")
}

func TestDaemonSettingsPersistence(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t)

	all, err := s.R.ListDaemonSettings(ctx)
	require.NoError(t, err)
	assert.Empty(t, all)

	require.NoError(t, s.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key:       "mod_check_interval_sec",
		Value:     "300",
		UpdatedBy: "pedro",
		UpdatedAt: 1000,
	}))
	require.NoError(t, s.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key:       "server_check_interval_sec",
		Value:     "900",
		UpdatedBy: "pedro",
		UpdatedAt: 1000,
	}))

	got, err := s.R.GetDaemonSetting(ctx, "mod_check_interval_sec")
	require.NoError(t, err)
	assert.Equal(t, "300", got.Value)
	assert.Equal(t, "pedro", got.UpdatedBy)
	assert.EqualValues(t, 1000, got.UpdatedAt)

	// Upsert sobrescreve valor e metadados de auditoria.
	require.NoError(t, s.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key:       "mod_check_interval_sec",
		Value:     "600",
		UpdatedBy: "admin2",
		UpdatedAt: 2000,
	}))
	got, err = s.R.GetDaemonSetting(ctx, "mod_check_interval_sec")
	require.NoError(t, err)
	assert.Equal(t, "600", got.Value)
	assert.Equal(t, "admin2", got.UpdatedBy)
	assert.EqualValues(t, 2000, got.UpdatedAt)

	all, err = s.R.ListDaemonSettings(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, "mod_check_interval_sec", all[0].Key)
	assert.Equal(t, "server_check_interval_sec", all[1].Key)

	require.NoError(t, s.W.DeleteDaemonSetting(ctx, "mod_check_interval_sec"))
	_, err = s.R.GetDaemonSetting(ctx, "mod_check_interval_sec")
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestValidatorPendingRulesPersistence(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t)
	insertInstance(t, s, "chernarus_1", 0)
	insertInstance(t, s, "livonia_1", 1)

	all, err := s.R.ListValidatorPendingRules(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Empty(t, all)

	require.NoError(t, s.W.UpsertValidatorPendingRule(ctx, dbq.UpsertValidatorPendingRuleParams{
		InstanceID:  "chernarus_1",
		Fingerprint: "fp_aaa",
		Rule:        "type_invalid",
		FilePath:    "db/types.xml",
		ItemKey:     "AKM:lifetime",
		Reason:      "aguardando ajuste",
		MarkedBy:    "pedro",
		MarkedAt:    1000,
	}))
	require.NoError(t, s.W.UpsertValidatorPendingRule(ctx, dbq.UpsertValidatorPendingRuleParams{
		InstanceID:  "chernarus_1",
		Fingerprint: "fp_bbb",
		Rule:        "min_gt_nominal",
		FilePath:    "custom/mod_types.xml",
		ItemKey:     "ModRifle",
		Reason:      "temporario",
		MarkedBy:    "admin",
		MarkedAt:    2000,
	}))
	require.NoError(t, s.W.UpsertValidatorPendingRule(ctx, dbq.UpsertValidatorPendingRuleParams{
		InstanceID:  "livonia_1",
		Fingerprint: "fp_aaa",
		Rule:        "type_invalid",
		FilePath:    "db/types.xml",
		ItemKey:     "AKM:lifetime",
		Reason:      "outra instancia",
		MarkedBy:    "admin",
		MarkedAt:    1500,
	}))

	// Upsert atualiza motivo e metadados preservando chave primaria composta.
	require.NoError(t, s.W.UpsertValidatorPendingRule(ctx, dbq.UpsertValidatorPendingRuleParams{
		InstanceID:  "chernarus_1",
		Fingerprint: "fp_aaa",
		Rule:        "type_invalid",
		FilePath:    "db/types.xml",
		ItemKey:     "AKM:lifetime",
		Reason:      "motivo revisado",
		MarkedBy:    "admin2",
		MarkedAt:    3000,
	}))

	got, err := s.R.GetValidatorPendingRule(ctx, dbq.GetValidatorPendingRuleParams{
		InstanceID:  "chernarus_1",
		Fingerprint: "fp_aaa",
	})
	require.NoError(t, err)
	assert.Equal(t, "motivo revisado", got.Reason)
	assert.Equal(t, "admin2", got.MarkedBy)
	assert.EqualValues(t, 3000, got.MarkedAt)

	list, err := s.R.ListValidatorPendingRules(ctx, "chernarus_1")
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "fp_aaa", list[0].Fingerprint, "ordenado por marked_at DESC")
	assert.Equal(t, "fp_bbb", list[1].Fingerprint)

	n, err := s.W.DeleteValidatorPendingRule(ctx, dbq.DeleteValidatorPendingRuleParams{
		InstanceID:  "chernarus_1",
		Fingerprint: "fp_aaa",
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)

	n, err = s.W.DeleteValidatorPendingRule(ctx, dbq.DeleteValidatorPendingRuleParams{
		InstanceID:  "chernarus_1",
		Fingerprint: "fp_aaa",
	})
	require.NoError(t, err)
	assert.Zero(t, n, "remocao repetida e idempotente")

	// Isolamento entre instancias preservado; exclusao da instancia remove pendentes em cascata.
	livList, err := s.R.ListValidatorPendingRules(ctx, "livonia_1")
	require.NoError(t, err)
	require.Len(t, livList, 1)

	_, err = s.Write.ExecContext(ctx, `DELETE FROM instances WHERE id = 'livonia_1'`)
	require.NoError(t, err)
	livList, err = s.R.ListValidatorPendingRules(ctx, "livonia_1")
	require.NoError(t, err)
	assert.Empty(t, livList, "ON DELETE CASCADE limpa pendentes da instancia removida")
}
