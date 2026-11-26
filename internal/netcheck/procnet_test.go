package netcheck

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseProcNetUDP(t *testing.T) {
	v4 := `   sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode ref pointer drops
  123: 0100007F:08FE 00000000:0000 07 00000000:00000000 00:00000000 00000000  1000        0 55501 2 0000000000000000 0
  124: 00000000:6984 00000000:0000 07 00000000:00000000 00:00000000 00000000  1000        0 55502 2 0000000000000000 0
`
	got, err := parseProcNetUDP([]byte(v4))
	require.NoError(t, err)
	assert.Equal(t, []sockEntry{
		{Addr: netip.MustParseAddr("127.0.0.1"), Port: 2302, Inode: 55501},
		{Addr: netip.MustParseAddr("0.0.0.0"), Port: 27012, Inode: 55502},
	}, got)

	v6 := `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode ref pointer drops
   10: 00000000000000000000000001000000:0035 00000000000000000000000000000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 777 2 0000000000000000 0
   11: 0000000000000000FFFF00000100007F:0900 00000000000000000000000000000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 778 2 0000000000000000 0
`
	got, err = parseProcNetUDP([]byte(v6))
	require.NoError(t, err)
	assert.Equal(t, netip.MustParseAddr("::1"), got[0].Addr)
	assert.Equal(t, 53, got[0].Port)
	assert.Equal(t, netip.MustParseAddr("127.0.0.1"), got[1].Addr, "IPv4 mapeado em IPv6 vira IPv4")

	_, err = parseProcNetUDP([]byte("cab\n 1: XYZ:0035 0:0 07 0 0 0 0 0 1 2 3\n"))
	require.Error(t, err)
}

func TestSocketInode(t *testing.T) {
	n, ok := socketInode("socket:[55501]")
	assert.True(t, ok)
	assert.Equal(t, uint64(55501), n)
	_, ok = socketInode("/dev/null")
	assert.False(t, ok)
	_, ok = socketInode("pipe:[12]")
	assert.False(t, ok)
}
