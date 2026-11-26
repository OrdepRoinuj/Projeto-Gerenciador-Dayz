package rcon_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/rcon/rcontest"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

const pw = "Spike1234567890abcdefXYZ"

func dial(t *testing.T, srv *rcontest.Server, mod func(*rcon.Config)) *rcon.Client {
	t.Helper()
	cfg := rcon.Config{Addr: srv.Addr(), Password: pw, Timeout: 300 * time.Millisecond,
		ReconnectMin: 20 * time.Millisecond, ReconnectMax: 100 * time.Millisecond}
	if mod != nil {
		mod(&cfg)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := rcon.Dial(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func ctxT(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestLoginAndCommand(t *testing.T) {
	srv := rcontest.New(t, pw)
	srv.SetHandler(func(cmd string) string { return "resp:" + cmd })
	c := dial(t, srv, nil)

	out, err := c.Command(ctxT(t), "players")
	require.NoError(t, err)
	assert.Equal(t, "resp:players", out)
	assert.True(t, c.Connected())
}

func TestWrongPassword(t *testing.T) {
	srv := rcontest.New(t, pw)
	_, err := rcon.Dial(ctxT(t), rcon.Config{Addr: srv.Addr(), Password: "errada", Timeout: 300 * time.Millisecond})
	require.ErrorIs(t, err, rcon.ErrAuth)
}

func TestLoginTimeoutWhenServerSilent(t *testing.T) {
	srv := rcontest.New(t, pw)
	srv.SetIgnore(true)
	_, err := rcon.Dial(ctxT(t), rcon.Config{Addr: srv.Addr(), Password: pw, Timeout: 150 * time.Millisecond})
	require.ErrorIs(t, err, rcon.ErrTimeout)
}

func TestMultiPacketResponseIsReassembled(t *testing.T) {
	srv := rcontest.New(t, pw)
	long := strings.Repeat("0123456789", 50) // 500 bytes em partes de 64, chegando em ordem inversa
	srv.SetHandler(func(string) string { return long })
	srv.SetChunkSize(64)
	c := dial(t, srv, nil)

	out, err := c.Command(ctxT(t), "bans")
	require.NoError(t, err)
	assert.Equal(t, long, out)
}

func TestConcurrentCommands(t *testing.T) {
	srv := rcontest.New(t, pw)
	c := dial(t, srv, nil)
	ctx := ctxT(t)

	errs := make(chan error, 20)
	for i := range 20 {
		go func() {
			want := "cmd" + strings.Repeat("x", i)
			got, err := c.Command(ctx, want)
			if err == nil && got != want {
				err = assert.AnError
			}
			errs <- err
		}()
	}
	for range 20 {
		require.NoError(t, <-errs)
	}
}

func TestServerMessagesAreAckedAndDeduplicated(t *testing.T) {
	srv := rcontest.New(t, pw)
	c := dial(t, srv, nil)

	srv.Push("Player #1 Fulano connected")
	select {
	case m := <-c.Messages():
		assert.Equal(t, "Player #1 Fulano connected", m.Text)
	case <-time.After(2 * time.Second):
		t.Fatal("mensagem nao entregue")
	}
	require.Eventually(t, func() bool { return srv.Acks() >= 1 }, time.Second, 10*time.Millisecond)

	// O servidor para de reenviar apos o ACK; nenhuma copia duplicada chega.
	select {
	case m := <-c.Messages():
		t.Fatalf("mensagem duplicada: %q", m.Text)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestKeepAliveIsSent(t *testing.T) {
	srv := rcontest.New(t, pw)
	dial(t, srv, func(c *rcon.Config) { c.KeepAlive = 40 * time.Millisecond })
	require.Eventually(t, func() bool { return srv.KeepAlives() >= 3 }, 2*time.Second, 10*time.Millisecond)
}

func TestReconnectsAfterSessionExpires(t *testing.T) {
	srv := rcontest.New(t, pw)
	c := dial(t, srv, func(c *rcon.Config) {
		c.KeepAlive = 40 * time.Millisecond
		c.Timeout = 100 * time.Millisecond
	})
	require.EqualValues(t, 1, srv.Logins())

	srv.ForgetSessions() // o servidor passa a ignorar a sessao antiga
	require.Eventually(t, func() bool { return srv.Logins() >= 2 }, 3*time.Second, 10*time.Millisecond,
		"keep-alive sem resposta deve provocar novo login")

	out, err := c.Command(ctxT(t), "#lock")
	require.NoError(t, err)
	assert.Equal(t, "#lock", out)
}

func TestCommandWaitsForReconnection(t *testing.T) {
	srv := rcontest.New(t, pw)
	c := dial(t, srv, func(c *rcon.Config) {
		c.KeepAlive = 30 * time.Millisecond
		c.Timeout = 80 * time.Millisecond
	})

	srv.SetIgnore(true)
	require.Eventually(t, func() bool { return !c.Connected() }, 2*time.Second, 5*time.Millisecond)
	go func() {
		time.Sleep(150 * time.Millisecond)
		srv.SetIgnore(false)
	}()
	out, err := c.Command(ctxT(t), "say -1 voltou")
	require.NoError(t, err)
	assert.Equal(t, "say -1 voltou", out)
}

func TestCommandTimeout(t *testing.T) {
	srv := rcontest.New(t, pw)
	c := dial(t, srv, func(c *rcon.Config) { c.Timeout = 100 * time.Millisecond })
	srv.SetIgnore(true)
	_, err := c.Command(ctxT(t), "#shutdown")
	require.ErrorIs(t, err, rcon.ErrTimeout)
}

func TestCloseIsFinal(t *testing.T) {
	srv := rcontest.New(t, pw)
	c := dial(t, srv, nil)
	require.NoError(t, c.Close())
	require.NoError(t, c.Close())

	_, err := c.Command(ctxT(t), "players")
	require.ErrorIs(t, err, rcon.ErrClosed)
	_, open := <-c.Messages()
	assert.False(t, open, "canal de mensagens fecha com o cliente")
}

func TestConfigValidation(t *testing.T) {
	_, err := rcon.Dial(context.Background(), rcon.Config{Addr: "127.0.0.1:1", Password: "x", KeepAlive: 31 * time.Second})
	require.Error(t, err)
	_, err = rcon.Dial(context.Background(), rcon.Config{Addr: "127.0.0.1:1"})
	require.Error(t, err)
}
