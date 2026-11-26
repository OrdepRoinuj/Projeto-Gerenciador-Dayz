//go:build windows

// Package service integra o ordd ao Service Control Manager do Windows (spec §3.2, §3.6).
package service

import (
	"context"
	"errors"
	"fmt"
	"os"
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

// Run entrega o processo ao SCM.
func Run(body Body, pre PreShutdown, preshutdownTimeout time.Duration) error {
	return svc.Run(Name, &Handler{Body: body, PreShutdown: pre, Timeout: preshutdownTimeout})
}

// Handler implementa svc.Handler. Exportado para os testes chamarem Execute com canais falsos.
type Handler struct {
	Body        Body
	PreShutdown PreShutdown
	Timeout     time.Duration // ORD_SHUTDOWN_TIMEOUT_SEC + 30 s
	Tick        time.Duration // intervalo do StopPending; padrao 3 s (spec: <= 5 s)
}

const accepts = svc.AcceptStop | svc.AcceptPreShutdown

// Execute segue o protocolo do SCM. Stop encerra so o daemon (as instancias continuam);
// PreShutdown para as instancias antes, reportando StopPending com CheckPoint crescente.
func (h *Handler) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	tick := h.Tick
	if tick <= 0 {
		tick = 3 * time.Second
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

// Install registra o servico com a conta virtual, inicio automatico e o tempo de PRESHUTDOWN.
// Exige um console elevado.
// ErrAlreadyInstalled indica que o servico ja existe ("service install" de novo vira reparo).
var ErrAlreadyInstalled = errors.New("service: ja esta instalado")

func Install(exe string, args []string, preshutdown time.Duration) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("service: conectando ao SCM (precisa de console elevado): %w", err)
	}
	defer func() { _ = m.Disconnect() }()
	if s, err := m.OpenService(Name); err == nil {
		_ = s.Close()
		return fmt.Errorf("%w: %s", ErrAlreadyInstalled, Name)
	}
	s, err := m.CreateService(Name, exe, mgr.Config{
		DisplayName:      "ToxicLoopZ Daemon",
		Description:      "Gerenciador de servidores DayZ da Divisao ADM do DIE",
		StartType:        mgr.StartAutomatic,
		ServiceStartName: Account,
	}, args...)
	if err != nil {
		return fmt.Errorf("service: criando: %w", err)
	}
	defer func() { _ = s.Close() }()
	if err := setPreshutdownTimeout(s.Handle, preshutdown); err != nil {
		_ = s.Delete()
		return err
	}
	// Reinicia o daemon se ele cair (as instancias seguem rodando de qualquer forma).
	_ = s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
		{Type: mgr.ServiceRestart, Delay: time.Minute},
	}, 86400)
	return nil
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
	Account     string
	Binary      string
	Preshutdown time.Duration
}

// Query le o estado do servico.
func Query() (Status, error) {
	m, err := mgr.Connect()
	if err != nil {
		// Sem elevacao ainda da para ler via OpenSCManager com acesso de leitura.
		h, err2 := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT|windows.SC_MANAGER_ENUMERATE_SERVICE)
		if err2 != nil {
			return Status{}, fmt.Errorf("service: %w", errors.Join(err, err2))
		}
		m = &mgr.Mgr{Handle: h}
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService(Name)
	if err != nil {
		return Status{Installed: false}, nil
	}
	defer func() { _ = s.Close() }()
	out := Status{Installed: true}
	if st, err := s.Query(); err == nil {
		out.State = stateName(st.State)
	}
	if c, err := s.Config(); err == nil {
		out.Account, out.Binary = c.ServiceStartName, c.BinaryPathName
	}
	return out, nil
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
