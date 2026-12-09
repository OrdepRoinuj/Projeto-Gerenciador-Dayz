package api

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/logtail"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
)

const (
	consoleBackfillLines = 300
	consoleBackfillBytes = 64 * 1024
)

// consoleBrokerSource e implementado pelo supervisor real (fakes de teste podem opcionalmente implementar).
type consoleBrokerSource interface {
	ConsoleBroker(id string) *rcon.Broker
}

type consoleClientMsg struct {
	Type    string `json:"type"` // "auth" | "source" | "rcon"
	Token   string `json:"token,omitempty"`
	Source  string `json:"source,omitempty"`
	ID      string `json:"id,omitempty"`
	Command string `json:"command,omitempty"`
}

type consoleServerMsg struct {
	Type       string `json:"type"` // "hello" | "line" | "rcon_result" | "dropped"
	Instance   string `json:"instance,omitempty"`
	CanCommand bool   `json:"can_command,omitempty"`
	Source     string `json:"source,omitempty"`
	At         int64  `json:"at,omitempty"`
	Text       string `json:"text,omitempty"`
	ID         string `json:"id,omitempty"`
	OK         *bool  `json:"ok,omitempty"`
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
	Count      int    `json:"count,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

// logFiles lista arquivos historicos permitidos (.rpt, .log, .adm) em profiles/ (somente leitura).
func (s *Server) logFiles(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	inst, err := s.Store.R.GetInstance(r.Context(), id)
	if err != nil {
		writeErr(w, cli.Codef(cli.ExitUsage, "instancia %s nao existe", id))
		return
	}
	files, err := logtail.ListFiles(filepath.Join(inst.RootPath, "profiles"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, files)
}

func normalizeConsoleSource(src string) string {
	switch strings.ToLower(strings.TrimSpace(src)) {
	case "rpt", "script", "adm", "crash":
		return strings.ToLower(strings.TrimSpace(src))
	default:
		return "interactive"
	}
}

func fileKindForSource(src string) string {
	if src == "interactive" {
		return "rpt"
	}
	return src
}

// consoleWS atende GET /api/instances/{id}/console/ws (CR-001 §12.9):
// - checagem de Origin via OriginPatterns;
// - auth na primeira mensagem (timeout 5 s) e expiracao junto ao AccessTTL do JWT;
// - multiplexa tail de profiles/ (backfill 300 linhas / 64 KB) + broker RCon 0x02;
// - mascara IP/GUID como [redacted] e bloqueia comandos (403 + access.denied) para Viewer;
// - comandos via {"type":"rcon","id":"...","command":"..."} -> rcon_result correlacionado por id.
func (s *Server) consoleWS(w http.ResponseWriter, r *http.Request) {
	if s.Auth == nil {
		writeErr(w, errAuthUnavailable)
		return
	}
	id := r.PathValue("id")
	if s.wsInstanceFull(id) {
		writeJSON(w, http.StatusTooManyRequests, Error{Message: "limite de conexoes WebSocket da instancia atingido", ExitCode: cli.ExitAuth})
		return
	}

	clearReadDeadline(w)
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.originPatterns()})
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(16 << 10)

	actx, acancel := context.WithTimeout(r.Context(), 5*time.Second)
	var authMsg consoleClientMsg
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
	role := p.RoleFor(id)
	if role < auth.RoleViewer {
		s.recordResult(r.WithContext(withPrincipal(r.Context(), p)), id, "access.denied", audit.ResultDenied, map[string]any{"route": "GET /api/instances/{id}/console/ws"})
		_ = c.Close(websocket.StatusPolicyViolation, "permissao insuficiente")
		return
	}
	inst, err := s.Store.R.GetInstance(r.Context(), id)
	if err != nil {
		_ = c.Close(websocket.StatusPolicyViolation, "instancia nao encontrada")
		return
	}
	releaseWS, limitReason, ok := s.acquireWS(p, id)
	if !ok {
		_ = c.Close(websocket.StatusTryAgainLater, limitReason)
		return
	}
	defer releaseWS()

	canMod := role >= auth.RoleModerator
	authReq := r.WithContext(withPrincipal(r.Context(), p))

	s.consoleClients.Add(1)
	defer s.consoleClients.Add(-1)

	ttl := s.Auth.AccessTTL
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	connCtx, cancelConn := context.WithTimeout(r.Context(), ttl)
	defer cancelConn()

	source := normalizeConsoleSource(authMsg.Source)
	var activeSource atomic.Value
	activeSource.Store(source)
	isInteractive := func() bool {
		v, _ := activeSource.Load().(string)
		return v == "interactive"
	}
	profilesDir := filepath.Join(inst.RootPath, "profiles")

	// Fila de saida com backpressure nao-bloqueante.
	outCh := make(chan consoleServerMsg, 256)
	var dropMu sync.Mutex
	dropped := 0
	enqueue := func(m consoleServerMsg) {
		dropMu.Lock()
		if dropped > 0 && m.Type != "rcon_result" {
			d := dropped
			select {
			case outCh <- consoleServerMsg{Type: "dropped", Count: d, At: time.Now().UnixMilli()}:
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
			if m.Type == "rcon_result" {
				// Prioriza entrega da resposta de comando sem travar.
				select {
				case <-outCh:
					dropped++
				default:
				}
				select {
				case outCh <- m:
				default:
				}
			} else {
				dropped++
			}
		}
		dropMu.Unlock()
	}

	var wg sync.WaitGroup
	// Goroutine escritora: envia mensagens e pings periodicos ate connCtx encerrar.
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

	enqueue(consoleServerMsg{Type: "hello", Instance: id, CanCommand: canMod, Source: source})

	// Controle do follower de arquivo (reiniciado quando o cliente troca de fonte).
	var fileMu sync.Mutex
	var fileCancel context.CancelFunc
	var fileWG sync.WaitGroup
	stopFile := func() {
		fileMu.Lock()
		cancel := fileCancel
		fileCancel = nil
		fileMu.Unlock()
		if cancel != nil {
			cancel()
		}
		fileWG.Wait()
	}
	startFile := func(src string) {
		stopFile()
		kind := fileKindForSource(src)
		fctx, fcancel := context.WithCancel(connCtx)
		fileMu.Lock()
		fileCancel = fcancel
		fileMu.Unlock()

		fileWG.Add(1)
		go func() {
			defer fileWG.Done()
			defer fcancel()
			var path string
			var offset int64
			if newest, err := logtail.Newest(profilesDir, kind); err == nil {
				path = newest
				if data, off, err := logtail.TailLimit(path, consoleBackfillLines, consoleBackfillBytes); err == nil {
					offset = off
					now := time.Now().UnixMilli()
					sc := bufio.NewScanner(bytes.NewReader(data))
					for sc.Scan() {
						enqueue(consoleServerMsg{Type: "line", Source: kind, At: now, Text: sc.Text()})
					}
				}
			}
			lw := &lineEmitter{kind: kind, emit: func(line string) {
				enqueue(consoleServerMsg{Type: "line", Source: kind, At: time.Now().UnixMilli(), Text: line})
			}}
			_ = logtail.Follow(fctx, profilesDir, kind, path, offset, lw, lw.Flush, 500*time.Millisecond)
		}()
	}

	// Envia backfill do arquivo + snapshot do broker RCon.
	startFile(source)

	var broker *rcon.Broker
	var unsub func()
	if bs, ok := s.Sup.(consoleBrokerSource); ok {
		broker = bs.ConsoleBroker(id)
		if isInteractive() {
			for _, ev := range broker.Snapshot() {
				text := ev.Text
				if !canMod {
					text = rcon.RedactServerMessage(text)
				}
				enqueue(consoleServerMsg{Type: "line", Source: ev.Source, At: ev.At, Text: text})
			}
		}
		var ch <-chan rcon.ConsoleEvent
		ch, unsub = broker.Subscribe(128)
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
					if !isInteractive() {
						continue
					}
					if ev.Source == "dropped" {
						enqueue(consoleServerMsg{Type: "dropped", Count: ev.Dropped, At: ev.At})
						continue
					}
					text := ev.Text
					if !canMod {
						text = rcon.RedactServerMessage(text)
					}
					enqueue(consoleServerMsg{Type: "line", Source: ev.Source, At: ev.At, Text: text})
				}
			}
		}()
	}

	// Loop leitor de mensagens do cliente (source / rcon).
	for {
		var msg consoleClientMsg
		if err := wsjson.Read(connCtx, c, &msg); err != nil {
			break
		}
		switch msg.Type {
		case "source":
			next := normalizeConsoleSource(msg.Source)
			prev, _ := activeSource.Load().(string)
			activeSource.Store(next)
			startFile(next)
			if next == "interactive" && prev != "interactive" && broker != nil {
				for _, ev := range broker.Snapshot() {
					text := ev.Text
					if !canMod {
						text = rcon.RedactServerMessage(text)
					}
					enqueue(consoleServerMsg{Type: "line", Source: ev.Source, At: ev.At, Text: text})
				}
			}
		case "rcon":
			if !canMod {
				s.recordResult(authReq, id, "access.denied", audit.ResultDenied, map[string]any{
					"route":  "GET /api/instances/{id}/console/ws",
					"source": "instance_console",
				})
				enqueue(consoleServerMsg{Type: "rcon_result", ID: msg.ID, OK: boolPtr(false), Error: "permissao insuficiente (403)"})
				continue
			}
			if err := checkRConCommand(msg.Command); err != nil {
				enqueue(consoleServerMsg{Type: "rcon_result", ID: msg.ID, OK: boolPtr(false), Error: err.Error()})
				continue
			}
			cmdCtx, cmdCancel := context.WithTimeout(s.opCtx(), 10*time.Second)
			out, err := s.Sup.RCon(cmdCtx, id, msg.Command)
			cmdCancel()
			s.record(authReq, id, "rcon.send", err, map[string]any{
				"source":  "instance_console",
				"command": msg.Command,
			})
			if err != nil {
				enqueue(consoleServerMsg{Type: "rcon_result", ID: msg.ID, OK: boolPtr(false), Error: err.Error()})
				continue
			}
			enqueue(consoleServerMsg{Type: "rcon_result", ID: msg.ID, OK: boolPtr(true), Output: out})
		}
	}

	cancelConn()
	stopFile()
	if unsub != nil {
		unsub()
	}
	wg.Wait()
}

type lineEmitter struct {
	kind string
	buf  bytes.Buffer
	emit func(string)
}

func (l *lineEmitter) Write(p []byte) (int, error) {
	l.buf.Write(p)
	for {
		data := l.buf.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimRight(string(data[:idx]), "\r")
		l.buf.Next(idx + 1)
		l.emit(line)
	}
	return len(p), nil
}

func (l *lineEmitter) Flush() {
	if l.buf.Len() > 0 {
		line := strings.TrimRight(l.buf.String(), "\r\n")
		l.buf.Reset()
		if line != "" {
			l.emit(line)
		}
	}
}

var _ = errors.Is
