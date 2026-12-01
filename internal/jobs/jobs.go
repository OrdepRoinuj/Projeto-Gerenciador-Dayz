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

// Handler executa um job. progress recebe 0..100.
type Handler func(ctx context.Context, job dbq.Job, progress func(pct int)) error

// Queue e o executor da fila do SteamCMD.
type Queue struct {
	st  *store.Store
	log *slog.Logger
	now func() time.Time

	mu       sync.Mutex
	handlers map[string]Handler
	wake     chan struct{}
	idle     time.Duration
	paused   atomic.Bool
}

// SetPaused pausa ou retoma o inicio de novos jobs na fila sem cancelar um job ja em execucao.
func (q *Queue) SetPaused(p bool) {
	q.paused.Store(p)
	if !p {
		select {
		case q.wake <- struct{}{}:
		default:
		}
	}
}

// Paused informa se o inicio de novos jobs esta pausado.
func (q *Queue) Paused() bool { return q.paused.Load() }

// New cria a fila. Registre os handlers antes de Run.
func New(st *store.Store, log *slog.Logger) *Queue {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Queue{st: st, log: log.With("component", "jobs"), now: time.Now,
		handlers: map[string]Handler{}, wake: make(chan struct{}, 1), idle: 5 * time.Second}
}

// Register associa um tipo de job (deploy, update_server, download_mod) a um handler.
func (q *Queue) Register(jobType string, h Handler) {
	q.mu.Lock()
	q.handlers[jobType] = h
	q.mu.Unlock()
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

// Run executa jobs ate ctx acabar. Ao sair, um job em curso recebe o cancelamento do contexto;
// os que ficarem em 'running' sao marcados 'failed' (daemon_restart) na proxima reconciliacao.
func (q *Queue) Run(ctx context.Context) {
	for {
		if !q.paused.Load() {
			j, err := q.st.R.NextQueuedJob(ctx, QueueSteamCMD)
			switch {
			case err == nil:
				q.runOne(ctx, j)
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

func (q *Queue) runOne(ctx context.Context, j dbq.Job) {
	n, err := q.st.W.StartJob(ctx, dbq.StartJobParams{StartedAt: ptr(q.now().UnixMilli()), ID: j.ID})
	if err != nil || n == 0 {
		return // cancelado entre a leitura e o inicio
	}
	q.mu.Lock()
	h := q.handlers[j.JobType]
	q.mu.Unlock()
	log := q.log.With("job", j.ID, "type", j.JobType)
	if j.InstanceID != nil {
		log = log.With("instance", *j.InstanceID)
	}
	log.Info("job iniciado")

	last := int64(-1)
	progress := func(pct int) {
		p := int64(max(0, min(pct, 100)))
		if p == last {
			return
		}
		last = p
		_ = q.st.W.SetJobProgress(context.WithoutCancel(ctx), dbq.SetJobProgressParams{ProgressPct: &p, ID: j.ID})
	}

	var runErr error
	if h == nil {
		runErr = fmt.Errorf("nenhum handler para o tipo %s", j.JobType)
	} else {
		runErr = safeRun(ctx, h, j, progress)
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

func safeRun(ctx context.Context, h Handler, j dbq.Job, progress func(int)) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panico no job: %v", p)
		}
	}()
	return h(ctx, j, progress)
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

// Track registra fn como um job da fila de instancia (running -> completed/failed).
func (q *Queue) Track(ctx context.Context, jobType, instanceID, requestedBy string, payload any, fn func(ctx context.Context) error) error {
	b, _ := json.Marshal(payload)
	if payload == nil {
		b = []byte("{}")
	}
	id := NewID()
	if _, err := q.st.W.InsertJob(ctx, dbq.InsertJobParams{ID: id, Queue: QueueInstance, InstanceID: &instanceID, JobType: jobType,
		PayloadJson: string(b), RequestedBy: requestedBy, CreatedAt: q.now().UnixMilli()}); err != nil {
		return fmt.Errorf("jobs: registrando %s: %w", jobType, err)
	}
	_, _ = q.st.W.StartJob(ctx, dbq.StartJobParams{StartedAt: ptr(q.now().UnixMilli()), ID: id})
	runErr := fn(ctx)
	status, msg := StatusCompleted, (*string)(nil)
	if runErr != nil {
		status = StatusFailed
		m := runErr.Error()
		msg = &m
	}
	if ctx.Err() != nil && runErr != nil {
		return runErr // daemon parando: a reconciliacao marca daemon_restart
	}
	_ = q.st.W.FinishJob(context.WithoutCancel(ctx), dbq.FinishJobParams{Status: status, ErrorMessage: msg, FinishedAt: ptr(q.now().UnixMilli()), ID: id})
	return runErr
}
