package rcon

import (
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Limites fixos do ring buffer por instancia (spec §2.4, §9, §12.9).
const (
	MaxBrokerEvents = 500
	MaxBrokerBytes  = 256 * 1024
)

// ConsoleEvent representa um evento do broker RCon (mensagens 0x02, eco de comando ou aviso dropped).
type ConsoleEvent struct {
	Seq     uint64 `json:"seq,omitempty"`
	Source  string `json:"source"` // "rcon" | "chat" | "dropped"
	At      int64  `json:"at"`
	Text    string `json:"text,omitempty"`
	Dropped int    `json:"dropped,omitempty"`
}

type brokerSub struct {
	ch      chan ConsoleEvent
	dropped int
	closed  bool
}

// Broker mantem um ring buffer fixo (500 eventos / 256 KB) de eventos RCon 0x02 por instancia
// e distribui em tempo real para assinantes sem bloquear publicadores (spec §2.4, §12.9).
type Broker struct {
	maxEvents int
	maxBytes  int

	mu         sync.Mutex
	seq        uint64
	ring       []ConsoleEvent
	totalBytes int
	subs       map[*brokerSub]struct{}
}

// NewBroker cria um Broker com os limites padrao da spec (500 eventos / 256 KB).
func NewBroker() *Broker {
	return NewBrokerWithLimits(MaxBrokerEvents, MaxBrokerBytes)
}

// NewBrokerWithLimits cria um Broker com limites customizados (util em testes).
func NewBrokerWithLimits(maxEvents, maxBytes int) *Broker {
	if maxEvents <= 0 {
		maxEvents = MaxBrokerEvents
	}
	if maxBytes <= 0 {
		maxBytes = MaxBrokerBytes
	}
	return &Broker{
		maxEvents: maxEvents,
		maxBytes:  maxBytes,
		subs:      make(map[*brokerSub]struct{}),
	}
}

func eventBytes(ev ConsoleEvent) int {
	return len(ev.Text) + len(ev.Source) + 32
}

// Publish grava o evento no ring buffer (descartando os mais antigos acima de 500 eventos ou 256 KB)
// e envia aos assinantes de forma nao-bloqueante.
func (b *Broker) Publish(ev ConsoleEvent) {
	if ev.Source == "" {
		ev.Source = classifyRConSource(ev.Text)
	}
	if ev.At == 0 {
		ev.At = time.Now().UnixMilli()
	}
	// Garante que um unico evento gigante nao ultrapasse o teto de memoria do broker.
	if maxText := b.maxBytes - 64; maxText > 0 && len(ev.Text) > maxText {
		ev.Text = ev.Text[:maxText]
	}

	b.mu.Lock()
	b.seq++
	ev.Seq = b.seq
	b.ring = append(b.ring, ev)
	b.totalBytes += eventBytes(ev)
	for len(b.ring) > b.maxEvents || (b.totalBytes > b.maxBytes && len(b.ring) > 1) {
		b.totalBytes -= eventBytes(b.ring[0])
		b.ring = b.ring[1:]
	}

	for sub := range b.subs {
		if sub.closed {
			continue
		}
		if sub.dropped > 0 {
			dropEv := ConsoleEvent{Source: "dropped", At: ev.At, Dropped: sub.dropped}
			select {
			case sub.ch <- dropEv:
				sub.dropped = 0
			default:
				sub.dropped++
				continue
			}
		}
		select {
		case sub.ch <- ev:
		default:
			sub.dropped++
		}
	}
	b.mu.Unlock()
}

// Snapshot devolve uma copia ordenada dos eventos atualmente no ring buffer.
func (b *Broker) Snapshot() []ConsoleEvent {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.ring) == 0 {
		return nil
	}
	out := make([]ConsoleEvent, len(b.ring))
	copy(out, b.ring)
	return out
}

// Subscribe registra um assinante com buffer proprio e devolve o canal e a funcao de cancelamento.
func (b *Broker) Subscribe(bufSize int) (<-chan ConsoleEvent, func()) {
	if bufSize <= 0 {
		bufSize = 64
	}
	sub := &brokerSub{ch: make(chan ConsoleEvent, bufSize)}
	b.mu.Lock()
	b.subs[sub] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			if !sub.closed {
				sub.closed = true
				delete(b.subs, sub)
				close(sub.ch)
			}
			b.mu.Unlock()
		})
	}
	return sub.ch, unsub
}

// classifyRConSource marca mensagens de chat BattlEye como "chat" e demais eventos 0x02 como "rcon".
func classifyRConSource(text string) string {
	t := strings.TrimSpace(text)
	if strings.HasPrefix(t, "(Global)") || strings.HasPrefix(t, "(Side)") || strings.HasPrefix(t, "(Direct)") ||
		strings.HasPrefix(t, "(Vehicle)") || strings.HasPrefix(t, "(Group)") || strings.HasPrefix(t, "RCon admin #") {
		return "chat"
	}
	return "rcon"
}

var (
	reGUID = regexp.MustCompile(`\b[0-9a-fA-F]{32}\b`)
	reIPv4 = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?\b`)
)

func isIPv6TokenChar(b byte) bool {
	return (b >= '0' && b <= '9') ||
		(b >= 'a' && b <= 'f') ||
		(b >= 'A' && b <= 'F') ||
		b == ':' || b == '.' || b == '[' || b == ']'
}

func isIPv6Token(tok string) bool {
	if !strings.ContainsRune(tok, ':') {
		return false
	}
	if strings.HasPrefix(tok, "[") {
		if ap, err := netip.ParseAddrPort(tok); err == nil && ap.Addr().Is6() {
			return true
		}
		if strings.HasSuffix(tok, "]") {
			if addr, err := netip.ParseAddr(tok[1 : len(tok)-1]); err == nil && addr.Is6() {
				return true
			}
		}
		return false
	}
	addr, err := netip.ParseAddr(tok)
	return err == nil && addr.Is6()
}

func redactIPv6Tokens(s string) string {
	if !strings.ContainsRune(s, ':') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	for i := 0; i < n; {
		if !isIPv6TokenChar(s[i]) {
			b.WriteByte(s[i])
			i++
			continue
		}
		start := i
		j := i + 1
		for j < n && isIPv6TokenChar(s[j]) && s[j] != '[' {
			j++
		}
		tok := s[start:j]
		if strings.HasPrefix(tok, ":") && !strings.HasPrefix(tok, "::") {
			b.WriteByte(':')
			i = start + 1
			continue
		}
		core := tok
		suffix := ""
		for strings.HasSuffix(core, ".") {
			suffix = "." + suffix
			core = core[:len(core)-1]
		}
		if !isIPv6Token(core) && strings.HasSuffix(core, ":") && !strings.HasSuffix(core, "::") {
			trimmed := core[:len(core)-1]
			if isIPv6Token(trimmed) {
				suffix = ":" + suffix
				core = trimmed
			}
		}
		if isIPv6Token(core) {
			b.WriteString("[redacted]")
			b.WriteString(suffix)
		} else {
			b.WriteString(tok)
		}
		i = j
	}
	return b.String()
}

// RedactServerMessage mascara enderecos IP (IPv4/IPv6) e GUIDs (32 hex) como [redacted]
// para sessoes Viewer (spec §3.5, §9, §12.9).
func RedactServerMessage(text string) string {
	out := reGUID.ReplaceAllString(text, "[redacted]")
	out = redactIPv6Tokens(out)
	out = reIPv4.ReplaceAllString(out, "[redacted]")
	return out
}
