//go:build !windows

package netcheck

import "errors"

// UDPEndpoints no Linux (F4) vai ler /proc/net/udp e casar inodes com /proc/<pid>/fd.
func UDPEndpoints() ([]Endpoint, error) {
	return nil, errors.New("netcheck: lista de portas por PID ainda nao implementada nesta plataforma")
}

func ownerExe(int) string { return "" }
