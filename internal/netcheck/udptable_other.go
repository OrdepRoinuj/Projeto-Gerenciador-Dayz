//go:build !windows && !linux

package netcheck

import "errors"

// UDPEndpoints so existe no Windows e no Linux.
func UDPEndpoints() ([]Endpoint, error) {
	return nil, errors.New("netcheck: lista de portas por PID ainda nao implementada nesta plataforma")
}

func ownerExe(int) string { return "" }
