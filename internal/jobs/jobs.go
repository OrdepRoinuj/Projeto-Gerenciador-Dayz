// Package jobs executa a fila global do SteamCMD (spec §3.3): uma execucao por vez, urgentes
// (priority = 1) na frente, FIFO dentro da mesma prioridade, nunca interrompendo o job em curso.
package jobs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Fila e estados.
const (
	QueueSteamCMD = "steamcmd"

	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusCompleted = "completed"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

// DefaultMaxBatch e o limite padrao de jobs agrupados numa mesma execucao em lote.
const DefaultMaxBatch = 20

// Handler executa um job. progress recebe 0..100.
type Handler func(ctx context.Context, job dbq.Job, progress func(pct int)) error

// BatchJob representa um job ja iniciado ('running') dentro de um lote.
// Progress atualiza progress_pct (0..100); Finish grava o fim do job imediatamente (idempotente).
type BatchJob struct {
	Job      dbq.Job
	Progress func(pct int)
	Finish   func(err error)
}

// BatchHandler executa um lote contiguo de jobs do mesmo tipo e prioridade.
// Itens nao finalizados via item.Finish ao retornar recebem o erro retornado pelo handler.
type BatchHandler func(ctx context.Context, batch []BatchJob) error

type batchConfig struct {
	maxBatch int
	handler  BatchHandler
}

// Queue e o executor da fila do SteamCMD.
type Queue struct {
	st  *store.Store
	log *slog.Logger
	now func() time.Time

	mu          sync.Mutex
	handlers    map[string]Handler
	batches     map[string]batchConfig
	active      map[string]context.CancelFunc
	activeDone  map[string]chan struct{}
	forceCancel map[string]bool
	wake        chan struct{}
	idle        time.Duration
	paused      atomic.Bool
	draining    atomic.Bool
}

// SetPaused pausa ou retoma o inicio de novos jobs na fila sem cancelar um job ja em execucao.
func (q *Queue) SetPaused(p bool) {
	q.paused.Store(p)
	if !p && !q.draining.Load() {
		select {
		case q.wake <- struct{}{}:
		default:
		}
	}
}

// Paused informa se o inicio de novos jobs esta pausado.
func (q *Queue) Paused() bool { return q.paused.Load() }

// Drain entra em modo de drenagem (PRESHUTDOWN): impede novos jobs de iniciar ou serem enfileirados (C1).
func (q *Queue) Drain() {
	q.draining.Store(true)
	q.paused.Store(true)
}

// Draining informa se a fila entrou em drenagem.
func (q *Queue) Draining() bool { return q.draining.Load() }

// New cria a fila. Registre os handlers antes de Run.
func New(st *store.Store, log *slog.Logger) *Queue {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Queue{st: st, log: log.With("component", "jobs"), now: time.Now,
		handlers: map[string]Handler{}, batches: map[string]batchConfig{},
		active: map[string]context.CancelFunc{}, activeDone: map[string]chan struct{}{}, forceCancel: map[string]bool{},
		wake: make(chan struct{}, 1), idle: 5 * time.Second}
}

// Register associa um tipo de job (deploy, update_server, download_mod) a um handler.
func (q *Queue) Register(jobType string, h Handler) {
	q.mu.Lock()
	q.handlers[jobType] = h
	q.mu.Unlock()
}

// RegisterBatch associa um tipo de job a um handler de lote com limite maximo por execucao.
// Quando apenas 1 job elegivel esta na fila, o caminho unitario (Register) continua sendo usado.
func (q *Queue) RegisterBatch(jobType string, maxBatch int, h BatchHandler) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if h == nil {
		delete(q.batches, jobType)
		return
	}
	if maxBatch < 1 {
		maxBatch = DefaultMaxBatch
	}
	q.batches[jobType] = batchConfig{maxBatch: maxBatch, handler: h}
}

// Enqueue grava um job na fila do SteamCMD e acorda o executor.
type Enqueue struct {
	JobType     string
	InstanceID  string
	Urgent      bool // priority = 1: bloqueia uma instancia ja parada (spec §3.3)
	Payload     any
	RequestedBy string
}

// NewID gera um ULID.
func NewID() string { return ulid.MustNew(ulid.Now(), rand.Reader).String() }

// Add grava o job e devolve o ID.
func (q *Queue) Add(ctx context.Context, e Enqueue) (string, error) {
	if q.draining.Load() {
		return "", cli.Codef(cli.ExitConflict, "jobs: daemon em modo de drenagem (PRESHUTDOWN)")
	}
	payload := []byte("{}")
	if e.Payload != nil {
		b, err := json.Marshal(e.Payload)
		if err != nil {
			return "", fmt.Errorf("jobs: payload: %w", err)
		}
		payload = b
	}
	var inst *string
	if e.InstanceID != "" {
		inst = &e.InstanceID
	}
	prio := int64(0)
	if e.Urgent {
		prio = 1
	}
	id := NewID()
	if _, err := q.st.W.InsertJob(ctx, dbq.InsertJobParams{
		ID: id, Queue: QueueSteamCMD, InstanceID: inst, JobType: e.JobType, Priority: prio,
		PayloadJson: string(payload), RequestedBy: e.RequestedBy, CreatedAt: q.now().UnixMilli(),
	}); err != nil {
		return "", fmt.Errorf("jobs: enfileirando %s: %w", e.JobType, err)
	}
	q.Wake()
	return id, nil
}

// Wake acorda o executor (sem bloquear).
func (q *Queue) Wake() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// Cancel cancela um job ainda na fila. Jobs em execucao nao sao interrompidos (spec §6.3).
func (q *Queue) Cancel(ctx context.Context, id string) error {
	n, err := q.st.W.CancelQueuedJob(ctx, dbq.CancelQueuedJobParams{FinishedAt: ptr(q.now().UnixMilli()), ID: id})
	if err != nil {
		return err
	}
	if n == 0 {
		j, err := q.st.R.GetJob(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return cli.Codef(cli.ExitUsage, "job %s nao existe", id)
		}
		if err != nil {
			return err
		}
		return cli.Codef(cli.ExitPrecondition, "job %s esta %s; so jobs 'queued' podem ser cancelados", id, j.Status)
	}
	return nil
}

// ForceCancel cancela um job tanto 'queued' quanto 'running' (usado no timeout de apply_update, C10).
func (q *Queue) ForceCancel(ctx context.Context, id string) error {
	n, err := q.st.W.CancelQueuedJob(context.WithoutCancel(ctx), dbq.CancelQueuedJobParams{FinishedAt: ptr(q.now().UnixMilli()), ID: id})
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	q.mu.Lock()
	cancelFn := q.active[id]
	doneCh := q.activeDone[id]
	if cancelFn != nil {
		q.forceCancel[id] = true
	}
	q.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
		if doneCh != nil {
			select {
			case <-doneCh:
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
			}
		}
	}
	return nil
}

// Run executa jobs ate ctx acabar. Ao sair, um job em curso recebe o cancelamento do contexto;
// os que ficarem em 'running' sao marcados 'failed' (daemon_restart) na proxima reconciliacao.
func (q *Queue) Run(ctx context.Context) {
	for {
		if !q.paused.Load() && !q.draining.Load() {
			j, err := q.st.R.NextQueuedJob(ctx, QueueSteamCMD)
			switch {
			case err == nil:
				q.dispatch(ctx, j)
				continue
			case errors.Is(err, sql.ErrNoRows):
			case ctx.Err() != nil:
				return
			default:
				q.log.Error("lendo a fila", "err", err)
			}
		}
		t := time.NewTimer(q.idle)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-q.wake:
			t.Stop()
		case <-t.C:
		}
	}
}

func (q *Queue) dispatch(ctx context.Context, head dbq.Job) {
	q.mu.Lock()
	bc, hasBatch := q.batches[head.JobType]
	q.mu.Unlock()
	if !hasBatch || bc.maxBatch <= 1 {
		q.runOne(ctx, head)
		return
	}
	rows, err := q.st.R.ListQueuedJobs(ctx, dbq.ListQueuedJobsParams{Queue: QueueSteamCMD, Limit: int64(bc.maxBatch)})
	if err != nil {
		if ctx.Err() == nil {
			q.log.Error("lendo lote da fila", "err", err)
		}
		q.runOne(ctx, head)
		return
	}
	if len(rows) == 0 {
		return
	}
	first := rows[0]
	// Reconfirma que o novo head ainda pertence ao mesmo tipo com batch handler (um job urgente
	// pode ter entrado entre NextQueuedJob e ListQueuedJobs).
	if first.JobType != head.JobType {
		q.runOne(ctx, first)
		return
	}
	candidates := selectBatchCandidates(rows, bc.maxBatch)
	if len(candidates) <= 1 {
		q.runOne(ctx, first)
		return
	}
	q.runBatch(ctx, candidates, bc.handler)
}

// selectBatchCandidates agrupa a partir de rows[0] apenas jobs contiguos com a mesma prioridade,
// mesmo tipo e workshop_id distinto (nunca fura fila nem atravessa deploy/update_server anteriores).
func selectBatchCandidates(rows []dbq.Job, maxBatch int) []dbq.Job {
	if len(rows) == 0 {
		return nil
	}
	head := rows[0]
	out := make([]dbq.Job, 0, min(len(rows), maxBatch))
	out = append(out, head)
	seenWorkshop := map[string]bool{}
	if wid := extractWorkshopID(head.PayloadJson); wid != "" {
		seenWorkshop[wid] = true
	}
	for _, r := range rows[1:] {
		if len(out) >= maxBatch {
			break
		}
		if r.Priority != head.Priority || r.JobType != head.JobType {
			break
		}
		if wid := extractWorkshopID(r.PayloadJson); wid != "" {
			if seenWorkshop[wid] {
				break
			}
			seenWorkshop[wid] = true
		}
		out = append(out, r)
	}
	return out
}

func extractWorkshopID(payloadJSON string) string {
	var pl struct {
		WorkshopID string `json:"workshop_id"`
	}
	if err := json.Unmarshal([]byte(payloadJSON), &pl); err != nil {
		return ""
	}
	return pl.WorkshopID
}

func (q *Queue) makeProgress(ctx context.Context, jobID string) func(int) {
	var last atomic.Int64
	last.Store(-1)
	return func(pct int) {
		p := int64(max(0, min(pct, 100)))
		if last.Swap(p) == p {
			return
		}
		_ = q.st.W.SetJobProgress(context.WithoutCancel(ctx), dbq.SetJobProgressParams{ProgressPct: &p, ID: jobID})
	}
}

func (q *Queue) finishJob(ctx context.Context, j dbq.Job, runErr error) {
	log := q.log.With("job", j.ID, "type", j.JobType)
	if j.InstanceID != nil {
		log = log.With("instance", *j.InstanceID)
	}
	status, msg := StatusCompleted, (*string)(nil)
	if runErr != nil {
		status = StatusFailed
		m := runErr.Error()
		var se *steamcmd.Error
		if errors.As(runErr, &se) && se.Code == steamcmd.FailSteamGuard {
			m = steamcmd.FailSteamGuard // a CLI reconhece e orienta "ord steam auth" (spec §5.1)
		}
		msg = &m
		log.Error("job falhou", "err", runErr)
	} else {
		log.Info("job concluido")
	}
	if ctx.Err() != nil && runErr != nil {
		return // daemon parando: fica 'running' e a reconciliacao marca daemon_restart
	}
	if err := q.st.W.FinishJob(context.WithoutCancel(ctx), dbq.FinishJobParams{Status: status, ErrorMessage: msg,
		FinishedAt: ptr(q.now().UnixMilli()), ID: j.ID}); err != nil {
		log.Error("gravando fim do job", "err", err)
	}
}

func (q *Queue) runOne(ctx context.Context, j dbq.Job) {
	n, err := q.st.W.StartJob(ctx, dbq.StartJobParams{StartedAt: ptr(q.now().UnixMilli()), ID: j.ID})
	if err != nil || n == 0 {
		return // cancelado entre a leitura e o inicio
	}
	// Re-le o job apos claim para capturar eventual promocao de payload (ex.: repair=true).
	if fresh, gerr := q.st.R.GetJob(ctx, j.ID); gerr == nil {
		j = fresh
	}
	jctx, jcancel := context.WithCancel(ctx)
	doneCh := make(chan struct{})
	q.mu.Lock()
	h := q.handlers[j.JobType]
	q.active[j.ID] = jcancel
	q.activeDone[j.ID] = doneCh
	q.mu.Unlock()
	defer func() {
		jcancel()
		q.mu.Lock()
		delete(q.active, j.ID)
		delete(q.activeDone, j.ID)
		delete(q.forceCancel, j.ID)
		q.mu.Unlock()
		close(doneCh)
	}()
	log := q.log.With("job", j.ID, "type", j.JobType)
	if j.InstanceID != nil {
		log = log.With("instance", *j.InstanceID)
	}
	log.Info("job iniciado")

	progress := q.makeProgress(jctx, j.ID)

	var runErr error
	if h == nil {
		runErr = fmt.Errorf("nenhum handler para o tipo %s", j.JobType)
	} else {
		runErr = safeRun(jctx, h, j, progress)
	}
	q.mu.Lock()
	forced := q.forceCancel[j.ID]
	q.mu.Unlock()
	if forced {
		msg := "cancelado por timeout"
		_ = q.st.W.FinishJob(context.WithoutCancel(ctx), dbq.FinishJobParams{
			Status: StatusCancelled, ErrorMessage: &msg, FinishedAt: ptr(q.now().UnixMilli()), ID: j.ID,
		})
		return
	}
	q.finishJob(ctx, j, runErr)
}

func (q *Queue) runBatch(ctx context.Context, candidates []dbq.Job, h BatchHandler) {
	claimed := make([]BatchJob, 0, len(candidates))
	for _, c := range candidates {
		n, err := q.st.W.StartJob(ctx, dbq.StartJobParams{StartedAt: ptr(q.now().UnixMilli()), ID: c.ID})
		if err != nil || n == 0 {
			continue // cancelado entre a leitura e o claim
		}
		// Re-le apos StartJob para capturar eventual promocao de payload (ex.: repair=true).
		job := c
		if fresh, gerr := q.st.R.GetJob(ctx, c.ID); gerr == nil {
			job = fresh
		}
		log := q.log.With("job", job.ID, "type", job.JobType)
		if job.InstanceID != nil {
			log = log.With("instance", *job.InstanceID)
		}
		log.Info("job iniciado (lote)", "batch_candidates", len(candidates))

		var once sync.Once
		captured := job
		claimed = append(claimed, BatchJob{
			Job:      captured,
			Progress: q.makeProgress(ctx, captured.ID),
			Finish: func(runErr error) {
				once.Do(func() {
					q.finishJob(ctx, captured, runErr)
				})
			},
		})
	}
	if len(claimed) == 0 {
		return
	}
	batchErr := safeRunBatch(ctx, h, claimed)
	for _, item := range claimed {
		item.Finish(batchErr)
	}
}

func safeRun(ctx context.Context, h Handler, j dbq.Job, progress func(int)) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panico no job: %v", p)
		}
	}()
	return h(ctx, j, progress)
}

func safeRunBatch(ctx context.Context, h BatchHandler, batch []BatchJob) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panico no lote de jobs: %v", p)
		}
	}()
	return h(ctx, batch)
}

func ptr[T any](v T) *T { return &v }

// Terminal informa se o status e final.
func Terminal(status string) bool {
	return status == StatusCompleted || status == StatusFailed || status == StatusCancelled
}

// QueueInstance e a fila das operacoes de ciclo de vida (restart, apply_update...). Elas rodam
// direto no chamador, serializadas pela trava da instancia no supervisor; o registro em jobs serve
// para historico e para a reconciliacao marcar como daemon_restart o que ficou pela metade.
const QueueInstance = "instance"

// BeginInstanceJob cria e inicia um job na fila 'instance' (C2) e devolve o ID e a funcao de finalizacao.
func (q *Queue) BeginInstanceJob(ctx context.Context, jobType, instanceID, requestedBy string, payload any) (string, func(runErr error), error) {
	if q.draining.Load() {
		return "", nil, cli.Codef(cli.ExitConflict, "jobs: daemon em modo de drenagem (PRESHUTDOWN)")
	}
	b, _ := json.Marshal(payload)
	if payload == nil {
		b = []byte("{}")
	}
	id := NewID()
	now := q.now().UnixMilli()
	if _, err := q.st.W.InsertJob(ctx, dbq.InsertJobParams{ID: id, Queue: QueueInstance, InstanceID: &instanceID, JobType: jobType,
		PayloadJson: string(b), RequestedBy: requestedBy, CreatedAt: now}); err != nil {
		return "", nil, fmt.Errorf("jobs: registrando %s: %w", jobType, err)
	}
	_, _ = q.st.W.StartJob(ctx, dbq.StartJobParams{StartedAt: ptr(now), ID: id})
	var once sync.Once
	finish := func(runErr error) {
		once.Do(func() {
			status, msg := StatusCompleted, (*string)(nil)
			if runErr != nil {
				status = StatusFailed
				m := runErr.Error()
				msg = &m
			}
			if ctx.Err() != nil && runErr != nil {
				return // daemon parando: a reconciliacao marca daemon_restart
			}
			_ = q.st.W.FinishJob(context.WithoutCancel(ctx), dbq.FinishJobParams{Status: status, ErrorMessage: msg, FinishedAt: ptr(q.now().UnixMilli()), ID: id})
		})
	}
	return id, finish, nil
}

// Track registra fn como um job da fila de instancia (running -> completed/failed).
func (q *Queue) Track(ctx context.Context, jobType, instanceID, requestedBy string, payload any, fn func(ctx context.Context) error) error {
	_, finish, err := q.BeginInstanceJob(ctx, jobType, instanceID, requestedBy, payload)
	if err != nil {
		return err
	}
	runErr := fn(ctx)
	finish(runErr)
	return runErr
}
