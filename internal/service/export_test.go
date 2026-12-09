//go:build windows

package service

import "time"

// SCMService expoe a interface interna do servico SCM para testes unitarios sem tocar no host.
type SCMService = scmService

// SCMManager expoe a interface interna do gerente SCM para testes unitarios sem tocar no host.
type SCMManager = scmManager

// RestartService expoe a interface minima de controle do servico para testes de RestartSelf.
type RestartService = restartService

// InstallWithSCMForTest executa Install contra um gerenciador SCM simulado.
func InstallWithSCMForTest(connect func() (SCMManager, error), exe string, args []string, preshutdown time.Duration) error {
	return installWithSCM(connect, exe, args, preshutdown)
}

// RestartSelfWithForTest executa a logica de RestartSelf contra um servico simulado.
func RestartSelfWithForTest(s RestartService, waitPID int, waitProc func(int, time.Duration) error, timeout, pollInterval, retryDelay time.Duration) error {
	return restartSelfWith(s, waitPID, waitProc, timeout, pollInterval, retryDelay)
}
