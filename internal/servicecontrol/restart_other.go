//go:build !windows

package servicecontrol

import "errors"

var errUnsupported = errors.New("servicecontrol: restart-self suportado apenas no Windows nesta fase")

// SpawnRestartSelf retorna erro nas plataformas sem integracao de servico nesta fase.
func SpawnRestartSelf(string, int, string, string) error { return errUnsupported }

// RunRestartSelf retorna erro nas plataformas sem integracao de servico nesta fase.
func RunRestartSelf(int) error { return errUnsupported }
