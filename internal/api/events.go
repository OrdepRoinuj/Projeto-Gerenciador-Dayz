package api

import (
	"context"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

// Event e uma mensagem do WebSocket /api/events [F2]: progresso de jobs e mudancas de status.
type Event struct {
	Type     string `json:"type"` // hello, job, instance
	Job      *Job   `json:"job,omitempty"`
	Instance string `json:"instance,omitempty"`
	Status   string `json:"status,omitempty"`
}

// eventAuth e a primeira mensagem do cliente. O navegador nao manda Authorization no handshake
// do WebSocket, e token em query string acabaria em logs de proxy; por isso o token vem aqui.
type eventAuth struct {
	Type  string `json:"type"`
	Token string `json:"token"`
}

type subscriber struct {
	p  auth.Principal
	ch chan Event
}

// hub observa o banco (1 s) e repassa o que mudou. Assim jobs e supervisor nao precisam conhecer
// a API (spec §2.4: supervisor e jobs nao importam api).
type hub struct {
	mu   sync.Mutex
	subs map[*subscriber]struct{}
	once sync.Once
}

func (s *Server) startHub() {
	s.events.once.Do(func() {
		s.events.subs = map[*subscriber]struct{}{}
		go s.pollEvents(s.opCtx(), time.Second)
	})
}

func (s *Server) pollEvents(ctx context.Context, every time.Duration) {
	jobs := map[string]Job{}      // jobs ativos na ultima leitura
	status := map[string]string{} // status das instancias
	first := true
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		var out []Event
		if active, err := s.Store.R.ListActiveJobs(ctx); err == nil {
			seen := map[string]bool{}
			for _, j := range active {
				v := toJob(j)
				seen[v.ID] = true
				old, ok := jobs[v.ID]
				if !ok || old.Status != v.Status || ptrDiff(old.ProgressPct, v.ProgressPct) {
					out = append(out, Event{Type: "job", Job: &v})
				}
				jobs[v.ID] = v
			}
			for id := range jobs {
				if seen[id] {
					continue
				}
				delete(jobs, id) // saiu da fila: manda o estado final
				if j, err := s.Store.R.GetJob(ctx, id); err == nil {
					v := toJob(j)
					out = append(out, Event{Type: "job", Job: &v})
				}
			}
		}
		if list, err := s.Store.R.ListInstances(ctx); err == nil {
			present := map[string]bool{}
			for _, i := range list {
				present[i.ID] = true
				if status[i.ID] != i.Status {
					out = append(out, Event{Type: "instance", Instance: i.ID, Status: i.Status})
				}
				status[i.ID] = i.Status
			}
			for id := range status {
				if !present[id] {
					delete(status, id)
					out = append(out, Event{Type: "instance", Instance: id, Status: "deleted"})
				}
			}
		}
		if !first {
			s.broadcast(out)
		}
		first = false // a primeira leitura so monta o estado; o cliente ja busca a lista pela API
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func ptrDiff(a, b *int64) bool {
	if a == nil || b == nil {
		return a != b
	}
	return *a != *b
}

func visible(p auth.Principal, e Event) bool {
	switch {
	case e.Instance != "":
		return p.CanSee(e.Instance)
	case e.Job != nil && e.Job.InstanceID != nil:
		return p.CanSee(*e.Job.InstanceID)
	}
	return p.MaxRole() >= auth.RoleViewer
}

func (s *Server) broadcast(evs []Event) {
	if len(evs) == 0 {
		return
	}
	s.events.mu.Lock()
	defer s.events.mu.Unlock()
	for sub := range s.events.subs {
		for _, e := range evs {
			if !visible(sub.p, e) {
				continue
			}
			select {
			case sub.ch <- e:
			default: // cliente lento: descarta; ele refaz a leitura pela API ao reconectar
			}
		}
	}
}

// originPatterns libera, alem da propria origem, as origens de desenvolvimento (ORD_CORS_ORIGINS).
func (s *Server) originPatterns() []string {
	var out []string
	for _, o := range s.CORSOrigins {
		if u, err := url.Parse(o); err == nil && u.Host != "" {
			out = append(out, u.Host)
		}
	}
	return out
}

// eventsWS atende /api/events: autentica pela primeira mensagem e fecha quando o access token
// venceria, para o cliente reconectar com um token novo (e um usuario desabilitado cair).
func (s *Server) eventsWS(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeErr(w, errAuthUnavailable)
		return
	}
	clearReadDeadline(w)
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.originPatterns()})
	if err != nil {
		return // Accept ja respondeu (ex.: origem recusada)
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(8 << 10)

	actx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	var msg eventAuth
	err = wsjson.Read(actx, c, &msg)
	cancel()
	if err != nil || msg.Type != "auth" {
		_ = c.Close(websocket.StatusPolicyViolation, "auth esperado")
		return
	}
	p, err := s.Auth.Authenticate(r.Context(), "Bearer "+msg.Token, s.clientIP(r))
	if err != nil {
		_ = c.Close(websocket.StatusPolicyViolation, "nao autenticado")
		return
	}
	releaseWS, limitReason, ok := s.acquireWS(p, "")
	if !ok {
		_ = c.Close(websocket.StatusTryAgainLater, limitReason)
		return
	}
	defer releaseWS()

	s.startHub()
	sub := &subscriber{p: p, ch: make(chan Event, 64)}
	s.events.mu.Lock()
	s.events.subs[sub] = struct{}{}
	s.events.mu.Unlock()
	defer func() {
		s.events.mu.Lock()
		delete(s.events.subs, sub)
		s.events.mu.Unlock()
	}()

	ttl := s.Auth.AccessTTL
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	ctx, stop := context.WithTimeout(c.CloseRead(r.Context()), ttl)
	defer stop()
	if err := wsjson.Write(ctx, c, Event{Type: "hello"}); err != nil {
		return
	}
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = c.Close(websocket.StatusNormalClosure, "renove o token")
			return
		case <-ping.C:
			if err := c.Ping(ctx); err != nil {
				return
			}
		case e := <-sub.ch:
			wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := wsjson.Write(wctx, c, e)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// WSClients devolve quantos clientes WebSocket estao conectados
// (/api/events + /api/instances/{id}/console/ws + /api/steamcmd/console/ws).
func (s *Server) WSClients() int {
	s.events.mu.Lock()
	n := len(s.events.subs)
	s.events.mu.Unlock()
	return n + int(s.consoleClients.Load())
}

// errAuthUnavailable: API HTTP montada sem auth.Service (configuracao errada).
var errAuthUnavailable = cli.Codef(cli.ExitError, "autenticacao indisponivel")
