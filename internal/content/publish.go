package content

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/diff"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Lifecycle e o que a publicacao usa do supervisor.
type Lifecycle interface {
	// WithStopped roda fn com a trava da instancia, exigindo instancia parada.
	WithStopped(ctx context.Context, id string, fn func(inst dbq.Instance) error) error
	// RestartBefore reinicia com os avisos da instancia e roda before com ela parada, antes do boot.
	RestartBefore(ctx context.Context, id, reason string, before func(ctx context.Context) error) error
}

// Erros da publicacao.
var (
	ErrConflict   = errors.New("content: arquivo alterado em disco depois que a edicao comecou")
	ErrEmptyDraft = errors.New("content: o rascunho esta vazio")
	ErrInvalid    = errors.New("content: o rascunho tem erros de validacao")
)

// ProblemTarget descreve a tela e a posicao/filtro alvo para deep-link a partir do Validador.
type ProblemTarget struct {
	Screen string            `json:"screen"`           // types, definitions, economy-core, events, attachments, presets, globals, weather, gameplay, configs, map, territories
	Label  string            `json:"label"`            // rotulo legivel da aba de destino
	Params map[string]string `json:"params,omitempty"` // parametros de query para focar/filtrar o item ou secao
}

// Problem e um problema de validacao (spec §13.5).
type Problem struct {
	Rule        string         `json:"rule"`
	Path        string         `json:"path"`
	Line        int            `json:"line,omitempty"`
	Severity    string         `json:"severity"` // error, warning
	Message     string         `json:"message"`
	Fingerprint string         `json:"fingerprint,omitempty"`
	ItemKey     string         `json:"item_key,omitempty"`
	DeferGroup  string         `json:"defer_group,omitempty"`
	Deferred    bool           `json:"deferred,omitempty"`
	DeferredBy  string         `json:"deferred_by,omitempty"`
	DeferredAt  int64          `json:"deferred_at,omitempty"`
	DeferReason string         `json:"defer_reason,omitempty"`
	Fix         *Fix           `json:"fix,omitempty"`    // correcao automatica proposta (so altera o rascunho)
	Remove      *Fix           `json:"remove,omitempty"` // remocao segura do item/elemento no rascunho (quando aplicavel)
	Target      *ProblemTarget `json:"target,omitempty"` // metadados estruturados de deep-link na UI
}

// PublishResult descreve uma publicacao.
type PublishResult struct {
	BatchID        string    `json:"batch_id,omitempty"`
	Files          []string  `json:"files"`
	Pending        bool      `json:"pending"`   // instancia rodando: aplica no proximo boot
	Restarted      bool      `json:"restarted"` // publicado com restart
	Conflicts      []string  `json:"conflicts,omitempty"`
	Problems       []Problem `json:"problems,omitempty"`
	DeferredErrors int       `json:"deferred_errors,omitempty"` // erros marcados como pendentes ignorados na publicacao
}

func gz(b []byte) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(b)
	_ = w.Close()
	return buf.Bytes()
}

func gunzip(b []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	return io.ReadAll(r)
}

func (s *Service) event(id, action string, meta map[string]any) {
	if s.OnEvent != nil {
		s.OnEvent(id, action, meta)
	}
}

// diskPath devolve o caminho do arquivo com a grafia real de cada segmento que ja existe em disco
// (no Windows a chave do rascunho fica em minusculas; o nome original do arquivo e preservado).
func diskPath(mission, rel string) (string, error) {
	if _, err := Resolve(mission, rel); err != nil {
		return "", err
	}
	dir := mission
	for _, seg := range strings.Split(rel, "/") {
		name := seg
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if strings.EqualFold(e.Name(), seg) {
					name = e.Name()
					break
				}
			}
		}
		dir = filepath.Join(dir, name)
	}
	return dir, nil
}

func readIfExists(p string) ([]byte, bool, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return b, err == nil, err
}

func countErrors(ps []Problem) (blocking, deferred int) {
	for _, p := range ps {
		if p.Severity != "error" {
			continue
		}
		if p.Deferred && p.Rule != RuleSyntax {
			deferred++
			continue
		}
		blocking++
	}
	return blocking, deferred
}

func running(status string) bool {
	switch status {
	case "stopped", "crashed", "crash_loop":
		return false
	}
	return true
}

// Publish publica o rascunho (spec 13.3). Instancia parada: aplica ja. Rodando: sem restart fica
// pending_publish (aplicado no proximo boot); com restart, confere conflitos antes de parar e
// aplica com a instancia parada, antes de subir de novo.
func (s *Service) Publish(ctx context.Context, id, by string, restart bool) (PublishResult, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return PublishResult{}, err
	}
	defer leave()

	inst, err := s.instance(ctx, id)
	if err != nil {
		return PublishResult{}, err
	}
	files, err := s.Store.R.ListDraftFilesFull(ctx, id)
	if err != nil {
		return PublishResult{}, err
	}
	if len(files) == 0 {
		return PublishResult{}, cli.WithCode(cli.ExitUsage, ErrEmptyDraft)
	}
	res := PublishResult{}
	for _, f := range files {
		if _, err := CleanRelPath(f.RelPath); err != nil {
			return PublishResult{}, err
		}
		res.Files = append(res.Files, f.RelPath)
	}
	probs, err := s.Validate(ctx, id)
	if err != nil {
		return PublishResult{}, err
	}
	res.Problems = probs
	blocking, deferred := countErrors(probs)
	res.DeferredErrors = deferred
	if blocking > 0 {
		return res, cli.WithCode(cli.ExitPrecondition, ErrInvalid)
	}
	if s.Life == nil {
		return res, cli.Codef(cli.ExitError, "content: supervisor nao configurado")
	}
	if running(inst.Status) {
		if !restart {
			if err := s.Store.W.SetDraftStatus(ctx, dbq.SetDraftStatusParams{Status: "pending_publish", UpdatedAt: s.now().UnixMilli(), InstanceID: id}); err != nil {
				return res, err
			}
			res.Pending = true
			return res, nil
		}
		// pre-verificacao antes de derrubar a instancia: conflito falha rapido, sem downtime
		if c := s.conflicts(inst, files); len(c) > 0 {
			res.Conflicts = c
			_ = s.markConflict(ctx, id, c)
			return res, cli.WithCode(cli.ExitConflict, fmt.Errorf("%w: %s", ErrConflict, strings.Join(c, ", ")))
		}
		var batch string
		err := s.Life.RestartBefore(ctx, id, "publicacao de conteudo", func(ctx context.Context) error {
			b, _, err := s.apply(ctx, inst, by, "restart", true)
			batch = b
			return err
		})
		res.BatchID, res.Restarted = batch, true
		return res, err
	}
	err = s.Life.WithStopped(ctx, id, func(inst dbq.Instance) error {
		b, c, err := s.apply(ctx, inst, by, "manual", false)
		res.BatchID, res.Conflicts = b, c
		return err
	})
	return res, err
}

// conflicts lista os arquivos cujo disco nao bate mais com o base_sha256 do rascunho.
func (s *Service) conflicts(inst dbq.Instance, files []dbq.ContentDraftFile) []string {
	mission := MissionDir(inst)
	var out []string
	for _, f := range files {
		p, err := diskPath(mission, f.RelPath)
		if err != nil {
			out = append(out, f.RelPath)
			continue
		}
		disk, exists, err := readIfExists(p)
		if err != nil {
			out = append(out, f.RelPath)
			continue
		}
		var cur *string
		if exists {
			cur = ptr(sha(disk))
		}
		if !sameSHA(f.BaseSha256, cur) {
			out = append(out, f.RelPath)
		}
	}
	return out
}

func (s *Service) markConflict(ctx context.Context, id string, paths []string) error {
	s.event(id, "content.publish_conflict", map[string]any{"paths": paths})
	return s.Store.W.SetDraftStatus(ctx, dbq.SetDraftStatusParams{Status: "conflict", UpdatedAt: s.now().UnixMilli(), InstanceID: id})
}

// ApplyPending e chamado pelo supervisor antes de cada boot (spec 13.3, passo 2): um rascunho
// pending_publish e aplicado agora. Conflito ou falha nunca impedem o boot: o rascunho vira
// conflict, sai um alerta e o servidor sobe com os arquivos do disco.
func (s *Service) ApplyPending(ctx context.Context, inst dbq.Instance) {
	leave, err := s.enterMutation(inst.ID)
	if err != nil {
		s.event(inst.ID, "content.publish_failed", map[string]any{"error": err.Error()})
		return
	}
	defer leave()

	d, err := s.Store.R.GetDraft(ctx, inst.ID)
	if err != nil || d.Status != "pending_publish" {
		return
	}
	if _, _, err := s.apply(ctx, inst, "ordd", "boot", true); err != nil {
		s.event(inst.ID, "content.publish_failed", map[string]any{"error": err.Error()})
	}
}

// apply escreve o rascunho em disco com diario (spec 13.3, passo 4). auto=true (boot, restart):
// conflito marca o rascunho e devolve sem erro. Devolve o batch_id e os conflitos.
func (s *Service) apply(ctx context.Context, inst dbq.Instance, by, trigger string, auto bool) (string, []string, error) {
	id := inst.ID
	files, err := s.Store.R.ListDraftFilesFull(ctx, id)
	if err != nil || len(files) == 0 {
		return "", nil, err
	}
	if c := s.conflicts(inst, files); len(c) > 0 {
		_ = s.markConflict(ctx, id, c)
		if auto {
			return "", c, nil
		}
		return "", c, cli.WithCode(cli.ExitConflict, fmt.Errorf("%w: %s", ErrConflict, strings.Join(c, ", ")))
	}
	mission := MissionDir(inst)
	type item struct {
		f        dbq.ContentDraftFile
		target   string
		tmp      string
		previous []byte // conteudo anterior (sem gzip); nil = nao existia
		existed  bool
	}
	items := make([]item, 0, len(files))
	for _, f := range files {
		p, err := diskPath(mission, f.RelPath)
		if err != nil {
			return "", nil, err
		}
		prev, existed, err := readIfExists(p)
		if err != nil {
			return "", nil, err
		}
		items = append(items, item{f: f, target: p, tmp: p + ".ord.tmp", previous: prev, existed: existed})
	}
	batch := ulid.Make().String()
	now := s.now().UnixMilli()

	// 1. diario: a intencao fica no banco antes de qualquer arquivo real mudar
	err = s.Store.InTx(ctx, func(q *dbq.Queries) error {
		if err := q.InsertBatch(ctx, dbq.InsertBatchParams{BatchID: batch, InstanceID: id, Trigger: trigger, FileCount: int64(len(items)), PublishedBy: by, CreatedAt: now}); err != nil {
			return err
		}
		for _, it := range items {
			var prev []byte
			if it.existed {
				prev = gz(it.previous)
			}
			var pub *string
			if it.f.NewContent != nil {
				pub = ptr(sha(it.f.NewContent))
			}
			if err := q.InsertRevision2(ctx, dbq.InsertRevision2Params{ID: ulid.Make().String(), BatchID: batch, InstanceID: id, RelPath: it.f.RelPath,
				PreviousContent: prev, PublishedSha256: pub, PublishedBy: by, PublishedAt: now}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", nil, fmt.Errorf("content: diario da publicacao: %w", err)
	}
	finish := func(status string) {
		_ = s.Store.W.FinishBatch(context.WithoutCancel(ctx), dbq.FinishBatchParams{Status: status, FinishedAt: ptrI(s.now().UnixMilli()), BatchID: batch})
	}
	cleanup := func() {
		for _, it := range items {
			_ = os.Remove(it.tmp)
		}
	}

	// 2. preparo: todos os .ord.tmp com fsync antes de tocar qualquer arquivo real
	for _, it := range items {
		if it.f.NewContent == nil {
			continue
		}
		if err := writeSync(it.tmp, it.f.NewContent); err != nil {
			cleanup()
			finish("rolled_back")
			return batch, nil, fmt.Errorf("content: preparando %s: %w", it.f.RelPath, err)
		}
	}

	// 3. troca; erro no meio restaura o que ja foi trocado
	for i, it := range items {
		var err error
		switch {
		case it.f.NewContent != nil:
			err = replaceFile(it.tmp, it.target)
		case it.existed:
			err = os.Remove(it.target)
		}
		if err == nil && s.faultAfterSwap != nil {
			err = s.faultAfterSwap(i)
		}
		if err != nil {
			for _, done := range items[:i+1] {
				_ = restore(done.target, done.previous, done.existed)
			}
			cleanup()
			finish("rolled_back")
			return batch, nil, fmt.Errorf("content: trocando %s (lote revertido): %w", it.f.RelPath, err)
		}
	}

	// 4. conclusao
	d, _ := s.Store.R.GetDraft(ctx, id)
	err = s.Store.InTx(context.WithoutCancel(ctx), func(q *dbq.Queries) error {
		if err := q.FinishBatch(ctx, dbq.FinishBatchParams{Status: "applied", FinishedAt: ptrI(s.now().UnixMilli()), BatchID: batch}); err != nil {
			return err
		}
		return q.DeleteDraft(ctx, id)
	})
	if err != nil {
		return batch, nil, err
	}
	if d.EnableGameplayFile == 1 && s.EnableGameplay != nil {
		if err := s.EnableGameplay(context.WithoutCancel(ctx), id, by); err != nil {
			s.event(id, "content.gameplay_enable_failed", map[string]any{"error": err.Error()})
		}
	}
	paths := make([]string, 0, len(items))
	for _, it := range items {
		paths = append(paths, it.f.RelPath)
	}
	if trigger == "boot" {
		s.event(id, "content.publish", map[string]any{"batch_id": batch, "files": paths, "trigger": trigger})
	}
	s.prune(context.WithoutCancel(ctx), id)
	return batch, nil, nil
}

func ptrI(v int64) *int64 { return &v }

func unified(a, b, x, y string) string { return diff.Unified(a, b, x, y, 3) }

func writeSync(p string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// restore devolve um arquivo ao conteudo anterior (ou o apaga, se nao existia).
func restore(target string, previous []byte, existed bool) error {
	if !existed {
		err := os.Remove(target)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	tmp := target + ".ord.tmp"
	if err := writeSync(tmp, previous); err != nil {
		return err
	}
	return replaceFile(tmp, target)
}

// Recover resolve, no boot do daemon, os lotes que ficaram em applying (spec 13.3, passo 5):
// todos os destinos com o hash publicado -> lote concluido; senao restaura os arquivos trocados
// e o lote vira rolled_back. Depois remove .ord.tmp orfaos das missoes.
func (s *Service) Recover(ctx context.Context) error {
	batches, err := s.Store.R.ListApplyingBatches(ctx)
	if err != nil {
		return err
	}
	for _, b := range batches {
		inst, err := s.Store.R.GetInstance(ctx, b.InstanceID)
		if err != nil {
			continue
		}
		revs, err := s.Store.R.ListBatchRevisions(ctx, b.BatchID)
		if err != nil {
			return err
		}
		mission := MissionDir(inst)
		all := true
		for _, r := range revs {
			p, err := diskPath(mission, r.RelPath)
			if err != nil {
				all = false
				break
			}
			disk, exists, _ := readIfExists(p)
			var cur *string
			if exists {
				cur = ptr(sha(disk))
			}
			if !sameSHA(r.PublishedSha256, cur) {
				all = false
				break
			}
		}
		now := ptrI(s.now().UnixMilli())
		if all {
			err = s.Store.InTx(ctx, func(q *dbq.Queries) error {
				if err := q.FinishBatch(ctx, dbq.FinishBatchParams{Status: "applied", FinishedAt: now, BatchID: b.BatchID}); err != nil {
					return err
				}
				return q.DeleteDraft(ctx, b.InstanceID)
			})
			if err != nil {
				return err
			}
			s.event(b.InstanceID, "content.publish_recovered", map[string]any{"batch_id": b.BatchID, "result": "applied"})
			continue
		}
		for _, r := range revs {
			p, err := diskPath(mission, r.RelPath)
			if err != nil {
				continue
			}
			var prev []byte
			existed := r.PreviousContent != nil
			if existed {
				if prev, err = gunzip(r.PreviousContent); err != nil {
					return fmt.Errorf("content: revisao %s corrompida: %w", r.ID, err)
				}
			}
			if err := restore(p, prev, existed); err != nil {
				return fmt.Errorf("content: restaurando %s: %w", r.RelPath, err)
			}
		}
		if err := s.Store.W.FinishBatch(ctx, dbq.FinishBatchParams{Status: "rolled_back", FinishedAt: now, BatchID: b.BatchID}); err != nil {
			return err
		}
		s.event(b.InstanceID, "content.publish_recovered", map[string]any{"batch_id": b.BatchID, "result": "rolled_back"})
	}
	insts, err := s.Store.R.ListInstances(ctx)
	if err != nil {
		return err
	}
	for _, inst := range insts {
		removeOrphanTmps(MissionDir(inst))
	}
	return nil
}

// removeOrphanTmps apaga os .ord.tmp que sobraram de uma publicacao interrompida. Usa os.Root:
// as operacoes ficam presas a pasta da missao, sem seguir links para fora dela.
func removeOrphanTmps(mission string) {
	root, err := os.OpenRoot(mission)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	var tmps []string
	_ = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".ord.tmp") {
			tmps = append(tmps, p)
		}
		return nil
	})
	for _, p := range tmps {
		_ = root.Remove(p)
	}
}

// prune aplica a retencao por lote (spec 13.3): mantem os ultimos ORD_CONTENT_HISTORY_MAX lotes
// applied, removendo sempre lotes inteiros; rolled_back saem depois de 7 dias.
func (s *Service) prune(ctx context.Context, id string) {
	keep := s.Cfg.ContentHistoryMax
	if keep <= 0 {
		keep = 50
	}
	ids, err := s.Store.R.ListAppliedBatchIDs(ctx, id)
	if err != nil {
		return
	}
	old, _ := s.Store.R.ListOldRolledBack(ctx, s.now().Add(-7*24*time.Hour).UnixMilli())
	var drop []string
	if len(ids) > keep {
		drop = append(drop, ids[keep:]...)
	}
	drop = append(drop, old...)
	for _, b := range drop {
		_ = s.Store.InTx(ctx, func(q *dbq.Queries) error {
			if err := q.DeleteBatchRevisions(ctx, b); err != nil {
				return err
			}
			return q.DeleteBatch(ctx, b)
		})
	}
}

// Revision e uma linha do historico.
type Revision struct {
	ID          string  `json:"id"`
	BatchID     string  `json:"batch_id"`
	Path        string  `json:"path"`
	Removed     bool    `json:"removed"`
	PublishedBy string  `json:"published_by"`
	PublishedAt int64   `json:"published_at"`
	Status      string  `json:"status"`
	Trigger     string  `json:"trigger"`
	SHA256      *string `json:"published_sha256"`
}

// History lista as publicacoes (de um arquivo, se rel nao for vazio).
func (s *Service) History(ctx context.Context, id, rel string) ([]Revision, error) {
	if rel != "" {
		k, err := CleanRelPath(rel)
		if err != nil {
			return nil, err
		}
		rel = k
	}
	rows, err := s.Store.R.ListContentHistory(ctx, dbq.ListContentHistoryParams{InstanceID: id, RelPath: rel})
	if err != nil {
		return nil, err
	}
	out := make([]Revision, 0, len(rows))
	for _, r := range rows {
		out = append(out, Revision{ID: r.ID, BatchID: r.BatchID, Path: r.RelPath, Removed: r.PublishedSha256 == nil, PublishedBy: r.PublishedBy,
			PublishedAt: r.PublishedAt, Status: r.Status, Trigger: r.Trigger, SHA256: r.PublishedSha256})
	}
	return out, nil
}

// Revert cria um rascunho com o conteudo anterior a uma revisao (ou a todo um lote, de forma
// atomica). O rascunho passa pelo mesmo ciclo de validacao e publicacao (spec 13.3).
func (s *Service) Revert(ctx context.Context, id, revisionID, batchID, by string) (int64, []string, error) {
	leave, err := s.enterMutation(id)
	if err != nil {
		return 0, nil, err
	}
	defer leave()

	inst, err := s.instance(ctx, id)
	if err != nil {
		return 0, nil, err
	}
	var revs []dbq.ContentRevision
	switch {
	case batchID != "":
		if _, err := s.Store.R.GetBatch(ctx, dbq.GetBatchParams{BatchID: batchID, InstanceID: id}); err != nil {
			return 0, nil, cli.Codef(cli.ExitUsage, "lote %s nao existe nesta instancia", batchID)
		}
		if revs, err = s.Store.R.ListBatchRevisions(ctx, batchID); err != nil {
			return 0, nil, err
		}
	case revisionID != "":
		r, err := s.Store.R.GetRevision2(ctx, dbq.GetRevision2Params{ID: revisionID, InstanceID: id})
		if err != nil {
			return 0, nil, cli.Codef(cli.ExitUsage, "revisao %s nao existe nesta instancia", revisionID)
		}
		revs = []dbq.ContentRevision{r}
	default:
		return 0, nil, cli.Codef(cli.ExitUsage, "informe uma revisao ou --batch")
	}
	mission := MissionDir(inst)
	type change struct {
		rel         string
		content     []byte // nil = remover
		base        *string
		baseContent []byte
	}
	changes := make([]change, 0, len(revs))
	for _, r := range revs {
		var prev []byte
		if r.PreviousContent != nil {
			if prev, err = gunzip(r.PreviousContent); err != nil {
				return 0, nil, err
			}
		}
		p, err := diskPath(mission, r.RelPath)
		if err != nil {
			return 0, nil, err
		}
		disk, exists, err := readIfExists(p)
		if err != nil {
			return 0, nil, err
		}
		c := change{rel: r.RelPath, content: prev}
		if exists {
			c.base, c.baseContent = ptr(sha(disk)), gz(disk)
		}
		changes = append(changes, c)
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].rel < changes[j].rel })
	var rev int64
	err = s.Store.InTx(ctx, func(q *dbq.Queries) error {
		now := s.now().UnixMilli()
		if err := q.EnsureDraft(ctx, dbq.EnsureDraftParams{InstanceID: id, UpdatedAt: now}); err != nil {
			return err
		}
		d, err := q.GetDraft(ctx, id)
		if err != nil {
			return err
		}
		if _, err := q.BumpDraft(ctx, dbq.BumpDraftParams{UpdatedBy: &by, UpdatedAt: now, InstanceID: id, DraftRev: d.DraftRev}); err != nil {
			return err
		}
		for _, c := range changes {
			if _, err := q.DeleteDraftFile(ctx, dbq.DeleteDraftFileParams{InstanceID: id, RelPath: c.rel}); err != nil {
				return err
			}
			if err := q.UpsertDraftFile(ctx, dbq.UpsertDraftFileParams{InstanceID: id, RelPath: c.rel, BaseSha256: c.base, BaseContent: c.baseContent,
				NewContent: c.content, UpdatedBy: by, UpdatedAt: now}); err != nil {
				return err
			}
		}
		rev = d.DraftRev + 1
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	paths := make([]string, 0, len(changes))
	for _, c := range changes {
		paths = append(paths, c.rel)
	}
	return rev, paths, nil
}

// ThreeWay e o diff de tres vias de um arquivo do rascunho (spec 13.3).
type ThreeWay struct {
	Path        string `json:"path"`
	Base        string `json:"base"`  // disco quando a edicao comecou
	Disk        string `json:"disk"`  // disco agora
	Draft       string `json:"draft"` // rascunho
	BaseToDisk  string `json:"base_to_disk"`
	DiskToDraft string `json:"disk_to_draft"`
	Conflict    bool   `json:"conflict"`
}

// Diff monta o diff de tres vias.
func (s *Service) Diff(ctx context.Context, id, rel string) (ThreeWay, error) {
	key, err := CleanRelPath(rel)
	if err != nil {
		return ThreeWay{}, err
	}
	inst, err := s.instance(ctx, id)
	if err != nil {
		return ThreeWay{}, err
	}
	df, err := s.Store.R.GetDraftFile(ctx, dbq.GetDraftFileParams{InstanceID: id, RelPath: key})
	if errors.Is(err, sql.ErrNoRows) {
		return ThreeWay{}, cli.Codef(cli.ExitUsage, "%s nao esta no rascunho", rel)
	}
	if err != nil {
		return ThreeWay{}, err
	}
	p, err := diskPath(MissionDir(inst), key)
	if err != nil {
		return ThreeWay{}, err
	}
	disk, exists, err := readIfExists(p)
	if err != nil {
		return ThreeWay{}, err
	}
	var base []byte
	if df.BaseContent != nil {
		if base, err = gunzip(df.BaseContent); err != nil {
			return ThreeWay{}, err
		}
	}
	var cur *string
	if exists {
		cur = ptr(sha(disk))
	}
	tw := ThreeWay{Path: key, Base: string(base), Disk: string(disk), Draft: string(df.NewContent), Conflict: !sameSHA(df.BaseSha256, cur)}
	tw.BaseToDisk = unified("base/"+key, "disco/"+key, tw.Base, tw.Disk)
	tw.DiskToDraft = unified("disco/"+key, "rascunho/"+key, tw.Disk, tw.Draft)
	return tw, nil
}
