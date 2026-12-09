package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
)

type steamcmdWSClientMsg struct {
	Type  string `json:"type"` // apenas "auth" e aceito
	Token string `json:"token,omitempty"`
}

type steamcmdWSServerMsg struct {
	Type      string   `json:"type"` // "hello" | "event" | "dropped" | "error"
	ReadOnly  bool     `json:"read_only,omitempty"`
	Seq       uint64   `json:"seq,omitempty"`
	At        int64    `json:"at,omitempty"`
	Kind      string   `json:"kind,omitempty"`
	JobID     string   `json:"job_id,omitempty"`
	Operation string   `json:"operation,omitempty"`
	Text      string   `json:"text,omitempty"`
	Progress  *float64 `json:"progress,omitempty"`
	Count     int      `json:"count,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// steamcmdConsoleWS atende GET /api/steamcmd/console/ws (somente leitura):
// - valida Origin via OriginPatterns;
// - exige auth na primeira mensagem (timeout 5 s) com papel minimo Viewer+;
// - expira junto ao AccessTTL do JWT, envia pings periodicos e contabiliza em WSClients();
// - entrega Snapshot() inicial e eventos sanitizados do SteamStream em tempo real com backpressure;
// - rejeita qualquer comando de escrita/controle vindo do cliente.
func (s *Server) steamcmdConsoleWS(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeErr(w, errAuthUnavailable)
		return
	}

	clearReadDeadline(w)
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.originPatterns()})
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(8 << 10)

	actx, acancel := context.WithTimeout(r.Context(), 5*time.Second)
	var authMsg steamcmdWSClientMsg
	err = wsjson.Read(actx, c, &authMsg)
	acancel()
	if err != nil || authMsg.Type != "auth" {
		_ = c.Close(websocket.StatusPolicyViolation, "auth esperado")
		return
	}
	p, err := s.Auth.Authenticate(r.Context(), "Bearer "+authMsg.Token, s.clientIP(r))
	if err != nil {
		_ = c.Close(websocket.StatusPolicyViolation, "nao autenticado")
		return
	}
	if p.MaxRole() < auth.RoleViewer {
		s.recordResult(r.WithContext(withPrincipal(r.Context(), p)), "", "access.denied", audit.ResultDenied, map[string]any{
			"route": "GET /api/steamcmd/console/ws",
		})
		_ = c.Close(websocket.StatusPolicyViolation, "permissao insuficiente")
		return
	}
	releaseWS, limitReason, ok := s.acquireWS(p, "")
	if !ok {
		_ = c.Close(websocket.StatusTryAgainLater, limitReason)
		return
	}
	defer releaseWS()

	s.consoleClients.Add(1)
	defer s.consoleClients.Add(-1)

	ttl := s.Auth.AccessTTL
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	connCtx, cancelConn := context.WithTimeout(r.Context(), ttl)
	defer cancelConn()

	outCh := make(chan steamcmdWSServerMsg, 256)
	var dropMu sync.Mutex
	dropped := 0
	enqueue := func(m steamcmdWSServerMsg) {
		dropMu.Lock()
		if dropped > 0 && m.Type != "error" {
			d := dropped
			select {
			case outCh <- steamcmdWSServerMsg{Type: "dropped", Count: d, At: time.Now().UnixMilli()}:
				dropped = 0
			default:
				dropped++
				dropMu.Unlock()
				return
			}
		}
		select {
		case outCh <- m:
		default:
			dropped++
		}
		dropMu.Unlock()
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ping := time.NewTicker(30 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-connCtx.Done():
				_ = c.Close(websocket.StatusNormalClosure, "renove o token")
				return
			case <-ping.C:
				if err := c.Ping(connCtx); err != nil {
					cancelConn()
					return
				}
			case msg := <-outCh:
				wctx, wcancel := context.WithTimeout(connCtx, 5*time.Second)
				err := wsjson.Write(wctx, c, msg)
				wcancel()
				if err != nil {
					cancelConn()
					return
				}
			}
		}
	}()

	enqueue(steamcmdWSServerMsg{Type: "hello", ReadOnly: true})

	var unsub func()
	if s.SteamStream != nil {
		// Assina antes do snapshot para nao perder eventos no intervalo e deduplica por seq.
		ch, cancelSub := s.SteamStream.Subscribe(128)
		unsub = cancelSub
		var maxSnapSeq uint64
		for _, ev := range s.SteamStream.Snapshot() {
			if ev.Seq > maxSnapSeq {
				maxSnapSeq = ev.Seq
			}
			enqueue(toSteamcmdWSMsg(ev))
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-connCtx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					if ev.Kind != steamcmd.KindDropped && ev.Seq > 0 && ev.Seq <= maxSnapSeq {
						continue
					}
					enqueue(toSteamcmdWSMsg(ev))
				}
			}
		}()
	}

	// Loop leitor: usa r.Context() (nao connCtx) para que a expiracao do AccessTTL permita
	// a goroutine escritora enviar o frame limpo StatusNormalClosure ("renove o token").
	for {
		var msg steamcmdWSClientMsg
		if err := wsjson.Read(r.Context(), c, &msg); err != nil {
			break
		}
		enqueue(steamcmdWSServerMsg{
			Type:  "error",
			At:    time.Now().UnixMilli(),
			Error: "console SteamCMD e somente leitura",
		})
	}

	cancelConn()
	if unsub != nil {
		unsub()
	}
	wg.Wait()
}

func toSteamcmdWSMsg(ev steamcmd.StreamEvent) steamcmdWSServerMsg {
	if ev.Kind == steamcmd.KindDropped {
		return steamcmdWSServerMsg{
			Type:  "dropped",
			At:    ev.At,
			Count: ev.Dropped,
		}
	}
	return steamcmdWSServerMsg{
		Type:      "event",
		Seq:       ev.Seq,
		At:        ev.At,
		Kind:      ev.Kind,
		JobID:     ev.JobID,
		Operation: ev.Operation,
		Text:      steamcmd.SanitizeLine(ev.Text),
		Progress:  ev.Progress,
	}
}
