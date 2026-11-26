//go:build linux

package netcheck

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// UDPEndpoints le /proc/net/udp e /proc/net/udp6 e casa cada inode com o processo que tem o
// socket aberto (/proc/<pid>/fd). Processos de outros usuarios sem permissao ficam com PID 0.
func UDPEndpoints() ([]Endpoint, error) {
	var socks []sockEntry
	for _, name := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		data, err := os.ReadFile(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // kernel sem IPv6
			}
			return nil, fmt.Errorf("netcheck: lendo %s: %w", name, err)
		}
		s, err := parseProcNetUDP(data)
		if err != nil {
			return nil, err
		}
		socks = append(socks, s...)
	}
	owners := socketOwners()
	out := make([]Endpoint, 0, len(socks))
	for _, s := range socks {
		out = append(out, Endpoint{Addr: s.Addr, Port: s.Port, PID: owners[s.Inode]})
	}
	return out, nil
}

// socketOwners mapeia inode de socket -> PID varrendo /proc/<pid>/fd.
func socketOwners() map[uint64]int {
	owners := map[uint64]int{}
	dirs, _ := filepath.Glob("/proc/[0-9]*/fd")
	for _, d := range dirs {
		pid, err := strconv.Atoi(filepath.Base(filepath.Dir(d)))
		if err != nil {
			continue
		}
		fds, err := os.ReadDir(d)
		if err != nil {
			continue // sem permissao ou processo ja terminou
		}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join(d, fd.Name()))
			if err != nil {
				continue
			}
			if inode, ok := socketInode(link); ok {
				owners[inode] = pid
			}
		}
	}
	return owners
}

func ownerExe(pid int) string {
	exe, _ := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	return exe
}
