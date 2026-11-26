package netcheck

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// Parser de /proc/net/udp e /proc/net/udp6 do Linux (spec 14.1). Fica sem build tag para os
// testes rodarem em qualquer plataforma; so udptable_linux.go o usa de verdade.

// sockEntry e uma linha da tabela: endereco local e o inode do socket.
type sockEntry struct {
	Addr  netip.Addr
	Port  int
	Inode uint64
}

// parseProcNetUDP le a tabela. O endereco vem em hexadecimal com cada palavra de 32 bits na
// ordem do host (little-endian em x86_64): 0100007F:0035 e 127.0.0.1:53.
func parseProcNetUDP(data []byte) ([]sockEntry, error) {
	var out []sockEntry
	for i, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) < 10 {
			continue // cabecalho ou linha vazia
		}
		host, portHex, ok := strings.Cut(f[1], ":")
		if !ok {
			return nil, fmt.Errorf("netcheck: endereco local invalido %q", f[1])
		}
		addr, err := parseHexAddr(host)
		if err != nil {
			return nil, err
		}
		port, err := strconv.ParseUint(portHex, 16, 16)
		if err != nil {
			return nil, fmt.Errorf("netcheck: porta invalida %q", portHex)
		}
		inode, err := strconv.ParseUint(f[9], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("netcheck: inode invalido %q", f[9])
		}
		out = append(out, sockEntry{Addr: addr, Port: int(port), Inode: inode})
	}
	return out, nil
}

func parseHexAddr(s string) (netip.Addr, error) {
	raw, err := hex.DecodeString(s)
	if err != nil || (len(raw) != 4 && len(raw) != 16) {
		return netip.Addr{}, fmt.Errorf("netcheck: endereco hexadecimal invalido %q", s)
	}
	// cada palavra de 32 bits esta em little-endian
	b := make([]byte, len(raw))
	for i := 0; i < len(raw); i += 4 {
		binary.BigEndian.PutUint32(b[i:], binary.LittleEndian.Uint32(raw[i:]))
	}
	a, _ := netip.AddrFromSlice(b)
	return a.Unmap(), nil
}

// socketInode le o inode de um link de /proc/<pid>/fd ("socket:[12345]").
func socketInode(link string) (uint64, bool) {
	v, ok := strings.CutPrefix(link, "socket:[")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimSuffix(v, "]"), 10, 64)
	return n, err == nil
}
