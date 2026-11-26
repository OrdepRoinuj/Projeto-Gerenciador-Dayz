package content

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/platform"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// typesFile e o nome do arquivo de tipos em disco nos testes: "Types.xml" onde o sistema de
// arquivos ignora maiusculas (NTFS, testa a grafia preservada) e "types.xml" no Linux, onde os
// dois nomes seriam arquivos diferentes.
var typesFile = map[bool]string{true: "Types.xml", false: "types.xml"}[platform.CaseInsensitiveFS]

const (
	typesXML   = "<types>\n    <type name=\"AKM\">\n        <nominal>10</nominal>\n    </type>\n</types>\n"
	economyXML = "<economycore>\n    <ce folder=\"db\">\n        <file name=\"types.xml\" type=\"types\"/>\n    </ce>\n</economycore>\n"
)

type fakeLife struct {
	st       *store.Store
	restarts int
}

func (f *fakeLife) WithStopped(ctx context.Context, id string, fn func(dbq.Instance) error) error {
	inst, err := f.st.R.GetInstance(ctx, id)
	if err != nil {
		return err
	}
	if running(inst.Status) {
		return cli.Codef(cli.ExitPrecondition, "instancia rodando")
	}
	return fn(inst)
}

func (f *fakeLife) RestartBefore(ctx context.Context, _ string, _ string, before func(context.Context) error) error {
	f.restarts++
	return before(ctx)
}

type events struct {
	mu  sync.Mutex
	got []string
}

func (e *events) add(_ string, action string, _ map[string]any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.got = append(e.got, action)
}

func (e *events) has(a string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, g := range e.got {
		if g == a {
			return true
		}
	}
	return false
}

type env struct {
	s       *Service
	st      *store.Store
	mission string
	ev      *events
	life    *fakeLife
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	root := filepath.Join(dir, "instances", "chernarus_1")
	mission := filepath.Join(root, "server", "mpmissions", "ord.chernarusplus")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", typesFile), []byte(typesXML), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "cfgeconomycore.xml"), []byte(economyXML), 0o640))
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{ID: "chernarus_1", Name: "C", RootPath: root,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus", GamePort: 2302, QueryPort: 27016,
		RconPort: 2310, RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1}))
	ev := &events{}
	life := &fakeLife{st: st}
	s := &Service{Cfg: &config.Config{DataDir: dir, ContentMaxFileMB: 5, ContentHistoryMax: 50}, Store: st, Life: life, OnEvent: ev.add}
	return &env{s: s, st: st, mission: mission, ev: ev, life: life}
}

func (e *env) save(t *testing.T, rel, data string) {
	t.Helper()
	st, err := e.s.Status(context.Background(), "chernarus_1")
	require.NoError(t, err)
	_, err = e.s.Save(context.Background(), "chernarus_1", rel, []byte(data), st.DraftRev, "dono")
	require.NoError(t, err)
}

func (e *env) disk(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.mission, filepath.FromSlash(rel)))
	if errors.Is(err, os.ErrNotExist) {
		return "<nao existe>"
	}
	require.NoError(t, err)
	return string(b)
}

func (e *env) setStatus(t *testing.T, status string) {
	t.Helper()
	_, err := e.st.Write.Exec(`UPDATE instances SET status = ? WHERE id = 'chernarus_1'`, status)
	require.NoError(t, err)
}

func (e *env) inst(t *testing.T) dbq.Instance {
	t.Helper()
	i, err := e.st.R.GetInstance(context.Background(), "chernarus_1")
	require.NoError(t, err)
	return i
}

func edited(n string) string {
	return strings.Replace(typesXML, "<nominal>10</nominal>", "<nominal>"+n+"</nominal>", 1)
}

func TestPublishStoppedPreservesCasing(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.save(t, "db/types.xml", edited("20"))
	e.save(t, "custom/my_types.xml", "<types/>\n")
	res, err := e.s.Publish(ctx, "chernarus_1", "dono", false)
	require.NoError(t, err)
	assert.NotEmpty(t, res.BatchID)
	assert.Equal(t, edited("20"), e.disk(t, "db/"+typesFile))
	entries, _ := os.ReadDir(filepath.Join(e.mission, "db"))
	require.Len(t, entries, 1)
	assert.Equal(t, typesFile, entries[0].Name(), "a grafia original do arquivo e preservada")
	assert.Equal(t, "<types/>\n", e.disk(t, "custom/my_types.xml"))
	st, _ := e.s.Status(ctx, "chernarus_1")
	assert.Empty(t, st.Files, "rascunho limpo")
	h, err := e.s.History(ctx, "chernarus_1", "")
	require.NoError(t, err)
	require.Len(t, h, 2)
	assert.Equal(t, res.BatchID, h[0].BatchID)
	assert.Equal(t, res.BatchID, h[1].BatchID, "mesmo lote")
	_, err = e.s.Publish(ctx, "chernarus_1", "dono", false)
	require.ErrorIs(t, err, ErrEmptyDraft)
}

func TestSyntaxErrorBlocks(t *testing.T) {
	e := newEnv(t)
	e.save(t, "db/types.xml", "<types>\n<type name=\"x\">\n</types>\n")
	res, err := e.s.Publish(context.Background(), "chernarus_1", "dono", false)
	require.ErrorIs(t, err, ErrInvalid)
	assert.Equal(t, cli.ExitPrecondition, cli.Code(err))
	require.Len(t, res.Problems, 1)
	assert.Equal(t, 3, res.Problems[0].Line)
	assert.Equal(t, typesXML, e.disk(t, "db/"+typesFile))
}

// TestPendingAppliedAtBoot e o T-27.
func TestPendingAppliedAtBoot(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.setStatus(t, "running")
	e.save(t, "db/types.xml", edited("30"))
	res, err := e.s.Publish(ctx, "chernarus_1", "dono", false)
	require.NoError(t, err)
	assert.True(t, res.Pending)
	assert.Equal(t, typesXML, e.disk(t, "db/"+typesFile), "disco inalterado ate o proximo boot")
	st, _ := e.s.Status(ctx, "chernarus_1")
	assert.Equal(t, "pending_publish", st.Status)

	e.s.ApplyPending(ctx, e.inst(t)) // supervisor, antes do boot
	assert.Equal(t, edited("30"), e.disk(t, "db/"+typesFile))
	h, _ := e.s.History(ctx, "chernarus_1", "db/types.xml")
	require.Len(t, h, 1)
	assert.Equal(t, "boot", h[0].Trigger)
	assert.True(t, e.ev.has("content.publish"))

	// publicar e reiniciar com aviso
	e.save(t, "db/types.xml", edited("40"))
	res, err = e.s.Publish(ctx, "chernarus_1", "dono", true)
	require.NoError(t, err)
	assert.True(t, res.Restarted)
	assert.Equal(t, 1, e.life.restarts)
	assert.Equal(t, edited("40"), e.disk(t, "db/"+typesFile))
}

// TestConflict e o T-28.
func TestConflict(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.save(t, "db/types.xml", edited("50"))
	outside := typesXML + "<!-- mexido por fora -->\n"
	require.NoError(t, os.WriteFile(filepath.Join(e.mission, "db", typesFile), []byte(outside), 0o640))

	// manual: aborta, nada muda, diff de tres vias
	res, err := e.s.Publish(ctx, "chernarus_1", "dono", false)
	require.ErrorIs(t, err, ErrConflict)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))
	assert.Equal(t, []string{"db/types.xml"}, res.Conflicts)
	assert.Equal(t, outside, e.disk(t, "db/"+typesFile))
	st, _ := e.s.Status(ctx, "chernarus_1")
	assert.Equal(t, "conflict", st.Status)
	tw, err := e.s.Diff(ctx, "chernarus_1", "db/types.xml")
	require.NoError(t, err)
	assert.True(t, tw.Conflict)
	assert.Equal(t, typesXML, tw.Base)
	assert.Equal(t, outside, tw.Disk)
	assert.Contains(t, tw.BaseToDisk, "+<!-- mexido por fora -->")
	assert.Contains(t, tw.DiskToDraft, "+        <nominal>50</nominal>")

	// boot automatico: marca conflito, alerta e sobe com o disco atual
	_, err = e.st.Write.Exec(`UPDATE content_drafts SET status = 'pending_publish'`)
	require.NoError(t, err)
	e.s.ApplyPending(ctx, e.inst(t))
	assert.Equal(t, outside, e.disk(t, "db/"+typesFile))
	st, _ = e.s.Status(ctx, "chernarus_1")
	assert.Equal(t, "conflict", st.Status)
	assert.True(t, e.ev.has("content.publish_conflict"))

	// restart com conflito: falha antes de derrubar a instancia
	e.setStatus(t, "running")
	_, err = e.s.Publish(ctx, "chernarus_1", "dono", true)
	require.ErrorIs(t, err, ErrConflict)
	assert.Zero(t, e.life.restarts, "sem downtime")
}

// TestRevertBatch e o T-31.
func TestRevertBatch(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	economy2 := strings.Replace(economyXML, "    </ce>", "    </ce>\n    <ce folder=\"custom\">\n        <file name=\"custom_types.xml\" type=\"types\"/>\n    </ce>", 1)
	e.save(t, "cfgeconomycore.xml", economy2)
	e.save(t, "custom/custom_types.xml", "<types/>\n")
	res, err := e.s.Publish(ctx, "chernarus_1", "dono", false)
	require.NoError(t, err)
	assert.Equal(t, economy2, e.disk(t, "cfgeconomycore.xml"))

	_, paths, err := e.s.Revert(ctx, "chernarus_1", "", res.BatchID, "dono")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"cfgeconomycore.xml", "custom/custom_types.xml"}, paths)
	assert.Equal(t, economy2, e.disk(t, "cfgeconomycore.xml"), "a reversao vira rascunho, nao escreve no disco")
	f, err := e.s.Read(ctx, "chernarus_1", "custom/custom_types.xml")
	require.NoError(t, err)
	assert.True(t, f.Removed, "o arquivo nao existia antes: a reversao o remove")

	_, err = e.s.Publish(ctx, "chernarus_1", "dono", false)
	require.NoError(t, err)
	assert.Equal(t, economyXML, e.disk(t, "cfgeconomycore.xml"))
	assert.Equal(t, "<nao existe>", e.disk(t, "custom/custom_types.xml"), "sem referencia orfa: os dois voltaram juntos")
}

// TestCrashBetweenRenames e o T-32: o daemon morre no meio das trocas.
func TestCrashBetweenRenames(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		crashAt int
		applied bool
	}{
		{"entre a primeira e a segunda troca", 0, false},
		{"depois da ultima troca", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.save(t, "cfgeconomycore.xml", economyXML+"<!-- v2 -->\n")
			e.save(t, "custom/a.xml", "<types/>\n")
			e.save(t, "db/types.xml", edited("60"))
			e.s.faultAfterSwap = func(i int) error {
				if i == tc.crashAt {
					panic("ordd morto")
				}
				return nil
			}
			func() {
				defer func() { _ = recover() }()
				_, _ = e.s.Publish(ctx, "chernarus_1", "dono", false)
			}()
			e.s.faultAfterSwap = nil
			b, err := e.st.R.ListApplyingBatches(ctx)
			require.NoError(t, err)
			require.Len(t, b, 1, "lote ficou em applying")

			require.NoError(t, e.s.Recover(ctx)) // boot do daemon
			b, _ = e.st.R.ListApplyingBatches(ctx)
			assert.Empty(t, b)
			if tc.applied {
				assert.Equal(t, edited("60"), e.disk(t, "db/"+typesFile), "todos os destinos batiam: lote concluido")
				st, _ := e.s.Status(ctx, "chernarus_1")
				assert.Empty(t, st.Files)
			} else {
				assert.Equal(t, economyXML, e.disk(t, "cfgeconomycore.xml"), "troca desfeita a partir de previous_content")
				assert.Equal(t, "<nao existe>", e.disk(t, "custom/a.xml"))
				assert.Equal(t, typesXML, e.disk(t, "db/"+typesFile))
			}
			var tmps []string
			_ = filepath.Walk(e.mission, func(p string, _ os.FileInfo, _ error) error {
				if strings.HasSuffix(p, ".ord.tmp") {
					tmps = append(tmps, p)
				}
				return nil
			})
			assert.Empty(t, tmps, ".ord.tmp orfaos removidos")
			assert.True(t, e.ev.has("content.publish_recovered"))
		})
	}

	// falha comum (sem queda): o proprio publish reverte
	e := newEnv(t)
	e.save(t, "cfgeconomycore.xml", economyXML+"<!-- v2 -->\n")
	e.save(t, "db/types.xml", edited("70"))
	e.s.faultAfterSwap = func(i int) error {
		if i == 1 {
			return errors.New("disco cheio")
		}
		return nil
	}
	_, err := e.s.Publish(ctx, "chernarus_1", "dono", false)
	require.Error(t, err)
	assert.Equal(t, economyXML, e.disk(t, "cfgeconomycore.xml"))
	assert.Equal(t, typesXML, e.disk(t, "db/"+typesFile))
}

// TestRetentionByBatch e o T-34.
func TestRetentionByBatch(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.save(t, "cfgeconomycore.xml", economyXML+"<!-- v2 -->\n")
	e.save(t, "db/types.xml", edited("0"))
	first, err := e.s.Publish(ctx, "chernarus_1", "dono", false)
	require.NoError(t, err)
	var last string
	for i := 1; i <= 60; i++ {
		e.save(t, "db/types.xml", edited(string(rune('a'+i%26))+strings.Repeat("x", i)))
		r, err := e.s.Publish(ctx, "chernarus_1", "dono", false)
		require.NoError(t, err)
		last = r.BatchID
	}
	ids, _ := e.st.R.ListAppliedBatchIDs(ctx, "chernarus_1")
	assert.Len(t, ids, 50)
	revs, _ := e.st.R.ListBatchRevisions(ctx, first.BatchID)
	assert.Empty(t, revs, "o lote inicial saiu inteiro, sem revisoes orfas")
	var orphan int
	require.NoError(t, e.st.Read.QueryRow(`SELECT COUNT(*) FROM content_revisions r LEFT JOIN content_batches b ON b.batch_id = r.batch_id WHERE b.batch_id IS NULL`).Scan(&orphan))
	assert.Zero(t, orphan)
	_, _, err = e.s.Revert(ctx, "chernarus_1", "", last, "dono")
	require.NoError(t, err, "revert --batch de um lote retido funciona")
	_, _, err = e.s.Revert(ctx, "chernarus_1", "", first.BatchID, "dono")
	assert.Error(t, err, "lote removido pela retencao")
}
