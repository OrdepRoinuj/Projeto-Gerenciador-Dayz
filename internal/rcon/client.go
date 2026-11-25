package rcon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"
)

// Erros devolvidos pelo cliente.
var (
	ErrAuth        = errors.New("rcon: senha recusada pelo servidor")
	ErrTimeout     = errors.New("rcon: servidor nao respondeu")
	ErrClosed      = errors.New("rcon: cliente fechado")
	ErrSessionLost = errors.New("rcon: sessao perdida")
)

// MaxKeepAlive e o maior intervalo de keep-alive aceito (spec §2.4: <= 30 s).
const MaxKeepAlive = 30 * time.Second

// Config configura o cliente. Campos zerados recebem os padroes indicados.
type Config struct {
	Addr     string // host:porta do RConPort, normalmente 127.0.0.1:<porta>
	Password string

	KeepAlive     time.Duration // padrao 25 s; precisa ficar em (0, 30 s]
	Timeout       time.Duration // espera por resposta de login/comando; padrao 5 s
	ReconnectMin  time.Duration // primeiro intervalo entre tentativas de reconexao; padrao 1 s
	ReconnectMax  time.Duration // teto do backoff de reconexao; padrao 30 s
	MessageBuffer int           // mensagens do servidor guardadas antes de descartar; padrao 64
	Logger        *slog.Logger
}

func (c *Config) withDefaults() (Config, error) {
	out := *c
	if out.Addr == "" {
		return out, errors.New("rcon: endereco vazio")
	}
	if out.Password == "" {
		return out, errors.New("rcon: senha vazia")
	}
	if out.KeepAlive == 0 {
		out.KeepAlive = 25 * time.Second
	}
	if out.KeepAlive < 0 || out.KeepAlive > MaxKeepAlive {
		return out, fmt.Errorf("rcon: keep-alive %s fora de (0, %s]", out.KeepAlive, MaxKeepAlive)
	}
	if out.Timeout <= 0 {
		out.Timeout = 5 * time.Second
	}
	if out.ReconnectMin <= 0 {
		out.ReconnectMin = time.Second
	}
	if out.ReconnectMax < out.ReconnectMin {
		out.ReconnectMax = max(30*time.Second, out.ReconnectMin)
	}
	if out.MessageBuffer <= 0 {
		out.MessageBuffer = 64
	}
	if out.Logger == nil {
		out.Logger = slog.New(slog.DiscardHandler)
	}
	return out, nil
}

// Message e uma mensagem enviada pelo servidor (chat, conexoes de jogadores, avisos do BattlEye).
type Message struct {
	Text string
	At   time.Time
}

// Client mantem uma sessao RCon com keep-alive e reconexao transparente.
// E seguro para uso concorrente.
type Client struct {
	cfg  Config
	log  *slog.Logger
	msgs chan Message

	mu      sync.Mutex
	sess    *session      // nil enquanto desconectado
	ready   chan struct{} // fechado quando ha sessao; recriado quando ela cai
	lastErr error
	closed  bool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// Dial conecta e faz login. Senha recusada devolve ErrAuth sem tentar de novo.
// Depois do primeiro login, quedas de sessao sao reconectadas em segundo plano.
func Dial(ctx context.Context, cfg Config) (*Client, error) {
	full, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}
	bg, cancel := context.WithCancel(context.Background())
	c := &Client{
		cfg:    full,
		log:    full.Logger.With("component", "rcon", "addr", full.Addr),
		msgs:   make(chan Message, full.MessageBuffer),
		ready:  make(chan struct{}),
		ctx:    bg,
		cancel: cancel,
	}
	s, err := c.connect(ctx)
	if err != nil {
		cancel()
		c.wg.Wait()
		return nil, err
	}
	c.setSession(s)
	c.wg.Add(1)
	go c.run()
	return c, nil
}

// Messages entrega as mensagens do servidor. O canal e fechado por Close.
func (c *Client) Messages() <-chan Message { return c.msgs }

// Command envia um comando e devolve a resposta completa (multi-pacote ja remontado).
// Se a sessao estiver caida, espera a reconexao ate o prazo de ctx.
// Comandos nao sao reenviados automaticamente, porque nem todos sao idempotentes.
func (c *Client) Command(ctx context.Context, cmd string) (string, error) {
	s, err := c.waitSession(ctx)
	if err != nil {
		return "", err
	}
	data, err := s.command(ctx, cmd, c.cfg.Timeout)
	if errors.Is(err, ErrTimeout) {
		s.close(err) // forca a reconexao: a sessao provavelmente expirou no servidor
	}
	return string(data), err
}

// Connected informa se ha uma sessao ativa neste momento.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess != nil && !c.sess.isDone()
}

// Close encerra a sessao e as goroutines do cliente. Pode ser chamado mais de uma vez.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	s := c.sess
	c.mu.Unlock()

	c.cancel()
	if s != nil {
		s.close(ErrClosed)
	}
	c.wg.Wait()
	close(c.msgs)
	return nil
}

func (c *Client) waitSession(ctx context.Context) (*session, error) {
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return nil, ErrClosed
		}
		s, ready, lastErr := c.sess, c.ready, c.lastErr
		c.mu.Unlock()

		if s != nil && !s.isDone() {
			return s, nil
		}
		select {
		case <-ready:
		case <-c.ctx.Done():
			return nil, ErrClosed
		case <-ctx.Done():
			if lastErr != nil {
				return nil, fmt.Errorf("%w: aguardando reconexao: %w", ctx.Err(), lastErr)
			}
			return nil, fmt.Errorf("aguardando reconexao: %w", ctx.Err())
		}
	}
}

func (c *Client) setSession(s *session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		s.close(ErrClosed)
		return
	}
	c.sess, c.lastErr = s, nil
	close(c.ready)
}

func (c *Client) clearSession(s *session, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sess != s {
		return
	}
	c.sess, c.lastErr = nil, err
	c.ready = make(chan struct{})
}

func (c *Client) setLastErr(err error) {
	c.mu.Lock()
	c.lastErr = err
	c.mu.Unlock()
}

func (c *Client) current() *session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess
}

// run envia keep-alives e reconecta quando a sessao cai, ate Close.
func (c *Client) run() {
	defer c.wg.Done()
	tick := time.NewTicker(c.cfg.KeepAlive)
	defer tick.Stop()

	for {
		s := c.current()
		if s == nil {
			if !c.reconnect() {
				return
			}
			tick.Reset(c.cfg.KeepAlive)
			continue
		}
		select {
		case <-c.ctx.Done():
			return
		case <-s.done:
			c.log.Warn("sessao RCon perdida", "err", s.err)
			c.clearSession(s, s.err)
		case <-tick.C:
			if _, err := s.command(c.ctx, "", c.cfg.Timeout); err != nil && c.ctx.Err() == nil {
				c.log.Warn("keep-alive sem resposta", "err", err)
				s.close(fmt.Errorf("%w: keep-alive: %w", ErrSessionLost, err))
			}
		}
	}
}

// reconnect tenta novo login com backoff exponencial. Devolve false se o cliente foi fechado.
func (c *Client) reconnect() bool {
	wait := c.cfg.ReconnectMin
	timer := time.NewTimer(0)
	defer timer.Stop()
	<-timer.C
	for {
		s, err := c.connect(c.ctx)
		if err == nil {
			c.log.Info("sessao RCon restabelecida")
			c.setSession(s)
			return c.ctx.Err() == nil
		}
		if c.ctx.Err() != nil {
			return false
		}
		c.setLastErr(err)
		c.log.Warn("falha ao reconectar RCon", "err", err, "proxima_tentativa", wait)
		timer.Reset(wait)
		select {
		case <-c.ctx.Done():
			return false
		case <-timer.C:
		}
		wait = min(wait*2, c.cfg.ReconnectMax)
	}
}

// connect abre um socket UDP novo e faz login. O login e reenviado uma vez na metade do prazo,
// porque um datagrama perdido nao deve derrubar a conexao.
func (c *Client) connect(ctx context.Context) (*session, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp", c.cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("rcon: abrindo socket: %w", err)
	}
	s := newSession(conn, c.log, c.deliver)
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		s.readLoop()
	}()

	login := Encode(TypeLogin, []byte(c.cfg.Password))
	deadline := time.NewTimer(c.cfg.Timeout)
	defer deadline.Stop()
	resend := time.NewTimer(c.cfg.Timeout / 2)
	defer resend.Stop()

	if _, err := conn.Write(login); err != nil {
		s.close(err)
		return nil, fmt.Errorf("rcon: enviando login: %w", err)
	}
	for {
		select {
		case ok := <-s.loginCh:
			if ok == 0x01 {
				return s, nil
			}
			s.close(ErrAuth)
			return nil, ErrAuth
		case <-resend.C:
			_, _ = conn.Write(login)
		case <-deadline.C:
			s.close(ErrTimeout)
			return nil, fmt.Errorf("rcon: login: %w", ErrTimeout)
		case <-s.done:
			return nil, fmt.Errorf("rcon: login: %w", s.err)
		case <-ctx.Done():
			s.close(ctx.Err())
			return nil, ctx.Err()
		}
	}
}

func (c *Client) deliver(m Message) {
	select {
	case c.msgs <- m:
	default:
		c.log.Warn("mensagem RCon descartada: buffer cheio", "text", m.Text)
	}
}

// session e uma conexao autenticada. Termina de vez quando done fecha; o Client cria outra.
type session struct {
	conn    net.Conn
	log     *slog.Logger
	deliver func(Message)
	loginCh chan byte

	mu         sync.Mutex
	seq        byte
	pending    map[byte]*request
	lastMsgSeq int // -1 = nenhuma mensagem ainda

	done chan struct{}
	once sync.Once
	err  error
}

type request struct {
	ch  chan []byte
	asm assembler
}

func newSession(conn net.Conn, log *slog.Logger, deliver func(Message)) *session {
	return &session{
		conn:       conn,
		log:        log,
		deliver:    deliver,
		loginCh:    make(chan byte, 1),
		pending:    make(map[byte]*request),
		lastMsgSeq: -1,
		done:       make(chan struct{}),
	}
}

func (s *session) isDone() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *session) close(err error) {
	s.once.Do(func() {
		s.err = err
		close(s.done)
		_ = s.conn.Close()
	})
}

func (s *session) readLoop() {
	buf := make([]byte, maxPacket)
	for {
		n, err := s.conn.Read(buf)
		if err != nil {
			s.close(fmt.Errorf("%w: %w", ErrSessionLost, err))
			return
		}
		t, payload, err := Decode(buf[:n])
		if err != nil {
			s.log.Debug("pacote RCon ignorado", "err", err)
			continue
		}
		switch t {
		case TypeLogin:
			if len(payload) >= 1 {
				select {
				case s.loginCh <- payload[0]:
				default:
				}
			}
		case TypeCommand:
			s.handleCommand(payload)
		case TypeMessage:
			s.handleMessage(payload)
		}
	}
}

func (s *session) handleCommand(payload []byte) {
	seq, data, p, multi, err := parseCommandResponse(payload)
	if err != nil {
		s.log.Debug("resposta RCon invalida", "err", err)
		return
	}
	s.mu.Lock()
	req := s.pending[seq]
	if req == nil {
		s.mu.Unlock()
		return
	}
	if multi {
		complete, joined, err := req.asm.add(p)
		if err != nil || !complete {
			s.mu.Unlock()
			if err != nil {
				s.log.Debug("parte RCon descartada", "err", err)
			}
			return
		}
		data = joined
	}
	delete(s.pending, seq)
	s.mu.Unlock()
	req.ch <- append([]byte{}, data...) // ch tem buffer 1 e recebe uma unica entrega
}

func (s *session) handleMessage(payload []byte) {
	if len(payload) < 1 {
		return
	}
	seq := payload[0]
	// ACK sempre, inclusive de repeticoes: se o ACK anterior se perdeu, o servidor reenvia.
	if _, err := s.conn.Write(Encode(TypeMessage, []byte{seq})); err != nil {
		s.log.Debug("falha ao confirmar mensagem RCon", "err", err)
	}
	s.mu.Lock()
	dup := int(seq) == s.lastMsgSeq
	s.lastMsgSeq = int(seq)
	s.mu.Unlock()
	if !dup {
		s.deliver(Message{Text: string(payload[1:]), At: time.Now()})
	}
}

func (s *session) command(ctx context.Context, cmd string, timeout time.Duration) ([]byte, error) {
	s.mu.Lock()
	if s.isDone() {
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: %w", ErrSessionLost, s.err)
	}
	seq := s.seq
	if _, busy := s.pending[seq]; busy {
		s.mu.Unlock()
		return nil, errors.New("rcon: 256 comandos pendentes; sequencia esgotada")
	}
	s.seq++
	req := &request{ch: make(chan []byte, 1)}
	s.pending[seq] = req
	s.mu.Unlock()

	forget := func() {
		s.mu.Lock()
		delete(s.pending, seq)
		s.mu.Unlock()
	}

	if _, err := s.conn.Write(Encode(TypeCommand, append([]byte{seq}, cmd...))); err != nil {
		forget()
		return nil, fmt.Errorf("rcon: enviando comando: %w", err)
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case data := <-req.ch:
		return data, nil
	case <-s.done:
		return nil, fmt.Errorf("%w: %w", ErrSessionLost, s.err)
	case <-ctx.Done():
		forget()
		return nil, ctx.Err()
	case <-timer.C:
		forget()
		return nil, ErrTimeout
	}
}
