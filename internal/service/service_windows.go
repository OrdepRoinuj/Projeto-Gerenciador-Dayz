//go:build windows

// Package service integra o ordd ao Service Control Manager do Windows (spec §3.2, §3.6).
package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// Name e o nome do servico; a conta virtual correspondente e NT SERVICE\ToxicLoopZDaemon.
const Name = "ToxicLoopZDaemon"

// Account e a conta virtual do servico (nunca LocalSystem, spec §3.6).
const Account = `NT SERVICE\` + Name

// IsService informa se o processo foi iniciado pelo SCM.
func IsService() (bool, error) { return svc.IsWindowsService() }

// Body e o daemon em si: roda ate ctx acabar.
type Body func(ctx context.Context) error

// PreShutdown desliga as instancias graciosamente; chamado quando o Windows vai desligar.
type PreShutdown func(ctx context.Context)

// DefaultStopTimeout e o prazo duro para o encerramento gracioso no Stop/Shutdown (M2).
const DefaultStopTimeout = 20 * time.Second

// RestartSelfTimeout e a janela maxima de espera/retentativa para subir o servico no restart-self (M2).
const RestartSelfTimeout = 120 * time.Second

const (
	serviceDisplayName = "ToxicLoopZ Daemon"
	serviceDescription = "Gerenciador de servidores DayZ — ORD Modding"
)

// RunOptions configura a execucao do daemon sob o SCM do Windows.
type RunOptions struct {
	Body          Body
	Drain         func()
	PreShutdown   PreShutdown
	Timeout       time.Duration
	StopTimeout   time.Duration
	OnStopTimeout func()
}

// Run entrega o processo ao SCM. drain (opcional) e chamado no PRESHUTDOWN antes de pre.
func Run(body Body, pre PreShutdown, preshutdownTimeout time.Duration, drain ...func()) error {
	var drainFn func()
	if len(drain) > 0 {
		drainFn = drain[0]
	}
	return RunWithOptions(RunOptions{
		Body:        body,
		Drain:       drainFn,
		PreShutdown: pre,
		Timeout:     preshutdownTimeout,
		StopTimeout: DefaultStopTimeout,
	})
}

// RunWithOptions entrega o processo ao SCM com opcoes completas de StopTimeout e OnStopTimeout (M2).
func RunWithOptions(opt RunOptions) error {
	return svc.Run(Name, &Handler{
		Body:          opt.Body,
		Drain:         opt.Drain,
		PreShutdown:   opt.PreShutdown,
		Timeout:       opt.Timeout,
		StopTimeout:   opt.StopTimeout,
		OnStopTimeout: opt.OnStopTimeout,
	})
}

// Handler implementa svc.Handler. Exportado para os testes chamarem Execute com canais falsos.
type Handler struct {
	Body          Body
	Drain         func() // opcional: entra em drenagem antes de PreShutdown (C1)
	PreShutdown   PreShutdown
	Timeout       time.Duration // ORD_SHUTDOWN_TIMEOUT_SEC + 30 s
	StopTimeout   time.Duration // prazo duro para encerramento gracioso no Stop/Shutdown; padrao 20 s (M2)
	Tick          time.Duration // intervalo do StopPending; padrao 3 s (spec: <= 5 s)
	OnStopTimeout func()        // opcional: log e fechamento seguro do banco antes da saida forcada (M2)
	ExitFn        func(int)     // opcional: padrao os.Exit (injetavel em testes)
}

const accepts = svc.AcceptStop | svc.AcceptPreShutdown

// Execute segue o protocolo do SCM. Stop encerra so o daemon (as instancias continuam);
// PreShutdown para as instancias antes, reportando StopPending com CheckPoint crescente.
func (h *Handler) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	tick := h.Tick
	if tick <= 0 {
		tick = 3 * time.Second
	}
	stopTimeout := h.StopTimeout
	if stopTimeout <= 0 {
		stopTimeout = DefaultStopTimeout
	}
	exitFn := h.ExitFn
	if exitFn == nil {
		exitFn = os.Exit
	}
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.Body(ctx) }()
	status <- svc.Status{State: svc.Running, Accepts: accepts}

	stopPending := func(checkpoint uint32, hint time.Duration) {
		status <- svc.Status{State: svc.StopPending, CheckPoint: checkpoint, WaitHint: uint32(hint / time.Millisecond)}
	}
	finish := func() (bool, uint32) {
		cancel()
		cp := uint32(1)
		t := time.NewTicker(tick)
		defer t.Stop()
		deadline := time.NewTimer(stopTimeout)
		defer deadline.Stop()
		for {
			select {
			case err := <-done:
				if err != nil {
					return true, 1
				}
				return false, 0
			case <-t.C:
				cp++
				stopPending(cp, 2*tick)
			case <-deadline.C:
				if h.OnStopTimeout != nil {
					h.OnStopTimeout()
				}
				exitFn(1)
				return true, 1
			}
		}
	}

	for {
		select {
		case err := <-done:
			// O daemon terminou sozinho (erro fatal): o SCM aplica a politica de recuperacao.
			if err != nil {
				return true, 1
			}
			return false, 0
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				stopPending(1, 2*tick)
				return finish()
			case svc.PreShutdown:
				stopPending(1, h.Timeout)
				if h.Drain != nil {
					h.Drain()
				}
				pctx, pcancel := context.WithTimeout(context.Background(), h.Timeout)
				pdone := make(chan struct{})
				go func() { h.PreShutdown(pctx); close(pdone) }()
				cp := uint32(1)
				t := time.NewTicker(tick)
			wait:
				for {
					select {
					case <-pdone:
						break wait
					case <-t.C:
						cp++
						stopPending(cp, 2*tick)
					}
				}
				t.Stop()
				pcancel()
				return finish()
			}
		}
	}
}

// Install registra o servico com a conta virtual, inicio automatico, PRESHUTDOWN e DACL minima
// de restart-self (spec §3.6). Exige um console elevado.
// ErrAlreadyInstalled indica que o servico ja existe ("service install" de novo vira reparo).
var ErrAlreadyInstalled = errors.New("service: ja esta instalado")

var (
	advapi32                       = windows.NewLazySystemDLL("advapi32.dll")
	procQueryServiceObjectSecurity = advapi32.NewProc("QueryServiceObjectSecurity")
	procSetServiceObjectSecurity   = advapi32.NewProc("SetServiceObjectSecurity")
)

const selfRestartAccessMask = windows.ACCESS_MASK(windows.SERVICE_START | windows.SERVICE_STOP | windows.SERVICE_QUERY_STATUS)

type scmService interface {
	Config() (mgr.Config, error)
	UpdateConfig(mgr.Config) error
	SetPreshutdownTimeout(time.Duration) error
	ApplySelfRestartDACL() error
	SetRecoveryActions([]mgr.RecoveryAction, uint32) error
	Delete() error
	Close() error
}

type scmManager interface {
	OpenService(name string) (scmService, error)
	CreateService(name, exepath string, c mgr.Config, args ...string) (scmService, error)
	Disconnect() error
}

type realSCMService struct{ s *mgr.Service }

func (r *realSCMService) Config() (mgr.Config, error)     { return r.s.Config() }
func (r *realSCMService) UpdateConfig(c mgr.Config) error { return r.s.UpdateConfig(c) }
func (r *realSCMService) SetPreshutdownTimeout(d time.Duration) error {
	return setPreshutdownTimeout(r.s.Handle, d)
}
func (r *realSCMService) ApplySelfRestartDACL() error { return ApplySelfRestartDACL(r.s.Handle) }
func (r *realSCMService) SetRecoveryActions(a []mgr.RecoveryAction, resetPeriod uint32) error {
	return r.s.SetRecoveryActions(a, resetPeriod)
}
func (r *realSCMService) Delete() error { return r.s.Delete() }
func (r *realSCMService) Close() error  { return r.s.Close() }

type realSCMManager struct{ m *mgr.Mgr }

func (r *realSCMManager) OpenService(name string) (scmService, error) {
	s, err := r.m.OpenService(name)
	if err != nil {
		return nil, err
	}
	return &realSCMService{s: s}, nil
}

func (r *realSCMManager) CreateService(name, exepath string, c mgr.Config, args ...string) (scmService, error) {
	s, err := r.m.CreateService(name, exepath, c, args...)
	if err != nil {
		return nil, err
	}
	return &realSCMService{s: s}, nil
}

func (r *realSCMManager) Disconnect() error { return r.m.Disconnect() }

func connectRealSCM() (scmManager, error) {
	m, err := mgr.Connect()
	if err != nil {
		return nil, err
	}
	return &realSCMManager{m: m}, nil
}

func buildServiceBinaryPath(exe string, args []string) string {
	cmd := make([]string, 0, 1+len(args))
	cmd = append(cmd, exe)
	cmd = append(cmd, args...)
	return windows.ComposeCommandLine(cmd)
}

func defaultRecoveryActions() []mgr.RecoveryAction {
	return []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
		{Type: mgr.ServiceRestart, Delay: time.Minute},
	}
}

func Install(exe string, args []string, preshutdown time.Duration) error {
	return installWithSCM(connectRealSCM, exe, args, preshutdown)
}

func installWithSCM(connect func() (scmManager, error), exe string, args []string, preshutdown time.Duration) error {
	m, err := connect()
	if err != nil {
		return fmt.Errorf("service: conectando ao SCM (precisa de console elevado): %w", err)
	}
	defer func() { _ = m.Disconnect() }()
	if s, err := m.OpenService(Name); err == nil {
		defer func() { _ = s.Close() }()
		cur, err := s.Config()
		if err != nil {
			return fmt.Errorf("service: lendo configuracao existente de %s: %w", Name, err)
		}
		if cur.ServiceType == 0 {
			cur.ServiceType = windows.SERVICE_WIN32_OWN_PROCESS
		}
		if cur.SidType == windows.SERVICE_SID_TYPE_NONE {
			cur.SidType = windows.SERVICE_SID_TYPE_UNRESTRICTED
		}
		cur.DisplayName = serviceDisplayName
		cur.Description = serviceDescription
		cur.StartType = mgr.StartAutomatic
		cur.BinaryPathName = buildServiceBinaryPath(exe, args)
		cur.ServiceStartName = Account
		cur.Password = ""
		if err := s.UpdateConfig(cur); err != nil {
			return fmt.Errorf("service: atualizando configuracao de %s: %w", Name, err)
		}
		if err := s.SetPreshutdownTimeout(preshutdown); err != nil {
			return err
		}
		if err := s.ApplySelfRestartDACL(); err != nil {
			return fmt.Errorf("service: reparando DACL de restart-self: %w", err)
		}
		_ = s.SetRecoveryActions(defaultRecoveryActions(), 86400)
		return fmt.Errorf("%w: %s", ErrAlreadyInstalled, Name)
	}
	s, err := m.CreateService(Name, exe, mgr.Config{
		DisplayName:      serviceDisplayName,
		Description:      serviceDescription,
		StartType:        mgr.StartAutomatic,
		ServiceStartName: Account,
	}, args...)
	if err != nil {
		return fmt.Errorf("service: criando: %w", err)
	}
	defer func() { _ = s.Close() }()
	if err := s.SetPreshutdownTimeout(preshutdown); err != nil {
		_ = s.Delete()
		return err
	}
	if err := s.ApplySelfRestartDACL(); err != nil {
		_ = s.Delete()
		return err
	}
	// Reinicia o daemon se ele cair (as instancias seguem rodando de qualquer forma).
	_ = s.SetRecoveryActions(defaultRecoveryActions(), 86400)
	return nil
}

// ApplySelfRestartDACL le a DACL atual do servico via QueryServiceObjectSecurity e faz merge
// idempotente da ACE (SERVICE_START | SERVICE_STOP | SERVICE_QUERY_STATUS) para
// NT SERVICE\ToxicLoopZDaemon, preservando intactas as ACEs existentes (SYSTEM, Administrators, etc.).
func ApplySelfRestartDACL(h windows.Handle) error {
	oldDACL, buf, err := readServiceDACL(h)
	if err != nil {
		return err
	}
	sid, _, _, err := windows.LookupSID("", Account)
	if err != nil {
		runtime.KeepAlive(buf)
		return fmt.Errorf("service: resolvendo SID de %s: %w", Account, err)
	}
	// windows.ACLFromEntries chama LocalFree no ACL Win32 internamente e devolve um *windows.ACL
	// alocado no heap do Go (nao deve passar por LocalFree).
	newDACL, err := mergeSelfRestartDACL(oldDACL, sid)
	runtime.KeepAlive(buf) // mantem buf vivo enquanto oldDACL aponta para dentro dele
	if err != nil {
		return err
	}

	sd, err := windows.NewSecurityDescriptor()
	if err != nil {
		return fmt.Errorf("service: criando security descriptor: %w", err)
	}
	if err := sd.SetDACL(newDACL, true, false); err != nil {
		return fmt.Errorf("service: definindo DACL no descriptor: %w", err)
	}
	r, _, e := procSetServiceObjectSecurity.Call(
		uintptr(h),
		uintptr(windows.DACL_SECURITY_INFORMATION),
		uintptr(unsafe.Pointer(sd)),
	)
	runtime.KeepAlive(newDACL)
	runtime.KeepAlive(sd)
	if r == 0 {
		return fmt.Errorf("service: SetServiceObjectSecurity: %w", e)
	}
	return nil
}

func readServiceDACL(h windows.Handle) (*windows.ACL, []byte, error) {
	var needed uint32
	r, _, e := procQueryServiceObjectSecurity.Call(
		uintptr(h),
		uintptr(windows.DACL_SECURITY_INFORMATION),
		0,
		0,
		uintptr(unsafe.Pointer(&needed)),
	)
	if r == 0 && !errors.Is(e, windows.ERROR_INSUFFICIENT_BUFFER) {
		return nil, nil, fmt.Errorf("service: QueryServiceObjectSecurity (size): %w", e)
	}
	if needed == 0 {
		return nil, nil, errors.New("service: QueryServiceObjectSecurity retornou tamanho 0")
	}
	buf := make([]byte, needed)
	r, _, e = procQueryServiceObjectSecurity.Call(
		uintptr(h),
		uintptr(windows.DACL_SECURITY_INFORMATION),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(needed),
		uintptr(unsafe.Pointer(&needed)),
	)
	if r == 0 {
		return nil, nil, fmt.Errorf("service: QueryServiceObjectSecurity: %w", e)
	}
	sd := (*windows.SECURITY_DESCRIPTOR)(unsafe.Pointer(&buf[0]))
	dacl, _, err := sd.DACL()
	if err != nil {
		return nil, nil, fmt.Errorf("service: lendo DACL do descriptor: %w", err)
	}
	return dacl, buf, nil
}

// mergeSelfRestartDACL faz merge idempotente da ACE minima de restart-self na DACL existente.
// Retorna um *windows.ACL no heap do Go (windows.ACLFromEntries ja libera o ponteiro Win32 via LocalFree).
func mergeSelfRestartDACL(oldDACL *windows.ACL, trusteeSID *windows.SID) (*windows.ACL, error) {
	entries := []windows.EXPLICIT_ACCESS{{
		AccessPermissions: selfRestartAccessMask,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(trusteeSID),
		},
	}}
	merged, err := windows.ACLFromEntries(entries, oldDACL)
	if err != nil {
		return nil, fmt.Errorf("service: merge DACL de restart-self: %w", err)
	}
	return merged, nil
}

type preshutdownInfo struct{ timeout uint32 }

// setPreshutdownTimeout grava SERVICE_CONFIG_PRESHUTDOWN_INFO; o padrao do Windows e curto demais.
func setPreshutdownTimeout(h windows.Handle, d time.Duration) error {
	info := preshutdownInfo{timeout: uint32(d / time.Millisecond)}
	if err := windows.ChangeServiceConfig2(h, windows.SERVICE_CONFIG_PRESHUTDOWN_INFO, (*byte)(unsafe.Pointer(&info))); err != nil {
		return fmt.Errorf("service: definindo PRESHUTDOWN de %s: %w", d, err)
	}
	return nil
}

// Uninstall para (se preciso) e remove o servico. As instancias nao sao afetadas.
func Uninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service: conectando ao SCM (precisa de console elevado): %w", err)
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService(Name)
	if err != nil {
		return fmt.Errorf("service: %s nao esta instalado", Name)
	}
	defer func() { _ = s.Close() }()
	if st, err := s.Query(); err == nil && st.State != svc.Stopped {
		_, _ = s.Control(svc.Stop)
	}
	return s.Delete()
}

// Status descreve o servico instalado.
type Status struct {
	Installed   bool
	State       string
	StartType   string
	Account     string
	Binary      string
	Preshutdown time.Duration
}

// Query le o estado do servico.
func Query() (Status, error) {
	hSCM, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return Status{}, fmt.Errorf("service: abrindo SCM: %w", err)
	}
	m := &mgr.Mgr{Handle: hSCM}
	defer func() { _ = m.Disconnect() }()
	namePtr, err := windows.UTF16PtrFromString(Name)
	if err != nil {
		return Status{}, err
	}
	hSvc, err := windows.OpenService(hSCM, namePtr, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return Status{Installed: false}, nil
		}
		// Fallback caso o usuario tenha apenas SERVICE_QUERY_STATUS (ex.: conta virtual via DACL minima).
		hSvc, err = windows.OpenService(hSCM, namePtr, windows.SERVICE_QUERY_STATUS)
		if err != nil {
			if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
				return Status{Installed: false}, nil
			}
			if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				return Status{Installed: true, State: "unknown"}, nil
			}
			return Status{}, fmt.Errorf("service: abrindo %s: %w", Name, err)
		}
	}
	s := &mgr.Service{Name: Name, Handle: hSvc}
	defer func() { _ = s.Close() }()
	out := Status{Installed: true}
	if st, err := s.Query(); err == nil {
		out.State = stateName(st.State)
	}
	if c, err := s.Config(); err == nil {
		out.Account, out.Binary = c.ServiceStartName, c.BinaryPathName
		out.StartType = startTypeName(c.StartType)
	}
	return out, nil
}

// Stop solicita parada limpa do servico no SCM (instancias DayZ continuam rodando).
func Stop() error {
	s, closeFn, err := openForControl(windows.SERVICE_STOP | windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return err
	}
	defer closeFn()
	st, err := s.Query()
	if err == nil && st.State == svc.Stopped {
		return nil
	}
	if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
		return fmt.Errorf("service: parando %s: %w", Name, err)
	}
	return nil
}

type restartService interface {
	Query() (svc.Status, error)
	Control(c svc.Cmd) (svc.Status, error)
	Start(args ...string) error
}

// RestartSelf solicita parada limpa do servico no SCM, aguarda SERVICE_STOPPED e o termino real
// de waitPID (se > 0), e retenta Start() dentro da janela de 120 s (spec §3.2, M2).
func RestartSelf(waitPID int) error {
	s, closeFn, err := openForControl(windows.SERVICE_START | windows.SERVICE_STOP | windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return err
	}
	defer closeFn()
	return restartSelfWith(s, waitPID, waitProcessExit, RestartSelfTimeout, 250*time.Millisecond, time.Second)
}

func restartSelfWith(s restartService, waitPID int, waitProc func(int, time.Duration) error, timeout, pollInterval, retryDelay time.Duration) error {
	if timeout <= 0 {
		timeout = RestartSelfTimeout
	}
	if pollInterval <= 0 {
		pollInterval = 250 * time.Millisecond
	}
	if retryDelay <= 0 {
		retryDelay = time.Second
	}

	st, err := s.Query()
	if err == nil && st.State != svc.Stopped {
		if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) && !errors.Is(err, windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL) {
			return fmt.Errorf("service: solicitando parada de %s: %w", Name, err)
		}
	}

	deadline := time.Now().Add(timeout)
	for {
		st, err = s.Query()
		if err != nil {
			return fmt.Errorf("service: consultando estado de %s: %w", Name, err)
		}
		if st.State == svc.Stopped {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("service: timeout (%s) aguardando %s parar (estado: %s)", timeout, Name, stateName(st.State))
		}
		time.Sleep(pollInterval)
	}

	if waitPID > 0 {
		rem := time.Until(deadline)
		minWait := 5 * time.Second
		if timeout < minWait {
			minWait = timeout
		}
		if rem < minWait {
			rem = minWait
		}
		if err := waitProc(waitPID, rem); err != nil {
			return err
		}
	}

	var startErr error
	attempts := 0
	for {
		attempts++
		startErr = s.Start()
		if startErr == nil || errors.Is(startErr, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return nil
		}
		if attempts >= 3 && !time.Now().Before(deadline) {
			break
		}
		time.Sleep(retryDelay)
	}
	return fmt.Errorf("service: iniciando %s apos %d tentativas (janela %s): %w", Name, attempts, timeout, startErr)
}

func openForControl(access uint32) (*mgr.Service, func(), error) {
	hSCM, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, nil, fmt.Errorf("service: conectando ao SCM: %w", err)
	}
	namePtr, err := windows.UTF16PtrFromString(Name)
	if err != nil {
		_ = windows.CloseServiceHandle(hSCM)
		return nil, nil, err
	}
	hSvc, err := windows.OpenService(hSCM, namePtr, access)
	if err != nil {
		_ = windows.CloseServiceHandle(hSCM)
		return nil, nil, fmt.Errorf("service: abrindo %s: %w", Name, err)
	}
	s := &mgr.Service{Name: Name, Handle: hSvc}
	closeFn := func() {
		_ = s.Close()
		_ = windows.CloseServiceHandle(hSCM)
	}
	return s, closeFn, nil
}

func waitProcessExit(pid int, timeout time.Duration) error {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		// Processo ja encerrou (ou PID inexistente).
		return nil
	}
	defer func() { _ = windows.CloseHandle(h) }()
	ms := uint32(timeout / time.Millisecond)
	if ms == 0 {
		ms = 1000
	}
	res, err := windows.WaitForSingleObject(h, ms)
	if err != nil {
		return fmt.Errorf("service: aguardando encerramento do PID %d: %w", pid, err)
	}
	if res == uint32(windows.WAIT_TIMEOUT) {
		return fmt.Errorf("service: timeout aguardando encerramento do PID %d", pid)
	}
	return nil
}

func startTypeName(t uint32) string {
	switch t {
	case mgr.StartAutomatic:
		return "automatic"
	case mgr.StartManual:
		return "manual"
	case mgr.StartDisabled:
		return "disabled"
	default:
		return "unknown"
	}
}

func stateName(s svc.State) string {
	switch s {
	case svc.Stopped:
		return "stopped"
	case svc.StartPending:
		return "start_pending"
	case svc.StopPending:
		return "stop_pending"
	case svc.Running:
		return "running"
	default:
		return fmt.Sprintf("estado_%d", s)
	}
}

// Executable devolve o caminho absoluto do ordd em execucao.
func Executable() (string, error) { return os.Executable() }
