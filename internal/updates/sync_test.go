package updates_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/updates"
)

// downloadNow simula o download_mod concluido: grava a versao nova no deposito e o job completed.
type downloadNow struct {
	st      *store.Store
	version string
	ids     []string
}

func (d *downloadNow) EnqueueDownload(ctx context.Context, id, by string) (string, error) {
	d.ids = append(d.ids, id)
	if _, err := d.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES (?, ?, '/depot', 1, 'h', 99)`, id, d.version); err != nil {
		return "", err
	}
	jid := jobs.NewID()
	if _, err := d.st.W.InsertJob(ctx, dbq.InsertJobParams{ID: jid, Queue: "steamcmd", JobType: "download_mod",
		Priority: 0, PayloadJson: "{}", RequestedBy: by, CreatedAt: 1}); err != nil {
		return "", err
	}
	done := int64(2)
	return jid, d.st.W.FinishJob(ctx, dbq.FinishJobParams{Status: "completed", FinishedAt: &done, ID: jid})
}

func byID(cs []updates.ModCheck) map[string]updates.ModCheck {
	m := map[string]updates.ModCheck{}
	for _, c := range cs {
		m[c.WorkshopID] = c
	}
	return m
}

func TestCheckReportsWithoutDownloading(t *testing.T) {
	e := setup(t, 1732400000)
	e.addMod(t, "111", "mod", "1731004800", "1731004800")               // Workshop mais novo
	e.addMod(t, "222", "mod", "1731004800", "1731004800", "1732400000") // ja baixado, falta o restart
	e.addMod(t, "333", "mod", "1731004800", "1731004800")
	_, err := e.st.Write.Exec(`UPDATE instance_mods SET pinned_version = '1731004800' WHERE workshop_id = '333'`)
	require.NoError(t, err)

	got, err := e.svc.Check(context.Background(), "i1")
	require.NoError(t, err)
	m := byID(got)
	assert.True(t, m["111"].Download)
	assert.False(t, m["111"].Apply)
	assert.False(t, m["222"].Download)
	assert.True(t, m["222"].Apply, "versao mais nova no deposito do que a ativa")
	assert.Equal(t, "1731004800", m["333"].Pinned)
	assert.False(t, m["333"].Apply, "fixado nao muda no boot")
	assert.Equal(t, "m111", m["111"].Name)
	assert.Empty(t, e.dl.ids, "check nunca baixa (spec 6.3)")

	all, err := e.svc.Check(context.Background(), "")
	require.NoError(t, err)
	assert.Len(t, all, 3)
	assert.Empty(t, byID(all)["222"].Active, "sem instancia nao ha versao ativa")

	_, err = e.svc.Check(context.Background(), "nao_existe")
	require.Error(t, err)
}

func TestSyncDownloadsThenSafeRestart(t *testing.T) {
	e := setup(t, 1732400000)
	dl := &downloadNow{st: e.st, version: strconv.Itoa(1732400000)}
	e.svc.Mods = dl
	e.addMod(t, "111", "mod", "1731004800", "1731004800")
	e.addMod(t, "333", "mod", "1731004800", "1731004800")
	_, err := e.st.Write.Exec(`UPDATE instance_mods SET auto_update = 0 WHERE workshop_id = '333'`)
	require.NoError(t, err)

	res, err := e.svc.Sync(context.Background(), "i1", false, "dono")
	require.NoError(t, err)
	assert.Equal(t, []string{"111"}, dl.ids, "so o que tem versao nova e auto_update")
	assert.Contains(t, res.Downloads, "111")
	assert.Equal(t, []string{"111"}, res.Apply)
	assert.Contains(t, res.Skipped["333"], "auto_update desligado")
	assert.True(t, res.Restart)
	e.svc.Wait()
	require.Equal(t, 1, e.sup.count(), "restart depois do download")
	assert.Equal(t, []int{10, 5, 1}, e.sup.calls[0].WarnMins, "restart seguro com os avisos da instancia")
	assert.Zero(t, e.dep.calls, "sync nao atualiza o servidor")
}

func TestSyncImmediateSkipsWarnings(t *testing.T) {
	e := setup(t, 0)
	e.addMod(t, "111", "mod", "1", "1", "2") // ja baixado
	res, err := e.svc.Sync(context.Background(), "i1", true, "dono")
	require.NoError(t, err)
	assert.Empty(t, res.Downloads)
	assert.Equal(t, []string{"111"}, res.Apply)
	e.svc.Wait()
	require.Equal(t, 1, e.sup.count())
	assert.Empty(t, e.sup.calls[0].WarnMins, "--immediate: so #lock e #shutdown")
}

func TestSyncStoppedOrUpToDate(t *testing.T) {
	e := setup(t, 0)
	e.addMod(t, "111", "mod", "1", "1")
	res, err := e.svc.Sync(context.Background(), "i1", false, "dono")
	require.NoError(t, err)
	assert.False(t, res.Restart)
	assert.Contains(t, res.Message, "ja estao na versao mais recente")

	e.addMod(t, "222", "mod", "1", "1", "2")
	_, err = e.st.Write.Exec(`UPDATE instances SET status='stopped', desired_state='stopped' WHERE id='i1'`)
	require.NoError(t, err)
	res, err = e.svc.Sync(context.Background(), "i1", false, "dono")
	require.NoError(t, err)
	assert.False(t, res.Restart)
	assert.Contains(t, res.Message, "proximo boot")
	e.svc.Wait()
	assert.Zero(t, e.sup.count())
}
