// Package rcontest oferece um servidor BattlEye RCon falso, em UDP local, para testes.
//
// Ele imita o comportamento observado do BattlEye: ignora pacotes de clientes sem login,
// responde keep-alives, divide respostas longas em varias partes e reenvia mensagens
// do servidor ate receber o ACK.
package rcontest

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
)

// Server e o servidor falso. O loop ja roda quando New/Listen retornam, por isso o handler e o
// tamanho das partes so mudam pelos metodos Set*, sob o mutex (o -race do CI pegou a escrita direta).
type Server struct {
	Password string

	conn *net.UDPConn

	mu        sync.Mutex
	handler   func(cmd string) string // resposta de cada comando nao vazio; padrao: eco
	chunkSize int                     // > 0 divide respostas maiores em partes, enviadas em ordem inversa
	clients   map[string]*net.UDPAddr // enderecos com login feito
	ignore    bool
	msgSeq    byte
	pending   map[byte]bool // mensagens aguardando ACK

	logins     atomic.Int64
	keepAlives atomic.Int64
	acks       atomic.Int64

	done chan struct{}
	wg   sync.WaitGroup
}

// New inicia o servidor em 127.0.0.1 numa porta livre e registra o encerramento em t.Cleanup.
func New(t testing.TB, password string) *Server {
	t.Helper()
	s, err := Listen("127.0.0.1:0", password)
	if err != nil {
		t.Fatalf("rcontest: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// Listen inicia o servidor em addr (ex.: "127.0.0.1:2410"). Usado fora de testes pelo DayZ falso.
func Listen(addr, password string) (*Server, error) {
	ua, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp", ua)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", addr, err)
	}
	s := &Server{
		Password: password,
		conn:     conn,
		clients:  make(map[string]*net.UDPAddr),
		pending:  make(map[byte]bool),
		done:     make(chan struct{}),
	}
	s.wg.Add(1)
	go s.loop()
	return s, nil
}

// SetHandler define a resposta de cada comando nao vazio (padrao: eco do comando).
func (s *Server) SetHandler(h func(cmd string) string) {
	s.mu.Lock()
	s.handler = h
	s.mu.Unlock()
}

// SetChunkSize > 0 divide respostas maiores em partes desse tamanho, enviadas em ordem inversa.
func (s *Server) SetChunkSize(n int) {
	s.mu.Lock()
	s.chunkSize = n
	s.mu.Unlock()
}

// Addr devolve host:porta do servidor.
func (s *Server) Addr() string { return s.conn.LocalAddr().String() }

// Logins conta logins aceitos.
func (s *Server) Logins() int64 { return s.logins.Load() }

// KeepAlives conta comandos vazios recebidos de clientes autenticados.
func (s *Server) KeepAlives() int64 { return s.keepAlives.Load() }

// Acks conta ACKs de mensagens recebidos.
func (s *Server) Acks() int64 { return s.acks.Load() }

// SetIgnore faz o servidor ignorar todo pacote (simula servidor travado ou rede caida).
func (s *Server) SetIgnore(v bool) {
	s.mu.Lock()
	s.ignore = v
	s.mu.Unlock()
}

// ForgetSessions descarta os logins, como o BattlEye faz com sessoes expiradas:
// pacotes dos clientes antigos passam a ser ignorados ate um novo login.
func (s *Server) ForgetSessions() {
	s.mu.Lock()
	s.clients = make(map[string]*net.UDPAddr)
	s.mu.Unlock()
}

// Push envia uma mensagem do servidor a todos os clientes autenticados e a reenvia
// a cada 20 ms ate o ACK (ou ate 1 s), como o BattlEye.
func (s *Server) Push(text string) {
	s.mu.Lock()
	seq := s.msgSeq
	s.msgSeq++
	s.pending[seq] = true
	targets := make([]*net.UDPAddr, 0, len(s.clients))
	for _, a := range s.clients {
		targets = append(targets, a)
	}
	s.mu.Unlock()

	pkt := rcon.Encode(rcon.TypeMessage, append([]byte{seq}, text...))
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			s.mu.Lock()
			waiting := s.pending[seq]
			s.mu.Unlock()
			if !waiting {
				return
			}
			for _, a := range targets {
				_, _ = s.conn.WriteToUDP(pkt, a)
			}
			select {
			case <-s.done:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
}

// Close encerra o servidor.
func (s *Server) Close() {
	select {
	case <-s.done:
		return
	default:
	}
	close(s.done)
	_ = s.conn.Close()
	s.wg.Wait()
}

func (s *Server) loop() {
	defer s.wg.Done()
	buf := make([]byte, 64*1024)
	for {
		n, from, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue // no Windows, ICMP de porta fechada vira erro de leitura transitorio
		}
		t, payload, err := rcon.Decode(buf[:n])
		if err != nil {
			continue
		}
		s.mu.Lock()
		ignore := s.ignore
		_, logged := s.clients[from.String()]
		s.mu.Unlock()
		if ignore {
			continue
		}
		switch t {
		case rcon.TypeLogin:
			ok := byte(0x00)
			if string(payload) == s.Password {
				ok = 0x01
				s.logins.Add(1)
				s.mu.Lock()
				s.clients[from.String()] = from
				s.mu.Unlock()
			}
			_, _ = s.conn.WriteToUDP(rcon.Encode(rcon.TypeLogin, []byte{ok}), from)
		case rcon.TypeCommand:
			if !logged || len(payload) < 1 {
				continue
			}
			s.answer(from, payload[0], string(payload[1:]))
		case rcon.TypeMessage:
			if len(payload) >= 1 {
				s.acks.Add(1)
				s.mu.Lock()
				delete(s.pending, payload[0])
				s.mu.Unlock()
			}
		}
	}
}

func (s *Server) answer(to *net.UDPAddr, seq byte, cmd string) {
	if cmd == "" {
		s.keepAlives.Add(1)
		_, _ = s.conn.WriteToUDP(rcon.Encode(rcon.TypeCommand, []byte{seq}), to)
		return
	}
	s.mu.Lock()
	handler, chunk := s.handler, s.chunkSize
	s.mu.Unlock()
	resp := cmd
	if handler != nil {
		resp = handler(cmd)
	}
	if chunk <= 0 || len(resp) <= chunk {
		_, _ = s.conn.WriteToUDP(rcon.Encode(rcon.TypeCommand, append([]byte{seq}, resp...)), to)
		return
	}
	var parts []string
	for len(resp) > 0 {
		n := min(chunk, len(resp))
		parts = append(parts, resp[:n])
		resp = resp[n:]
	}
	for i := len(parts) - 1; i >= 0; i-- { // ordem inversa: o cliente precisa remontar
		p := append([]byte{seq, 0x00, byte(len(parts)), byte(i)}, parts[i]...)
		_, _ = s.conn.WriteToUDP(rcon.Encode(rcon.TypeCommand, p), to)
	}
}
