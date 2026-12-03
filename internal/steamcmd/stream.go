package steamcmd

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Limites fixos do ring-buffer de streaming do SteamCMD (orcamento de memoria do ordd).
const (
	MaxStreamEvents = 500
	MaxStreamBytes  = 256 * 1024
	MaxLineBytes    = 4096
)

// Tipos de evento emitidos pelo StreamBroker.
const (
	KindCmd     = "cmd"
	KindStdout  = "stdout"
	KindStatus  = "status"
	KindError   = "error"
	KindDropped = "dropped"
)

const redactedToken = "[redacted]"

// RunMeta carrega contexto operacional (sem segredos) para enriquecer eventos do StreamBroker.
type RunMeta struct {
	JobID     string
	Operation string
}

type runMetaKey struct{}

// WithRunMeta associa metadados de job/operacao ao contexto de uma execucao do Runner.
func WithRunMeta(ctx context.Context, meta RunMeta) context.Context {
	return context.WithValue(ctx, runMetaKey{}, meta)
}

// RunMetaFromContext extrai os metadados de execucao associados ao contexto, se houver.
func RunMetaFromContext(ctx context.Context) RunMeta {
	if ctx == nil {
		return RunMeta{}
	}
	meta, _ := ctx.Value(runMetaKey{}).(RunMeta)
	return meta
}

// StreamEvent representa uma linha ou marco de execucao do SteamCMD para acompanhamento ao vivo.
type StreamEvent struct {
	Seq       uint64   `json:"seq,omitempty"`
	At        int64    `json:"at"`
	Kind      string   `json:"kind"` // "cmd" | "stdout" | "status" | "error" | "dropped"
	JobID     string   `json:"job_id,omitempty"`
	Operation string   `json:"operation,omitempty"`
	Text      string   `json:"text,omitempty"`
	Progress  *float64 `json:"progress,omitempty"`
	Dropped   int      `json:"dropped,omitempty"`
}

type streamSub struct {
	ch      chan StreamEvent
	dropped int
	closed  bool
}

// StreamBroker mantem um ring-buffer fixo (500 eventos / 256 KB) da saida sanitizada do SteamCMD
// e distribui em tempo real para assinantes sem bloquear quem executa o processo.
type StreamBroker struct {
	maxEvents int
	maxBytes  int

	mu             sync.Mutex
	seq            uint64
	ring           []StreamEvent
	totalBytes     int
	droppedHistory uint64
	subs           map[*streamSub]struct{}
}

// NewStreamBroker cria um StreamBroker com os limites padrao (500 eventos / 256 KB).
func NewStreamBroker() *StreamBroker {
	return NewStreamBrokerWithLimits(MaxStreamEvents, MaxStreamBytes)
}

// NewStreamBrokerWithLimits cria um StreamBroker com limites customizados (util em testes).
func NewStreamBrokerWithLimits(maxEvents, maxBytes int) *StreamBroker {
	if maxEvents <= 0 {
		maxEvents = MaxStreamEvents
	}
	if maxBytes <= 0 {
		maxBytes = MaxStreamBytes
	}
	return &StreamBroker{
		maxEvents: maxEvents,
		maxBytes:  maxBytes,
		subs:      make(map[*streamSub]struct{}),
	}
}

func streamEventBytes(ev StreamEvent) int {
	return len(ev.Text) + len(ev.Kind) + len(ev.JobID) + len(ev.Operation) + 48
}

// Publish sanitiza e grava ev no ring-buffer (descartando os mais antigos acima dos limites)
// e envia aos assinantes sem bloquear.
func (b *StreamBroker) Publish(ev StreamEvent) {
	if b == nil {
		return
	}
	if ev.Kind == "" {
		ev.Kind = KindStdout
	}
	if ev.At == 0 {
		ev.At = time.Now().UnixMilli()
	}
	if ev.Kind != KindDropped {
		ev.Text = SanitizeLine(ev.Text)
	}
	maxText := MaxLineBytes
	if limit := b.maxBytes - 96; limit > 0 && limit < maxText {
		maxText = limit
	}
	if maxText > 0 && len(ev.Text) > maxText {
		ev.Text = ev.Text[:maxText]
	}

	b.mu.Lock()
	b.seq++
	ev.Seq = b.seq
	b.ring = append(b.ring, ev)
	b.totalBytes += streamEventBytes(ev)
	for len(b.ring) > b.maxEvents || (b.totalBytes > b.maxBytes && len(b.ring) > 1) {
		b.totalBytes -= streamEventBytes(b.ring[0])
		b.ring = b.ring[1:]
		b.droppedHistory++
	}

	for sub := range b.subs {
		if sub.closed {
			continue
		}
		if sub.dropped > 0 {
			dropEv := StreamEvent{Kind: KindDropped, At: ev.At, Dropped: sub.dropped}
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

// Snapshot devolve uma copia ordenada dos eventos atualmente retidos no ring-buffer.
func (b *StreamBroker) Snapshot() []StreamEvent {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.ring) == 0 {
		return nil
	}
	out := make([]StreamEvent, len(b.ring))
	for i, ev := range b.ring {
		if ev.Progress != nil {
			p := *ev.Progress
			ev.Progress = &p
		}
		out[i] = ev
	}
	return out
}

// DroppedHistory informa quantos eventos antigos foram descartados do ring-buffer.
func (b *StreamBroker) DroppedHistory() uint64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.droppedHistory
}

// Subscribe registra um assinante com buffer proprio e devolve o canal e a funcao de cancelamento.
func (b *StreamBroker) Subscribe(bufSize int) (<-chan StreamEvent, func()) {
	if bufSize <= 0 {
		bufSize = 64
	}
	sub := &streamSub{ch: make(chan StreamEvent, bufSize)}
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

var (
	reKeyValueSecret = regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api[_-]?key|auth[_-]?code|guard[_-]?code|steam[_-]?guard|access[_-]?token|refresh[_-]?token|cookie)\b(\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;'"}\]]+)`)
	reBearerSecret   = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	reAuthHeader     = regexp.MustCompile(`(?i)\bAuthorization\s*:\s*[^\s,;]+(?:\s+[^\s,;]+)?`)
	rePromptPass     = regexp.MustCompile(`(?i)^(\s*password\s*:)(\s*\S.*)$`)
	rePromptGuard    = regexp.MustCompile(`(?i)((?:steam\s+guard|two-factor)\s+code\s*:)(\s*\S.*)$`)
	reOrdAPIKey      = regexp.MustCompile(`\bord_sk_[A-Za-z0-9_-]+\b`)
	reJWT            = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`)
	reInlineLogin    = regexp.MustCompile(`(?i)(\+login\s+\S+)((?:\s+[^+\s]\S*)+)`)

	sensitiveFlags = map[string]bool{
		"+set_steam_guard_code": true,
		"-password":             true,
		"--password":            true,
		"-passwd":               true,
		"--passwd":              true,
		"-token":                true,
		"--token":               true,
		"-secret":               true,
		"--secret":              true,
		"-guard":                true,
		"--guard":               true,
		"--guard-code":          true,
		"--api-key":             true,
		"--apikey":              true,
	}
)

// SanitizeArgs formata argumentos do SteamCMD mascarando senhas, codigos Steam Guard e
// demais valores sensiveis (ADR-05). Mantem apenas o usuario/conta apos +login.
func SanitizeArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		low := strings.ToLower(strings.TrimSpace(arg))

		if low == "+login" {
			out = append(out, arg)
			// Primeiro token apos +login e a conta (ex.: anonymous ou ORD_STEAM_USER);
			// qualquer argumento extra antes do proximo "+..." (senha, Steam Guard) e mascarado.
			pos := 0
			for i+1 < len(args) && !strings.HasPrefix(args[i+1], "+") {
				i++
				if pos == 0 {
					out = append(out, formatArgToken(sanitizeSingleArg(args[i])))
				} else {
					out = append(out, redactedToken)
				}
				pos++
			}
			continue
		}

		if sensitiveFlags[low] {
			out = append(out, arg)
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "+") && !strings.HasPrefix(args[i+1], "-") {
				i++
				out = append(out, redactedToken)
			}
			continue
		}

		out = append(out, formatArgToken(sanitizeSingleArg(arg)))
	}
	return strings.Join(out, " ")
}

func sanitizeSingleArg(arg string) string {
	s := SanitizeLine(arg)
	if idx := strings.IndexByte(s, '='); idx > 0 {
		k := strings.ToLower(strings.TrimLeft(s[:idx], "-+"))
		for _, kw := range []string{"password", "passwd", "pwd", "secret", "token", "guard", "apikey", "api_key", "api-key", "auth", "cookie"} {
			if strings.Contains(k, kw) {
				return s[:idx+1] + redactedToken
			}
		}
	}
	return s
}

func formatArgToken(s string) string {
	if strings.ContainsAny(s, " \t") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

// SanitizeLine remove quebras/controles e mascara senhas, codigos Guard, tokens e segredos (ADR-05).
func SanitizeLine(line string) string {
	if line == "" {
		return ""
	}
	line = strings.ReplaceAll(line, "\r", " ")
	line = strings.ReplaceAll(line, "\n", " ")
	line = strings.TrimSpace(line)
	if line == "" {
		return ""
	}
	out := reBearerSecret.ReplaceAllString(line, "Bearer "+redactedToken)
	out = reAuthHeader.ReplaceAllString(out, "Authorization: "+redactedToken)
	out = reOrdAPIKey.ReplaceAllString(out, redactedToken)
	out = reJWT.ReplaceAllString(out, redactedToken)
	out = reKeyValueSecret.ReplaceAllString(out, "${1}${2}"+redactedToken)
	out = rePromptPass.ReplaceAllString(out, "${1} "+redactedToken)
	out = rePromptGuard.ReplaceAllString(out, "${1} "+redactedToken)
	out = reInlineLogin.ReplaceAllStringFunc(out, func(m string) string {
		sub := reInlineLogin.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		extra := strings.Fields(sub[2])
		masked := make([]string, len(extra))
		for i := range masked {
			masked[i] = redactedToken
		}
		return sub[1] + " " + strings.Join(masked, " ")
	})
	return out
}

// hasLoginSecret indica se args contem mais de um parametro apos +login (ex.: senha/Guard).
func hasLoginSecret(args []string) bool {
	for i := 0; i < len(args); i++ {
		if strings.EqualFold(strings.TrimSpace(args[i]), "+login") {
			count := 0
			for j := i + 1; j < len(args) && !strings.HasPrefix(args[j], "+"); j++ {
				count++
			}
			if count > 1 {
				return true
			}
		}
	}
	return false
}

func inferOperation(args []string) string {
	for _, a := range args {
		switch a {
		case "+workshop_download_item":
			return "download_mod"
		case "+app_update":
			return "deploy"
		case "+app_info_print":
			return "check_server"
		}
	}
	return "steamcmd"
}
