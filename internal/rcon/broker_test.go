package rcon_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
)

func TestBrokerRingBufferEventAndByteLimits(t *testing.T) {
	defer goleak.VerifyNone(t)

	// Limite de 500 eventos.
	b := rcon.NewBroker()
	for i := range 650 {
		b.Publish(rcon.ConsoleEvent{Source: "rcon", Text: fmt.Sprintf("msg-%d", i)})
	}
	snap := b.Snapshot()
	require.Len(t, snap, rcon.MaxBrokerEvents)
	assert.Equal(t, "msg-150", snap[0].Text)
	assert.Equal(t, "msg-649", snap[len(snap)-1].Text)

	// Limite de 256 KB.
	b2 := rcon.NewBroker()
	big := strings.Repeat("A", 4096)
	for range 120 { // ~480 KB
		b2.Publish(rcon.ConsoleEvent{Source: "rcon", Text: big})
	}
	snap2 := b2.Snapshot()
	total := 0
	for _, ev := range snap2 {
		total += len(ev.Text) + len(ev.Source) + 32
	}
	assert.LessOrEqual(t, total, rcon.MaxBrokerBytes)
	assert.Less(t, len(snap2), 120)
}

func TestBrokerBackpressureDropsWithoutBlocking(t *testing.T) {
	defer goleak.VerifyNone(t)

	b := rcon.NewBroker()
	ch, unsub := b.Subscribe(2)
	defer unsub()

	// Publica 5 eventos sem ler -> 2 entram no buffer, 3 sao descartados.
	for i := range 5 {
		b.Publish(rcon.ConsoleEvent{Source: "rcon", Text: fmt.Sprintf("e-%d", i)})
	}
	// Drena os 2 primeiros e publica mais 1 para receber o evento dropped.
	ev0 := <-ch
	ev1 := <-ch
	assert.Equal(t, "e-0", ev0.Text)
	assert.Equal(t, "e-1", ev1.Text)

	b.Publish(rcon.ConsoleEvent{Source: "rcon", Text: "e-5"})
	evDrop := <-ch
	assert.Equal(t, "dropped", evDrop.Source)
	assert.Equal(t, 3, evDrop.Dropped)

	ev5 := <-ch
	assert.Equal(t, "e-5", ev5.Text)
}

func TestRedactServerMessage(t *testing.T) {
	defer goleak.VerifyNone(t)

	in := "Player #0 Fulano (192.168.1.45:2304) connected - BE GUID: a1b2c3d4e5f60718293a4b5c6d7e8f90"
	got := rcon.RedactServerMessage(in)
	assert.NotContains(t, got, "192.168.1.45")
	assert.NotContains(t, got, "a1b2c3d4e5f60718293a4b5c6d7e8f90")
	assert.Equal(t, "Player #0 Fulano ([redacted]) connected - BE GUID: [redacted]", got)

	ipv6 := "Player #1 Beltrano ([2001:db8::1]:2302) IP 2001:db8:85a3::8a2e:370:7334 local ::1 mapped ::ffff:192.0.2.1"
	got6 := rcon.RedactServerMessage(ipv6)
	assert.Equal(t, "Player #1 Beltrano ([redacted]) IP [redacted] local [redacted] mapped [redacted]", got6)

	assert.Equal(t, "[redacted]", rcon.RedactServerMessage("::1"))
	assert.Equal(t, "[redacted]", rcon.RedactServerMessage("::ffff:192.0.2.1"))
	assert.Equal(t, "[redacted]", rcon.RedactServerMessage("[2001:db8::1]:2302"))
	assert.Equal(t, "[redacted]", rcon.RedactServerMessage("[::1]:2302"))

	chat := "(Global) Fulano: nos encontramos em Elektro as 14:30"
	assert.Equal(t, chat, rcon.RedactServerMessage(chat))

	ts := "[14:30:45] (Global) Fulano: encontro marcado as 14:30:45 em Chernogorsk"
	assert.Equal(t, ts, rcon.RedactServerMessage(ts))
}
