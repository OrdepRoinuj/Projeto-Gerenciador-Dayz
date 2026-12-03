package store_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

func i64(v int64) *int64 { return &v }

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	return st
}

func TestOperationalPoliciesFallbackPersistAndReset(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	cfg := &config.Config{
		ClientUpdateMaxDelay: 20 * time.Minute,
		DepotKeepVersions:    4,
		LogRetentionDays:     10,
		WipeRetentionDays:    45,
		SteamCMDRetries:      5,
	}

	// Chaves de agendamento de internal/updates devem conviver sem interferencia.
	require.NoError(t, st.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key: "mod_check_interval_sec", Value: "300", UpdatedBy: "admin", UpdatedAt: 1000,
	}))
	require.NoError(t, st.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key: "server_check_interval_sec", Value: "600", UpdatedBy: "admin", UpdatedAt: 1000,
	}))

	p := store.NewOperationalPolicies(st, cfg)
	require.NoError(t, p.Load(ctx))

	// Fallback integral para config.Config quando nao ha overrides.
	assert.Equal(t, 20*time.Minute, p.ClientUpdateMaxDelay())
	assert.Equal(t, 4, p.DepotKeepVersions())
	assert.Equal(t, 10, p.LogRetentionDays())
	assert.Equal(t, 45, p.WipeRetentionDays())
	assert.Equal(t, 5, p.SteamCMDRetries())

	snap := p.Snapshot()
	for _, entry := range p.Entries() {
		assert.Equal(t, store.SourceDefault, entry.Source)
		assert.Equal(t, entry.DefaultValue, entry.Value)
		assert.Empty(t, entry.UpdatedBy)
		assert.Nil(t, entry.UpdatedAt)
	}
	assert.EqualValues(t, 1200, snap.ClientUpdateMaxDelaySec.Value)
	assert.True(t, snap.ClientUpdateMaxDelaySec.AllowZero)

	// Atualizacao parcial atomica (InTx) com override.
	updated, changes, err := p.Update(ctx, store.OperationalPoliciesPatch{
		ClientUpdateMaxDelaySec: i64(0),
		DepotKeepVersions:       i64(7),
		LogRetentionDays:        i64(3),
		WipeRetentionDays:       i64(90),
		SteamCMDRetries:         i64(1),
	}, "owner_1")
	require.NoError(t, err)
	require.Len(t, changes, 5)
	assert.Equal(t, store.SourceOverride, updated.ClientUpdateMaxDelaySec.Source)
	assert.EqualValues(t, 0, updated.ClientUpdateMaxDelaySec.Value)
	assert.EqualValues(t, 1200, updated.ClientUpdateMaxDelaySec.DefaultValue)
	assert.Equal(t, "owner_1", updated.ClientUpdateMaxDelaySec.UpdatedBy)
	require.NotNil(t, updated.ClientUpdateMaxDelaySec.UpdatedAt)

	assert.Equal(t, time.Duration(0), p.ClientUpdateMaxDelay())
	assert.Equal(t, 7, p.DepotKeepVersions())
	assert.Equal(t, 3, p.LogRetentionDays())
	assert.Equal(t, 90, p.WipeRetentionDays())
	assert.Equal(t, 1, p.SteamCMDRetries())

	// Recarga em uma nova instancia (simulando novo boot do ordd) preserva os overrides.
	p2 := store.NewOperationalPolicies(st, cfg)
	require.NoError(t, p2.Load(ctx))
	assert.Equal(t, time.Duration(0), p2.ClientUpdateMaxDelay())
	assert.Equal(t, 7, p2.DepotKeepVersions())
	assert.Equal(t, 3, p2.LogRetentionDays())
	assert.Equal(t, 90, p2.WipeRetentionDays())
	assert.Equal(t, 1, p2.SteamCMDRetries())
	assert.Equal(t, store.SourceOverride, p2.Snapshot().DepotKeepVersions.Source)

	// Reset seletivo de 1 chave restaura apenas ela via DeleteDaemonSetting.
	afterOne, resetChanges, err := p2.Reset(ctx, store.PolicyDepotKeepVersions)
	require.NoError(t, err)
	require.Len(t, resetChanges, 1)
	assert.Equal(t, store.PolicyDepotKeepVersions, resetChanges[0].Key)
	assert.Equal(t, store.SourceOverride, resetChanges[0].PrevSource)
	assert.Equal(t, store.SourceDefault, resetChanges[0].NextSource)
	assert.EqualValues(t, 7, resetChanges[0].PrevValue)
	assert.EqualValues(t, 4, resetChanges[0].NextValue)
	assert.Equal(t, store.SourceDefault, afterOne.DepotKeepVersions.Source)
	assert.Equal(t, 4, p2.DepotKeepVersions())
	assert.Equal(t, store.SourceOverride, afterOne.LogRetentionDays.Source)

	// Reset total (sem argumentos) restaura todas as 5 politicas sem apagar chaves de internal/updates.
	afterAll, resetAllChanges, err := p2.Reset(ctx)
	require.NoError(t, err)
	require.Len(t, resetAllChanges, 4)
	assert.Equal(t, store.SourceDefault, afterAll.ClientUpdateMaxDelaySec.Source)
	assert.Equal(t, store.SourceDefault, afterAll.LogRetentionDays.Source)
	assert.Equal(t, store.SourceDefault, afterAll.WipeRetentionDays.Source)
	assert.Equal(t, store.SourceDefault, afterAll.SteamCMDRetries.Source)

	// Garante que mod_check_interval_sec e server_check_interval_sec permaneceram intactas.
	modRow, err := st.R.GetDaemonSetting(ctx, "mod_check_interval_sec")
	require.NoError(t, err)
	assert.Equal(t, "300", modRow.Value)
	srvRow, err := st.R.GetDaemonSetting(ctx, "server_check_interval_sec")
	require.NoError(t, err)
	assert.Equal(t, "600", srvRow.Value)
}

func TestOperationalPoliciesValidationAndIsolation(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	p := store.NewOperationalPolicies(st, &config.Config{
		ClientUpdateMaxDelay: 30 * time.Minute,
		DepotKeepVersions:    2,
		LogRetentionDays:     14,
		WipeRetentionDays:    30,
		SteamCMDRetries:      3,
	})
	require.NoError(t, p.Load(ctx))

	// Patch vazio rejeitado.
	_, _, err := p.Update(ctx, store.OperationalPoliciesPatch{}, "owner")
	require.Error(t, err)
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	// Faixas invalidas devem ser rejeitadas sem gravar nenhum campo do patch (atomicidade).
	badPatches := []store.OperationalPoliciesPatch{
		{ClientUpdateMaxDelaySec: i64(-1)},
		{ClientUpdateMaxDelaySec: i64(59)},
		{ClientUpdateMaxDelaySec: i64(86401)},
		{DepotKeepVersions: i64(0)},
		{DepotKeepVersions: i64(21)},
		{LogRetentionDays: i64(0)},
		{LogRetentionDays: i64(366)},
		{WipeRetentionDays: i64(0)},
		{WipeRetentionDays: i64(366)},
		{SteamCMDRetries: i64(-1)},
		{SteamCMDRetries: i64(11)},
		// Mistura um campo valido com um invalido: nenhum pode ser persistido.
		{DepotKeepVersions: i64(5), SteamCMDRetries: i64(99)},
	}
	for _, bp := range badPatches {
		_, _, err := p.Update(ctx, bp, "owner")
		require.Error(t, err)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
	}
	assert.Equal(t, 2, p.DepotKeepVersions(), "patch parcialmente invalido nao altera estado")
	assert.Equal(t, store.SourceDefault, p.Snapshot().DepotKeepVersions.Source)

	// Chaves desconhecidas ou fora da lista fechada (ex.: segredos ou chaves de updates) sao rejeitadas.
	for _, forbidden := range []string{"mod_check_interval_sec", "server_check_interval_sec", "jwt_secret", "discord_webhook_url", "liveness_failures", ""} {
		assert.False(t, store.IsOperationalPolicyKey(forbidden))
		err := store.ValidateOperationalPolicy(forbidden, 5)
		require.Error(t, err)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
		_, _, err = p.Reset(ctx, forbidden)
		require.Error(t, err)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
	}

	// Valores corrompidos ou fora da faixa gravados manualmente no SQLite sao ignorados no Load.
	require.NoError(t, st.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key: store.PolicyDepotKeepVersions, Value: "999", UpdatedBy: "manual", UpdatedAt: 1,
	}))
	require.NoError(t, st.W.UpsertDaemonSetting(ctx, dbq.UpsertDaemonSettingParams{
		Key: store.PolicyLogRetentionDays, Value: "nao_inteiro", UpdatedBy: "manual", UpdatedAt: 1,
	}))
	require.NoError(t, p.Load(ctx))
	assert.Equal(t, 2, p.DepotKeepVersions())
	assert.Equal(t, 14, p.LogRetentionDays())
	assert.Equal(t, store.SourceDefault, p.Snapshot().DepotKeepVersions.Source)
	assert.Equal(t, store.SourceDefault, p.Snapshot().LogRetentionDays.Source)
}

func TestOperationalPoliciesConcurrentAccessRace(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	p := store.NewOperationalPolicies(st, &config.Config{
		ClientUpdateMaxDelay: 30 * time.Minute,
		DepotKeepVersions:    2,
		LogRetentionDays:     14,
		WipeRetentionDays:    30,
		SteamCMDRetries:      3,
	})
	require.NoError(t, p.Load(ctx))

	var wg sync.WaitGroup
	// Leitores concorrentes de todos os getters e snapshots.
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				_ = p.ClientUpdateMaxDelay()
				_ = p.DepotKeepVersions()
				_ = p.LogRetentionDays()
				_ = p.WipeRetentionDays()
				_ = p.SteamCMDRetries()
				_ = p.Snapshot()
				_ = p.Entries()
			}
		}()
	}

	// Escritores concorrentes (Update, Reset e Load).
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := range 30 {
			delay := int64(60 + (i%5)*60)
			keep := int64(1 + (i % 10))
			retries := int64(i % 11)
			_, _, err := p.Update(ctx, store.OperationalPoliciesPatch{
				ClientUpdateMaxDelaySec: &delay,
				DepotKeepVersions:       &keep,
				SteamCMDRetries:         &retries,
			}, "owner_a")
			assert.NoError(t, err)
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 30 {
			logDays := int64(1 + (i % 30))
			wipeDays := int64(1 + (i % 60))
			_, _, err := p.Update(ctx, store.OperationalPoliciesPatch{
				LogRetentionDays:  &logDays,
				WipeRetentionDays: &wipeDays,
			}, "owner_b")
			assert.NoError(t, err)
			if i%5 == 0 {
				_, _, err := p.Reset(ctx, store.PolicyLogRetentionDays)
				assert.NoError(t, err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 20 {
			assert.NoError(t, p.Load(ctx))
		}
	}()

	wg.Wait()
}
