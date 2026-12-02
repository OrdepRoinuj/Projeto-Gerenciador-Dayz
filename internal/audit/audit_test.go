package audit_test

import (
	"context"
	"path/filepath"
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
