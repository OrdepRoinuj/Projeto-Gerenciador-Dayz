package a2s_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/a2s"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

// fakeServer responde como o DayZ: exige challenge e divide RULES em varias partes.
type fakeServer struct {
	conn      *net.UDPConn
	challenge []byte
	splitAt   int // tamanho de cada parte das respostas grandes (0 = nunca divide)
	silent    bool
	wg        sync.WaitGroup
}

// newFake inicia o servidor falso; as opcoes rodam antes do loop, que le os campos sem trava
// (mudar splitAt/silent depois do inicio e uma corrida, pega pelo -race do CI).
func newFake(t *testing.T, opts ...func(*fakeServer)) *fakeServer {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	f := &fakeServer{conn: conn, challenge: []byte{0x11, 0x22, 0x33, 0x44}}
	for _, o := range opts {
		o(f)
	}
	f.wg.Add(1)
	go f.loop()
	t.Cleanup(func() { _ = conn.Close(); f.wg.Wait() })
	return f
}

func (f *fakeServer) addr() string { return f.conn.LocalAddr().String() }

func cstr(s string) []byte { return append([]byte(s), 0) }

func (f *fakeServer) loop() {
	defer f.wg.Done()
	buf := make([]byte, 2048)
	for {
		n, from, err := f.conn.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if f.silent || n < 5 {
			continue
		}
		req := buf[:n]
		kind := req[4]
		var ch []byte
		switch kind {
		case 'T':
			if n >= 5+20+4 {
				ch = req[n-4:]
			}
		case 'U', 'V':
			ch = req[5:9]
		}
		if !bytes.Equal(ch, f.challenge) {
			f.send(from, append([]byte{'A'}, f.challenge...))
			continue
		}
		switch kind {
		case 'T':
			f.send(from, infoPayload())
		case 'U':
			f.send(from, playersPayload())
		case 'V':
			f.send(from, rulesPayload())
		}
	}
}

func (f *fakeServer) send(to *net.UDPAddr, msg []byte) {
	full := append([]byte{0xFF, 0xFF, 0xFF, 0xFF}, msg...)
	if f.splitAt == 0 || len(full) <= f.splitAt {
		_, _ = f.conn.WriteToUDP(full, to)
		return
	}
	var parts [][]byte
	for len(full) > 0 {
		k := min(f.splitAt, len(full))
		parts = append(parts, full[:k])
		full = full[k:]
	}
	for i := len(parts) - 1; i >= 0; i-- { // ordem inversa
		h := make([]byte, 12)
		binary.LittleEndian.PutUint32(h, 0xFFFFFFFE)
		binary.LittleEndian.PutUint32(h[4:], 1234)
		h[8], h[9] = byte(len(parts)), byte(i)
		binary.LittleEndian.PutUint16(h[10:], 1248)
		_, _ = f.conn.WriteToUDP(append(h, parts[i]...), to)
	}
}

func infoPayload() []byte {
	b := []byte{'I', 17}
	b = append(b, cstr("ord-spike (teste local)")...)
	b = append(b, cstr("chernarusplus")...)
	b = append(b, cstr("dayz")...)
	b = append(b, cstr("DayZ")...)
	b = binary.LittleEndian.AppendUint16(b, 221100&0xFFFF) // o campo curto trunca o AppID do DayZ; o completo vem no GameID
	b = append(b, 3, 60, 0, 'd', 'w', 1, 0)
	b = append(b, cstr("1.30.164289")...)
	b = append(b, 0x80|0x10|0x20|0x01)
	b = binary.LittleEndian.AppendUint16(b, 2402)
	b = binary.LittleEndian.AppendUint64(b, 90071992547409920)
	b = append(b, cstr("battleye,no3rd,shard002,lqs0,etm3.000000,entm3.000000,mod,privHive")...)
	b = binary.LittleEndian.AppendUint64(b, 221100)
	return b
}

func playersPayload() []byte {
	b := []byte{'D', 2}
	for i, name := range []string{"Fulano", "Ciclano"} {
		b = append(b, 0)
		b = append(b, cstr(name)...)
		b = binary.LittleEndian.AppendUint32(b, uint32(i))
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(float32(90+i)))
	}
	return b
}

func rulesPayload() []byte {
	b := []byte{'E'}
	b = binary.LittleEndian.AppendUint16(b, 40)
	for i := range 40 {
		b = append(b, cstr("regra_"+string(rune('a'+i%26)))...)
		b = append(b, cstr("valor longo para forcar divisao em varios pacotes")...)
	}
	return b
}

func ctxT(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func TestInfoWithChallenge(t *testing.T) {
	f := newFake(t)
	in, err := a2s.Info(ctxT(t, 2*time.Second), f.addr())
	require.NoError(t, err)
	assert.Equal(t, "ord-spike (teste local)", in.Name)
	assert.Equal(t, "chernarusplus", in.Map)
	assert.Equal(t, uint16(221100&0xFFFF), in.AppID)
	assert.Equal(t, 3, in.Players)
	assert.Equal(t, 60, in.MaxPlayers)
	assert.True(t, in.Password)
	assert.Equal(t, "1.30.164289", in.Version)
	assert.Equal(t, uint16(2402), in.Port)
	assert.Equal(t, uint64(221100), in.GameID)
	assert.Contains(t, in.Keywords, "battleye")
}

func TestPlayers(t *testing.T) {
	f := newFake(t)
	ps, err := a2s.Players(ctxT(t, 2*time.Second), f.addr())
	require.NoError(t, err)
	require.Len(t, ps, 2)
	assert.Equal(t, "Ciclano", ps[1].Name)
	assert.Equal(t, 91*time.Second, ps[1].Duration)
}

func TestRulesSplitAcrossPackets(t *testing.T) {
	f := newFake(t, func(f *fakeServer) { f.splitAt = 300 })
	rs, err := a2s.Rules(ctxT(t, 2*time.Second), f.addr())
	require.NoError(t, err)
	require.Len(t, rs, 40)
	assert.Equal(t, "regra_a", rs[0].Name)
}

func TestTimeoutWhenServerSilent(t *testing.T) {
	f := newFake(t, func(f *fakeServer) { f.silent = true })
	start := time.Now()
	_, err := a2s.Info(ctxT(t, 200*time.Millisecond), f.addr())
	require.Error(t, err)
	assert.Less(t, time.Since(start), time.Second)
}
