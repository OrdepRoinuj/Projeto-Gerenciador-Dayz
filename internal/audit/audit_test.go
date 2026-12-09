package audit_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	return st
}

func TestChainAndVerify(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	l := audit.New(st)

	n, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.Zero(t, n)

	for _, a := range []string{"instance.start", "instance.stop", "rcon.send"} {
		require.NoError(t, l.Record(ctx, audit.Entry{
			ActorType: audit.ActorLocalCLI, ActorID: `DIE\admin`, InstanceID: "chernarus_1", Action: a,
			Result: audit.ResultSuccess, Metadata: map[string]any{"reason": "teste", "rcon_password": "vaza?", "steam_guard": "x"},
		}))
	}
	n, err = audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.Equal(t, 3, n)

	rows, err := st.R.ListAuditChain(ctx)
	require.NoError(t, err)
	assert.Equal(t, audit.ZeroHash, rows[0].PrevHash)
	assert.Equal(t, rows[0].Hash, rows[1].PrevHash)
	assert.Equal(t, "local", rows[0].ActorIp)
	assert.Equal(t, `{"reason":"teste"}`, rows[0].MetadataJson, "chaves sensiveis removidas")
}

func TestVerifyDetectsTampering(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	l := audit.New(st)
	for range 3 {
		require.NoError(t, l.Record(ctx, audit.Entry{ActorType: audit.ActorSystem, ActorID: "system", Action: "x", Result: audit.ResultSuccess}))
	}
	// Os triggers impedem UPDATE; simulamos quem edita o arquivo direto removendo-os.
	_, err := st.Write.Exec("DROP TRIGGER audit_logs_no_update")
	require.NoError(t, err)
	_, err = st.Write.Exec("UPDATE audit_logs SET action = 'adulterado' WHERE id = 2")
	require.NoError(t, err)

	_, err = audit.Verify(ctx, st)
	require.ErrorIs(t, err, audit.ErrBrokenChain)
	assert.Contains(t, err.Error(), "id=2")
}

func TestRecordValidates(t *testing.T) {
	st := openStore(t)
	require.Error(t, audit.New(st).Record(context.Background(), audit.Entry{Action: "x"}))
}

func TestScrubsSessionSecrets(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	l := audit.New(st)

	require.NoError(t, l.Record(ctx, audit.Entry{
		ActorType: audit.ActorSystem,
		ActorID:   "ordd",
		Action:    "auth.sessions_revoked_on_boot",
		Result:    audit.ResultSuccess,
		Metadata: map[string]any{
			"revoked_count": 3,
			"reason":        "daemon_boot",
			"refresh_token": "rt-secret-val",
			"access_token":  "at-secret-val",
			"cookie":        "ord_refresh=rt-secret-val",
			"authorization": "Bearer eyJ.secret.jwt",
			"jwt":           "eyJ.secret.jwt",
			"bearer":        "eyJ.secret.jwt",
			"totp_secret":   "JBSWY3DPEHPK3PXP",
			"password_hash": "$argon2id$secret",
		},
	}))

	n, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	rows, err := st.R.ListAuditChain(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, `{"reason":"daemon_boot","revoked_count":3}`, rows[0].MetadataJson)
}

func TestHMACChainHybridLegacyAndTamperDetection(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)

	masterKey := []byte("0123456789abcdef0123456789abcdef")
	otherMasterKey := []byte("fedcba9876543210fedcba9876543210")

	hmacKey, err := audit.DeriveKey(masterKey)
	require.NoError(t, err)
	assert.Len(t, hmacKey, 32)
	wrongKey, err := audit.DeriveKey(otherMasterKey)
	require.NoError(t, err)
	assert.NotEqual(t, hmacKey, wrongKey)

	// 1. Grava 2 registros legados em SHA-256 puro (simulando ord.db existente).
	legacyLogger := audit.New(st)
	for _, act := range []string{"legacy.start", "legacy.stop"} {
		require.NoError(t, legacyLogger.Record(ctx, audit.Entry{
			ActorType: audit.ActorSystem, ActorID: "ordd", Action: act, Result: audit.ResultSuccess,
		}))
	}

	// 2. Evolui para Logger com HMAC derivado da master_key e grava mais 2 registros.
	hmacLogger, err := audit.NewFromMasterKey(st, masterKey)
	require.NoError(t, err)
	for _, act := range []string{"hmac.start", "hmac.stop"} {
		require.NoError(t, hmacLogger.Record(ctx, audit.Entry{
			ActorType: audit.ActorUser, ActorID: "admin", ActorIP: "127.0.0.1", InstanceID: "chernarus_1",
			Action: act, Result: audit.ResultSuccess, Metadata: map[string]any{"ok": true},
		}))
	}

	rows, err := st.R.ListAuditChain(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 4)
	assert.False(t, strings.HasPrefix(rows[0].Hash, audit.HMACPrefix))
	assert.False(t, strings.HasPrefix(rows[1].Hash, audit.HMACPrefix))
	assert.True(t, strings.HasPrefix(rows[2].Hash, audit.HMACPrefix))
	assert.True(t, strings.HasPrefix(rows[3].Hash, audit.HMACPrefix))
	assert.Equal(t, rows[1].Hash, rows[2].PrevHash, "registro HMAC encadeia sobre o ultimo hash legado")
	assert.Equal(t, rows[2].Hash, rows[3].PrevHash)

	// 3. Verificacao hibrida passa com a chave correta (tanto via Verify quanto via Logger.Verify).
	n, err := audit.Verify(ctx, st, hmacKey)
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	n, err = hmacLogger.Verify(ctx)
	require.NoError(t, err)
	assert.Equal(t, 4, n)

	// 4. Sem chave ou com chave errada, registros HMAC sao rejeitados.
	_, err = audit.Verify(ctx, st)
	require.ErrorIs(t, err, audit.ErrBrokenChain)
	_, err = audit.Verify(ctx, st, wrongKey)
	require.ErrorIs(t, err, audit.ErrBrokenChain)

	// 5. Adulteracao + recalculo da cadeia SEM a master_key (atacante tentando forjar com chave errada
	// ou rebaixando para SHA-256 puro) e detectada por audit.Verify.
	_, err = st.Write.Exec("DROP TRIGGER audit_logs_no_update")
	require.NoError(t, err)

	// 5a. Atacante adultera linha 3 e recalcula linha 3 e 4 com chave errada.
	forgedH3, err := audit.HashHMAC(wrongKey, rows[2].PrevHash, rows[2].CreatedAt, rows[2].ActorType, rows[2].ActorID, rows[2].ActorIp, rows[2].InstanceID, "adulterado", rows[2].Result, rows[2].MetadataJson)
	require.NoError(t, err)
	forgedH4, err := audit.HashHMAC(wrongKey, forgedH3, rows[3].CreatedAt, rows[3].ActorType, rows[3].ActorID, rows[3].ActorIp, rows[3].InstanceID, rows[3].Action, rows[3].Result, rows[3].MetadataJson)
	require.NoError(t, err)
	_, err = st.Write.Exec("UPDATE audit_logs SET action = 'adulterado', hash = ? WHERE id = ?", forgedH3, rows[2].ID)
	require.NoError(t, err)
	_, err = st.Write.Exec("UPDATE audit_logs SET prev_hash = ?, hash = ? WHERE id = ?", forgedH3, forgedH4, rows[3].ID)
	require.NoError(t, err)

	_, err = audit.Verify(ctx, st, hmacKey)
	require.ErrorIs(t, err, audit.ErrBrokenChain)
	assert.Contains(t, err.Error(), "id=3")

	// 5b. Restaura linha 3 e simula ataque de rebaixamento na linha 4 (HMAC -> SHA-256 puro).
	_, err = st.Write.Exec("UPDATE audit_logs SET action = ?, hash = ? WHERE id = ?", rows[2].Action, rows[2].Hash, rows[2].ID)
	require.NoError(t, err)
	downgradedH4, err := audit.Hash(rows[2].Hash, rows[3].CreatedAt, rows[3].ActorType, rows[3].ActorID, rows[3].ActorIp, rows[3].InstanceID, "downgraded", rows[3].Result, rows[3].MetadataJson)
	require.NoError(t, err)
	_, err = st.Write.Exec("UPDATE audit_logs SET action = 'downgraded', prev_hash = ?, hash = ? WHERE id = ?", rows[2].Hash, downgradedH4, rows[3].ID)
	require.NoError(t, err)

	_, err = audit.Verify(ctx, st, hmacKey)
	require.ErrorIs(t, err, audit.ErrBrokenChain)
	assert.Contains(t, err.Error(), "id=4")
}
