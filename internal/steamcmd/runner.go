// Package steamcmd executa o SteamCMD, interpreta a saida e le os manifestos .acf (spec §4.3, §5.1).
package steamcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
)

const (
	maxCapturedOutputBytes = 4 * 1024 * 1024
	// DefaultIdleTimeout e o tempo maximo sem saida em stdout/stderr antes do watchdog encerrar o SteamCMD (C10).
	DefaultIdleTimeout = 10 * time.Minute
)

// Codigos de falha classificados a partir da saida.
const (
	FailTimeout      = "timeout"       // transitorio
	FailNoConnection = "no_connection" // transitorio
	FailSteamGuard   = "steam_guard_required"
	FailAuthRequired = "auth_required" // sem sessao em cache: o SteamCMD pede a senha
	FailLogin        = "login_failed"
	FailNoSubscribe  = "no_subscription" // a conta nao possui o app
	FailDiskSpace    = "disk_space"
	FailDownload     = "download_failed" // transitorio
	FailUnknown      = "unknown"
)

// Error e uma falha do SteamCMD ja classificada.
type Error struct {
	Code      string
	Line      string // linha da saida que originou a classificacao
	Transient bool
	ExitCode  int
}

func (e *Error) Error() string {
	if e.Line != "" {
		return fmt.Sprintf("steamcmd: %s: %s", e.Code, e.Line)
	}
	return fmt.Sprintf("steamcmd: %s (codigo de saida %d)", e.Code, e.ExitCode)
}

var (
	reProgress = regexp.MustCompile(`progress:\s*([0-9]+(?:\.[0-9]+)?)`)
	failRules  = []struct {
		code      string
		re        *regexp.Regexp
		transient bool
	}{
		// So o que e de fato um pedido de codigo: "Steam Guard code provided." (o SteamCMD aceitou o
		// codigo) NAO pode casar, senao o login e morto no meio e o operador ouve "codigo recusado"
		// (achado na validacao real, spec 15.6).
		{FailSteamGuard, regexp.MustCompile(`(?i)steam guard code:|enter the steam guard|two-factor code:|need two-factor|invalid login auth code|account logon denied`), false},
		{FailAuthRequired, regexp.MustCompile(`(?i)^password:|cached credentials not found|No cached credentials`), false},
		{FailLogin, regexp.MustCompile(`(?i)login failure|invalid password|FAILED login|rate limit exceeded`), false},
		{FailNoSubscribe, regexp.MustCompile(`(?i)no subscription|not owned`), false},
		{FailDiskSpace, regexp.MustCompile(`(?i)not enough disk space|disk write failure`), false},
		{FailTimeout, regexp.MustCompile(`(?i)timeout downloading|timed out`), true},
		{FailNoConnection, regexp.MustCompile(`(?i)no connection|connection.*(lost|failed)|failed to connect`), true},
		{FailDownload, regexp.MustCompile(`(?i)ERROR!.*(download item|failed to install|download failed)`), true},
	}
	reSuccess         = regexp.MustCompile(`(?i)^Success[!.]`)
	rePasswordPrompt  = regexp.MustCompile(`(?i)(?:^|\s)password\s*:$`)
	reGuardPrompt     = regexp.MustCompile(`(?i)(?:steam guard code:|enter the steam guard|two-factor code:)`)
	reWorkshopStart   = regexp.MustCompile(`(?i)downloading item\s+(\d+)`)
	reWorkshopSuccess = regexp.MustCompile(`(?i)^Success\.\s+Downloaded item\s+(\d+)`)
	reWorkshopErr     = regexp.MustCompile(`(?i)ERROR!.*?(?:download(?:ing)?\s+item|item)\s+(\d+)`)
)

// Line e uma linha de saida ja interpretada.
type Line struct {
	Text     string
	Progress float64 // -1 quando a linha nao traz progresso
}

// Runner executa o SteamCMD com retentativas (spec §5.1: backoff 30 s, 60 s, 120 s...).
type Runner struct {
	Path        string
	Retries     int
	RetriesFunc func() int    // opcional: leitura dinamica de retentativas por execucao (thread-safe)
	Backoff     time.Duration // base do backoff; padrao 30 s
	IdleTimeout time.Duration // watchdog de inatividade sem saida; padrao 10 min (C10)
	Stream      *StreamBroker // opcional: streaming sanitizado da saida/comandos (ADR-05)
	Log         *slog.Logger

	mu sync.Mutex // uma execucao por vez (spec §3.3: fila global, um job por vez)
}

func (r *Runner) idleTimeout() time.Duration {
	if r.IdleTimeout > 0 {
		return r.IdleTimeout
	}
	return DefaultIdleTimeout
}

// startProcessGuard associa o processo a um Windows Job Object (KILL_ON_JOB_CLOSE) e inicia o
// watchdog de inatividade e cancelamento de contexto (C10). Chame stop() apos cmd.Wait().
func (r *Runner) startProcessGuard(ctx context.Context, cmd *exec.Cmd, stdout io.Closer) (*procJob, func(), *atomic.Bool, func()) {
	log := r.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	job, err := attachProcessJob(cmd.Process.Pid)
	if err != nil {
		log.Warn("SteamCMD sem Job Object; usando encerramento direto", "pid", cmd.Process.Pid, "err", err)
	}
	var lastActivity atomic.Int64
	lastActivity.Store(time.Now().UnixNano())
	touch := func() { lastActivity.Store(time.Now().UnixNano()) }
	var timedOut atomic.Bool

	killAll := func() {
		job.Terminate()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		if stdout != nil {
			_ = stdout.Close()
		}
	}

	timeout := r.idleTimeout()
	interval := min(timeout/4, 5*time.Second)
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}

	done := make(chan struct{})
	wdDone := make(chan struct{})
	go func() {
		defer close(wdDone)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				killAll()
				return
			case <-t.C:
				idle := time.Since(time.Unix(0, lastActivity.Load()))
				if idle >= timeout {
					timedOut.Store(true)
					log.Warn("SteamCMD encerrado por inatividade (watchdog)", "pid", cmd.Process.Pid, "idle", idle.Round(time.Millisecond), "limit", timeout)
					killAll()
					return
				}
			}
		}
	}()

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			close(done)
			<-wdDone
			job.Close()
		})
	}
	return job, touch, &timedOut, stop
}

func (r *Runner) maxRetries() int {
	n := r.Retries
	if r.RetriesFunc != nil {
		n = r.RetriesFunc()
	}
	if n < 0 {
		return 0
	}
	return n
}

// SetStream associa (ou desliga, com nil) o broker de streaming sanitizado.
func (r *Runner) SetStream(b *StreamBroker) {
	r.mu.Lock()
	r.Stream = b
	r.mu.Unlock()
}

func (r *Runner) publish(ev StreamEvent) {
	if r.Stream == nil {
		return
	}
	r.Stream.Publish(ev)
}

func safeStreamError(err error) string {
	if err == nil {
		return ""
	}
	var se *Error
	if errors.As(err, &se) {
		return fmt.Sprintf("steamcmd: %s (codigo %d)", se.Code, se.ExitCode)
	}
	return SanitizeLine(err.Error())
}

// Args montados pelos comandos abaixo.

// AppUpdateArgs: "+force_install_dir" precisa vir antes do login. O DayZ Server (223350/1042420)
// exige uma conta que tenha o jogo: com "+login anonymous" a Steam responde "No subscription"
// (validacao real, spec 15.6). user e ORD_STEAM_USER, com a sessao ja em cache (ord steam auth).
func AppUpdateArgs(installDir, appID, user string, validate bool) []string {
	a := []string{"+force_install_dir", installDir, "+login", user, "+app_update", appID}
	if validate {
		a = append(a, "validate")
	}
	return append(a, "+quit")
}

// AppInfoArgs le o buildid atual; "+app_info_update 1" e obrigatorio (sem ele o SteamCMD usa cache).
// Usa a conta configurada quando houver (a mesma do app_update); sem ela, anonimo.
func AppInfoArgs(appID, user string) []string {
	if user == "" {
		user = "anonymous"
	}
	return []string{"+login", user, "+app_info_update", "1", "+app_info_print", appID, "+quit"}
}

// Result e o resultado de uma execucao bem-sucedida.
type Result struct {
	Output   string
	Attempts int
}

type stdinAuth struct {
	password  string
	guardCode string
}

// RunOnce executa uma unica vez (sem retentativas), respeitando a mesma trava de Run.
// Nunca publica argumentos nem saida no StreamBroker (ADR-05).
func (r *Runner) RunOnce(ctx context.Context, args []string, onLine func(Line)) (Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out, err := r.once(ctx, args, onLine, false, RunMeta{}, stdinAuth{})
	return Result{Output: out, Attempts: 1}, err
}

// RunLogin executa o login interativo do SteamCMD enviando a senha (e opcionalmente o codigo
// Steam Guard) exclusivamente pelo stdin ao detectar o prompt correspondente, nunca nos argumentos
// de linha de comando (evita exposicao na lista de processos do Windows). Permanece totalmente
// silencioso no StreamBroker e nunca registra credenciais em logs ou erros (ADR-05).
func (r *Runner) RunLogin(ctx context.Context, user, password, guardCode string, onLine func(Line)) (Result, error) {
	if strings.ContainsAny(password, "\r\n") {
		return Result{}, &Error{Code: FailLogin, Line: "senha contem caracteres de quebra de linha invalidos"}
	}
	if strings.ContainsAny(guardCode, "\r\n") {
		return Result{}, &Error{Code: FailSteamGuard, Line: "codigo Steam Guard contem caracteres invalidos"}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out, err := r.once(ctx, LoginArgs(user), onLine, false, RunMeta{}, stdinAuth{password: password, guardCode: guardCode})
	return Result{Output: out, Attempts: 1}, err
}

// Run executa com retentativas para falhas transitorias. onLine recebe cada linha (pode ser nil).
func (r *Runner) Run(ctx context.Context, args []string, onLine func(Line)) (Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	log := r.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	backoff := r.Backoff
	if backoff <= 0 {
		backoff = 30 * time.Second
	}
	meta := RunMetaFromContext(ctx)
	if meta.Operation == "" {
		meta.Operation = inferOperation(args)
	}
	// ADR-05: comandos que contenham senha/Guard apos +login nunca entram no stream.
	emitStream := r.Stream != nil && !hasLoginSecret(args)
	if emitStream {
		r.publish(StreamEvent{
			Kind:      KindCmd,
			JobID:     meta.JobID,
			Operation: meta.Operation,
			Text:      "steamcmd " + SanitizeArgs(args),
		})
	}
	maxRetries := r.maxRetries()
	var last error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			wait := backoff << (attempt - 1)
			log.Warn("SteamCMD falhou; nova tentativa", "attempt", attempt+1, "wait", wait, "err", last)
			if emitStream {
				r.publish(StreamEvent{
					Kind:      KindStatus,
					JobID:     meta.JobID,
					Operation: meta.Operation,
					Text:      fmt.Sprintf("nova tentativa %d/%d em %s (%s)", attempt+1, maxRetries+1, wait, safeStreamError(last)),
				})
			}
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				if emitStream {
					r.publish(StreamEvent{Kind: KindError, JobID: meta.JobID, Operation: meta.Operation, Text: "execucao cancelada"})
				}
				return Result{}, ctx.Err()
			case <-t.C:
			}
		}
		out, err := r.once(ctx, args, onLine, emitStream, meta, stdinAuth{})
		if err == nil {
			if emitStream {
				r.publish(StreamEvent{
					Kind:      KindStatus,
					JobID:     meta.JobID,
					Operation: meta.Operation,
					Text:      fmt.Sprintf("concluido (%d tentativa(s))", attempt+1),
				})
			}
			return Result{Output: out, Attempts: attempt + 1}, nil
		}
		last = err
		var se *Error
		if ctx.Err() != nil || !errors.As(err, &se) || !se.Transient {
			if emitStream {
				r.publish(StreamEvent{Kind: KindError, JobID: meta.JobID, Operation: meta.Operation, Text: safeStreamError(err)})
			}
			return Result{Output: out, Attempts: attempt + 1}, err
		}
	}
	if emitStream {
		r.publish(StreamEvent{Kind: KindError, JobID: meta.JobID, Operation: meta.Operation, Text: safeStreamError(last)})
	}
	return Result{Attempts: maxRetries + 1}, last
}

func (r *Runner) once(ctx context.Context, args []string, onLine func(Line), emitStream bool, meta RunMeta, auth stdinAuth) (string, error) {
	cmd := exec.CommandContext(ctx, r.Path, args...) //nolint:gosec // o caminho vem de ORD_STEAMCMD_PATH e os argumentos sao montados aqui
	cmd.Env = proc.FilteredEnv(os.Environ())
	cmd.WaitDelay = 10 * time.Second
	var stdin io.WriteCloser
	if auth.password != "" || auth.guardCode != "" {
		var serr error
		stdin, serr = cmd.StdinPipe()
		if serr != nil {
			return "", fmt.Errorf("steamcmd: abrindo stdin: %w", serr)
		}
		defer func() { _ = stdin.Close() }()
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("steamcmd: iniciando %s: %w", r.Path, err)
	}
	job, touch, idleTimedOut, stopGuard := r.startProcessGuard(ctx, cmd, stdout)
	defer stopGuard()
	// Instalacoes e downloads terminam com "Success"; consultas (app_info_print) nao.
	// Apenas +app_info_print precisa reter a saida completa para o parser VDF (evita pico de RAM em downloads).
	needSuccess := false
	captureOutput := slices.Contains(args, "+app_info_print")
	for _, a := range args {
		if a == "+app_update" || a == "+workshop_download_item" {
			needSuccess = true
		}
	}

	var all strings.Builder
	var fail *Error
	success := false
	passwordSent := false
	guardSent := false
	sawCachedMissing := false

	scrubAuth := func(s string) string {
		if auth.password != "" {
			s = strings.ReplaceAll(s, auth.password, redactedToken)
		}
		if len(auth.guardCode) >= 3 {
			s = strings.ReplaceAll(s, auth.guardCode, redactedToken)
		}
		return s
	}

	tryAnswerPrompt := func(text string) bool {
		if stdin == nil {
			return false
		}
		trimmed := strings.TrimSpace(text)
		if auth.password != "" && !passwordSent && rePasswordPrompt.MatchString(trimmed) {
			passwordSent = true
			if _, werr := io.WriteString(stdin, auth.password+"\n"); werr != nil {
				fail = &Error{Code: FailAuthRequired, Line: "falha ao enviar credencial via stdin"}
				return false
			}
			touch()
			return true
		}
		if auth.guardCode != "" && !guardSent && reGuardPrompt.MatchString(trimmed) {
			guardSent = true
			if _, werr := io.WriteString(stdin, auth.guardCode+"\n"); werr != nil {
				fail = &Error{Code: FailSteamGuard, Line: "falha ao enviar codigo Steam Guard via stdin"}
				return false
			}
			touch()
			return true
		}
		return false
	}

	handle := func(text string) {
		text = scrubAuth(strings.TrimSpace(text))
		if text == "" {
			return
		}
		if tryAnswerPrompt(text) {
			return
		}
		if captureOutput && all.Len()+len(text)+1 <= maxCapturedOutputBytes {
			all.WriteString(text)
			all.WriteByte('\n')
		}
		l := Line{Text: text, Progress: -1}
		if m := reProgress.FindStringSubmatch(text); m != nil {
			l.Progress, _ = strconv.ParseFloat(m[1], 64)
		}
		if reSuccess.MatchString(text) {
			success = true
		}
		if fail == nil {
			if f := classify(text); f != nil {
				if f.Code == FailAuthRequired && auth.password != "" && !passwordSent {
					sawCachedMissing = true
				} else {
					fail = f
				}
			}
		}
		if emitStream {
			var prog *float64
			if l.Progress >= 0 {
				p := l.Progress
				prog = &p
			}
			r.publish(StreamEvent{
				Kind:      KindStdout,
				JobID:     meta.JobID,
				Operation: meta.Operation,
				Text:      text,
				Progress:  prog,
			})
		}
		if onLine != nil {
			onLine(l)
		}
	}

	// Leitura manual em vez de bufio.Scanner: os prompts de senha e Steam Guard chegam sem quebra
	// de linha e o SteamCMD fica esperando no stdin; precisamos ver a linha incompleta.
	buf := make([]byte, 32*1024)
	var pending []byte
	for {
		n, rerr := stdout.Read(buf)
		if n > 0 {
			touch()
		}
		pending = append(pending, buf[:n]...)
		for {
			i := indexEOL(pending)
			if i < 0 {
				break
			}
			handle(string(pending[:i]))
			pending = pending[i+1:]
		}
		if fail == nil && len(pending) > 0 {
			trimmed := strings.TrimSpace(string(pending))
			if tryAnswerPrompt(trimmed) {
				pending = nil
			} else if f := classify(trimmed); f != nil && isPrompt(f.Code) {
				if f.Code != FailAuthRequired || auth.password == "" || passwordSent {
					handle(string(pending))
					pending = nil
				}
			}
		}
		if fail != nil && isPrompt(fail.Code) {
			job.Terminate()
			_ = cmd.Process.Kill()
			break
		}
		if rerr != nil {
			handle(string(pending))
			break
		}
	}
	if stdin != nil {
		_ = stdin.Close()
	}
	_, _ = io.Copy(io.Discard, stdout)
	err = cmd.Wait()
	stopGuard()
	out := all.String()
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if idleTimedOut.Load() {
		return out, &Error{
			Code:      FailTimeout,
			Line:      fmt.Sprintf("watchdog de inatividade: sem saida por %s", r.idleTimeout()),
			Transient: true,
			ExitCode:  exitCode(err),
		}
	}
	if fail != nil {
		fail.ExitCode = exitCode(err)
		return out, fail
	}
	if err != nil && sawCachedMissing && !passwordSent {
		return out, &Error{Code: FailAuthRequired, ExitCode: exitCode(err), Transient: false}
	}
	if err != nil || (needSuccess && !success) {
		return out, &Error{Code: FailUnknown, ExitCode: exitCode(err), Transient: false}
	}
	return out, nil
}

func indexEOL(b []byte) int {
	for i, c := range b {
		if c == '\n' || c == '\r' {
			return i
		}
	}
	return -1
}
func classify(line string) *Error {
	for _, r := range failRules {
		if r.re.MatchString(line) {
			return &Error{Code: r.code, Line: line, Transient: r.transient}
		}
	}
	return nil
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return 0
}

// isPrompt: o SteamCMD fica esperando entrada no stdin; o processo e encerrado na hora.
func isPrompt(code string) bool { return code == FailSteamGuard || code == FailAuthRequired }

func isSessionOrDiskFatal(code string) bool {
	switch code {
	case FailSteamGuard, FailAuthRequired, FailLogin, FailNoSubscribe, FailDiskSpace:
		return true
	default:
		return false
	}
}

// WorkshopBatchResult resume uma execucao unica do SteamCMD com multiplos +workshop_download_item.
type WorkshopBatchResult struct {
	Succeeded  map[string]bool   // workshop_id -> download confirmado com "Success. Downloaded item"
	ItemErrors map[string]*Error // workshop_id -> falha isolada reportada para aquele item
	Fatal      *Error            // falha global de sessao, espaco em disco ou encerramento anormal
}

// RunWorkshopBatch executa multiplos +workshop_download_item em uma unica autenticacao/invocacao
// do SteamCMD sem reter stdout completo em RAM (captureOutput=false). Roteia eventos do StreamBroker
// para o job_id correspondente ao item corrente e reporta progresso/falhas por item.
func (r *Runner) RunWorkshopBatch(
	ctx context.Context,
	args []string,
	jobIDByWorkshopID map[string]string,
	onProgress func(workshopID string, pct float64),
) (WorkshopBatchResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	res := WorkshopBatchResult{
		Succeeded:  map[string]bool{},
		ItemErrors: map[string]*Error{},
	}
	meta := RunMetaFromContext(ctx)
	if meta.Operation == "" {
		meta.Operation = "download_mod_batch"
	}
	// ADR-05: comandos que contenham senha/Guard apos +login nunca entram no stream.
	emitStream := r.Stream != nil && !hasLoginSecret(args)
	if emitStream {
		r.publish(StreamEvent{
			Kind:      KindCmd,
			JobID:     meta.JobID,
			Operation: meta.Operation,
			Text:      "steamcmd " + SanitizeArgs(args),
		})
	}

	cmd := exec.CommandContext(ctx, r.Path, args...) //nolint:gosec // o caminho vem de ORD_STEAMCMD_PATH e os argumentos sao montados aqui
	cmd.Env = proc.FilteredEnv(os.Environ())
	cmd.WaitDelay = 10 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return res, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return res, fmt.Errorf("steamcmd: iniciando %s: %w", r.Path, err)
	}
	job, touch, idleTimedOut, stopGuard := r.startProcessGuard(ctx, cmd, stdout)
	defer stopGuard()

	currentID := ""
	var fatal *Error
	handle := func(text string) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		if m := reWorkshopStart.FindStringSubmatch(text); m != nil {
			currentID = m[1]
		}
		if m := reWorkshopSuccess.FindStringSubmatch(text); m != nil {
			currentID = m[1]
			res.Succeeded[m[1]] = true
			if onProgress != nil {
				onProgress(m[1], 100)
			}
		}
		progVal := -1.0
		if m := reProgress.FindStringSubmatch(text); m != nil {
			progVal, _ = strconv.ParseFloat(m[1], 64)
			if currentID != "" && onProgress != nil {
				onProgress(currentID, progVal)
			}
		}
		if f := classify(text); f != nil {
			if isSessionOrDiskFatal(f.Code) {
				if fatal == nil {
					fatal = f
				}
			} else {
				itemID := currentID
				if m := reWorkshopErr.FindStringSubmatch(text); m != nil {
					itemID = m[1]
				}
				if itemID != "" {
					if _, exists := res.ItemErrors[itemID]; !exists {
						res.ItemErrors[itemID] = f
					}
				} else if fatal == nil {
					fatal = f
				}
			}
		}
		if emitStream {
			var prog *float64
			if progVal >= 0 {
				p := progVal
				prog = &p
			}
			jobID := meta.JobID
			if currentID != "" {
				if jid := jobIDByWorkshopID[currentID]; jid != "" {
					jobID = jid
				}
			}
			r.publish(StreamEvent{
				Kind:      KindStdout,
				JobID:     jobID,
				Operation: meta.Operation,
				Text:      text,
				Progress:  prog,
			})
		}
	}

	buf := make([]byte, 32*1024)
	var pending []byte
	for {
		n, rerr := stdout.Read(buf)
		if n > 0 {
			touch()
		}
		pending = append(pending, buf[:n]...)
		for {
			i := indexEOL(pending)
			if i < 0 {
				break
			}
			handle(string(pending[:i]))
			pending = pending[i+1:]
		}
		if fatal == nil && len(pending) > 0 {
			if f := classify(strings.TrimSpace(string(pending))); f != nil && isPrompt(f.Code) {
				handle(string(pending))
				pending = nil
			}
		}
		if fatal != nil && isPrompt(fatal.Code) {
			job.Terminate()
			_ = cmd.Process.Kill()
			break
		}
		if rerr != nil {
			handle(string(pending))
			break
		}
	}
	_, _ = io.Copy(io.Discard, stdout)
	err = cmd.Wait()
	stopGuard()
	if ctx.Err() != nil {
		if emitStream {
			r.publish(StreamEvent{Kind: KindError, JobID: meta.JobID, Operation: meta.Operation, Text: "execucao cancelada"})
		}
		return res, ctx.Err()
	}
	if idleTimedOut.Load() {
		res.Fatal = &Error{
			Code:      FailTimeout,
			Line:      fmt.Sprintf("watchdog de inatividade: sem saida por %s", r.idleTimeout()),
			Transient: true,
			ExitCode:  exitCode(err),
		}
		if emitStream {
			r.publish(StreamEvent{Kind: KindError, JobID: meta.JobID, Operation: meta.Operation, Text: safeStreamError(res.Fatal)})
		}
		return res, res.Fatal
	}
	if fatal != nil {
		fatal.ExitCode = exitCode(err)
		res.Fatal = fatal
		if emitStream {
			r.publish(StreamEvent{Kind: KindError, JobID: meta.JobID, Operation: meta.Operation, Text: safeStreamError(fatal)})
		}
		return res, fatal
	}
	if err != nil && len(res.Succeeded) == 0 && len(res.ItemErrors) == 0 {
		res.Fatal = &Error{Code: FailUnknown, ExitCode: exitCode(err), Transient: true}
		if emitStream {
			r.publish(StreamEvent{Kind: KindError, JobID: meta.JobID, Operation: meta.Operation, Text: safeStreamError(res.Fatal)})
		}
		return res, res.Fatal
	}
	if emitStream {
		r.publish(StreamEvent{
			Kind:      KindStatus,
			JobID:     meta.JobID,
			Operation: meta.Operation,
			Text:      fmt.Sprintf("lote concluido (%d ok, %d falha(s))", len(res.Succeeded), len(res.ItemErrors)),
		})
	}
	return res, nil
}

// WorkshopDownloadArgs baixa um item no cache (spec §4.3). Usa a sessao em cache do usuario.
func WorkshopDownloadArgs(cacheDir, user, workshopID string) []string {
	return []string{"+force_install_dir", cacheDir, "+login", user, "+workshop_download_item", "221100", workshopID, "validate", "+quit"}
}

// WorkshopDownloadBatchArgs baixa multiplos itens do Workshop numa unica sessao/autenticacao do SteamCMD.
func WorkshopDownloadBatchArgs(cacheDir, user string, workshopIDs []string) []string {
	args := make([]string, 0, 5+len(workshopIDs)*4)
	args = append(args, "+force_install_dir", cacheDir, "+login", user)
	for _, id := range workshopIDs {
		args = append(args, "+workshop_download_item", "221100", id, "validate")
	}
	return append(args, "+quit")
}

// LoginArgs monta os argumentos de login interativo (ord steam auth) sem senha nem codigo
// Steam Guard na linha de comando: as credenciais sao enviadas pelo stdin em Runner.RunLogin.
func LoginArgs(user string) []string {
	return []string{"+login", user, "+quit"}
}
