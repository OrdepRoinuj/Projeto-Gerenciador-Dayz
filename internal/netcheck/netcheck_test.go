package netcheck_test

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/netcheck"
)

func TestCheckFreeNamesOwner(t *testing.T) {
	busy, err := net.ListenUDP("udp4", &net.UDPAddr{})
	require.NoError(t, err)
	defer func() { _ = busy.Close() }()
	port := busy.LocalAddr().(*net.UDPAddr).Port

	free, err := net.ListenUDP("udp4", &net.UDPAddr{})
	require.NoError(t, err)
	freePort := free.LocalAddr().(*net.UDPAddr).Port
	require.NoError(t, free.Close())

	err = netcheck.CheckFree([]int{freePort, port})
	require.Error(t, err)
	var pe *netcheck.PortInUseError
	require.True(t, errors.As(err, &pe))
	assert.Equal(t, port, pe.Port)
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		assert.Equal(t, os.Getpid(), pe.PID, "o dono da porta e este processo de teste")
		assert.NotEmpty(t, pe.Exe)
	}
	require.NoError(t, netcheck.CheckFree([]int{freePort}))
}

func TestUDPEndpointsSeesOwnSocket(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("so Windows e Linux")
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()
	port := c.LocalAddr().(*net.UDPAddr).Port

	eps, err := netcheck.UDPEndpoints()
	require.NoError(t, err)
	mine := netcheck.PortsOf(eps, os.Getpid())
	require.NotEmpty(t, mine)
	found := false
	for _, e := range mine {
		if e.Port == port {
			found = true
			assert.Equal(t, netip.MustParseAddr("127.0.0.1"), e.Addr)
		}
	}
	assert.True(t, found, "socket do teste aparece na tabela: %s", netcheck.Describe(mine))
}

func TestAudit(t *testing.T) {
	slot := config.SlotPorts{Game: 2402, Query: 27026, RCon: 2410}
	any4 := netip.MustParseAddr("0.0.0.0")
	loop := netip.MustParseAddr("127.0.0.1")

	ok := []netcheck.Endpoint{{Addr: any4, Port: 2402}, {Addr: any4, Port: 2404}, {Addr: any4, Port: 27026}, {Addr: loop, Port: 2410}}
	assert.Empty(t, netcheck.Audit(ok, slot), "configuracao observada no S-8")

	bad := []netcheck.Endpoint{{Addr: any4, Port: 2410}, {Addr: any4, Port: 8766}}
	alerts := netcheck.Audit(bad, slot)
	require.Len(t, alerts, 2)
	assert.Equal(t, "rcon_exposed", alerts[0].Code)
	assert.Equal(t, "unexpected_port", alerts[1].Code)
}
