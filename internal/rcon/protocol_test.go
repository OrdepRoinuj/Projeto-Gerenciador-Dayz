package rcon

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEncodeMatchesKnownLoginPacket(t *testing.T) {
	// CRC32 de "123456789" e o valor de referencia 0xCBF43926; aqui conferimos o layout do pacote.
	pkt := Encode(TypeLogin, []byte("pw"))
	require.Len(t, pkt, 6+2+2)
	assert.Equal(t, []byte{'B', 'E'}, pkt[:2])
	assert.Equal(t, byte(0xFF), pkt[6])
	assert.Equal(t, TypeLogin, pkt[7])
	assert.Equal(t, "pw", string(pkt[8:]))

	typ, payload, err := Decode(pkt)
	require.NoError(t, err)
	assert.Equal(t, TypeLogin, typ)
	assert.Equal(t, "pw", string(payload))
}

func TestDecodeRejectsCorruption(t *testing.T) {
	pkt := Encode(TypeCommand, []byte{0x05, 'x'})
	bad := append([]byte{}, pkt...)
	bad[len(bad)-1] ^= 0xFF
	_, _, err := Decode(bad)
	require.ErrorIs(t, err, errBadCRC)

	_, _, err = Decode([]byte("BE"))
	require.ErrorIs(t, err, errShortPacket)

	noMagic := append([]byte{}, pkt...)
	noMagic[0] = 'X'
	_, _, err = Decode(noMagic)
	require.ErrorIs(t, err, errBadMagic)
}

func TestAssemblerOutOfOrderAndDuplicates(t *testing.T) {
	var a assembler
	done, _, err := a.add(part{total: 3, index: 2, data: []byte("C")})
	require.NoError(t, err)
	assert.False(t, done)
	done, _, err = a.add(part{total: 3, index: 2, data: []byte("C")}) // duplicata ignorada
	require.NoError(t, err)
	assert.False(t, done)
	_, _, _ = a.add(part{total: 3, index: 0, data: []byte("A")})
	done, data, err := a.add(part{total: 3, index: 1, data: []byte("B")})
	require.NoError(t, err)
	assert.True(t, done)
	assert.Equal(t, "ABC", string(data))

	var b assembler
	_, _, _ = b.add(part{total: 2, index: 0})
	_, _, err = b.add(part{total: 3, index: 1})
	require.Error(t, err)
}

func TestParseCommandResponse(t *testing.T) {
	seq, data, _, multi, err := parseCommandResponse([]byte{7, 'o', 'k'})
	require.NoError(t, err)
	assert.Equal(t, byte(7), seq)
	assert.False(t, multi)
	assert.Equal(t, "ok", string(data))

	seq, _, p, multi, err := parseCommandResponse([]byte{9, 0x00, 4, 1, 'z'})
	require.NoError(t, err)
	assert.Equal(t, byte(9), seq)
	assert.True(t, multi)
	assert.Equal(t, part{total: 4, index: 1, data: []byte("z")}, p)

	_, _, _, _, err = parseCommandResponse([]byte{9, 0x00, 2, 2})
	require.Error(t, err, "indice fora do total")
}
