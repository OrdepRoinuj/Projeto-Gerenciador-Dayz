//go:build windows

package netcheck

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/proc"
)

var (
	iphlpapi                = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedUdpTable = iphlpapi.NewProc("GetExtendedUdpTable")
)

const (
	afInet             = 2
	udpTableOwnerPID   = 1 // UDP_TABLE_OWNER_PID
	errInsufficientBuf = 122
)

// UDPEndpoints lista os sockets UDP IPv4 do sistema com o PID dono (GetExtendedUdpTable).
func UDPEndpoints() ([]Endpoint, error) {
	size := uint32(16 * 1024)
	for range 5 {
		buf := make([]byte, size)
		r, _, _ := procGetExtendedUdpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, afInet, udpTableOwnerPID, 0)
		switch r {
		case 0:
			return parseUDPTable(buf)
		case errInsufficientBuf:
			continue // size foi atualizado com o tamanho necessario
		default:
			return nil, fmt.Errorf("netcheck: GetExtendedUdpTable: codigo %d", r)
		}
	}
	return nil, fmt.Errorf("netcheck: tabela UDP mudou de tamanho repetidamente")
}

// parseUDPTable le MIB_UDPTABLE_OWNER_PID: dwNumEntries seguido de linhas
// {dwLocalAddr, dwLocalPort (ordem de rede nos 16 bits baixos), dwOwningPid}.
func parseUDPTable(b []byte) ([]Endpoint, error) {
	if len(b) < 4 {
		return nil, fmt.Errorf("netcheck: tabela UDP curta")
	}
	n := int(binary.LittleEndian.Uint32(b))
	const row = 12
	if len(b) < 4+n*row {
		return nil, fmt.Errorf("netcheck: tabela UDP truncada (%d linhas)", n)
	}
	out := make([]Endpoint, 0, n)
	for i := range n {
		r := b[4+i*row:]
		addr := netip.AddrFrom4([4]byte{r[0], r[1], r[2], r[3]})
		port := int(r[4])<<8 | int(r[5])
		pid := int(binary.LittleEndian.Uint32(r[8:]))
		out = append(out, Endpoint{Addr: addr, Port: port, PID: pid})
	}
	return out, nil
}

func ownerExe(pid int) string {
	exe, err := proc.ExePath(pid)
	if err != nil {
		return ""
	}
	return exe
}
