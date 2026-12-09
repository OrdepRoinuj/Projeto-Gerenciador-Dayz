package steamcmd_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/steamcmd"
)

func TestStreamBrokerRingBufferLimits(t *testing.T) {
	defer goleak.VerifyNone(t)

	// Limite de 500 eventos + contador de descartes no historico.
	b := steamcmd.NewStreamBroker()
	for i := range 650 {
		b.Publish(steamcmd.StreamEvent{Kind: steamcmd.KindStdout, Text: fmt.Sprintf("linha-%d", i)})
	}
	snap := b.Snapshot()
	require.Len(t, snap, steamcmd.MaxStreamEvents)
	assert.Equal(t, "linha-150", snap[0].Text)
	assert.Equal(t, "linha-649", snap[len(snap)-1].Text)
	assert.EqualValues(t, 150, b.DroppedHistory())

	// Limite de 256 KB e truncamento de linha excessivamente longa.
	b2 := steamcmd.NewStreamBroker()
	huge := strings.Repeat("X", steamcmd.MaxLineBytes+2000)
	for range 120 {
		b2.Publish(steamcmd.StreamEvent{Kind: steamcmd.KindStdout, Text: huge})
	}
	snap2 := b2.Snapshot()
	total := 0
	for _, ev := range snap2 {
		assert.LessOrEqual(t, len(ev.Text), steamcmd.MaxLineBytes)
		total += len(ev.Text) + len(ev.Kind) + len(ev.JobID) + len(ev.Operation) + 48
	}
	assert.LessOrEqual(t, total, steamcmd.MaxStreamBytes)
	assert.Less(t, len(snap2), 120)
	assert.Greater(t, b2.DroppedHistory(), uint64(0))
}

func TestStreamBrokerBackpressureAndConcurrency(t *testing.T) {
	defer goleak.VerifyNone(t)

	b := steamcmd.NewStreamBroker()
	ch, unsub := b.Subscribe(2)
	defer unsub()

	for i := range 5 {
		b.Publish(steamcmd.StreamEvent{Kind: steamcmd.KindStdout, Text: fmt.Sprintf("ev-%d", i)})
	}

	ev0 := <-ch
	ev1 := <-ch
	assert.Equal(t, "ev-0", ev0.Text)
	assert.Equal(t, "ev-1", ev1.Text)

	b.Publish(steamcmd.StreamEvent{Kind: steamcmd.KindStdout, Text: "ev-5"})
	evDrop := <-ch
	assert.Equal(t, steamcmd.KindDropped, evDrop.Kind)
	assert.Equal(t, 3, evDrop.Dropped)

	ev5 := <-ch
	assert.Equal(t, "ev-5", ev5.Text)

	// Concorrencia de multiplos produtores e assinantes (-race).
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			subCh, cancel := b.Subscribe(16)
			defer cancel()
			for i := range 50 {
				b.Publish(steamcmd.StreamEvent{Kind: steamcmd.KindStdout, Operation: "download_mod", Text: fmt.Sprintf("g%d-%d", id, i)})
				select {
				case <-subCh:
				default:
				}
			}
			_ = b.Snapshot()
		}(g)
	}
	wg.Wait()
}

func TestSanitizeArgs(t *testing.T) {
	// Argumentos com senha/Steam Guard apos +login (defesa em profundidade) sao mascarados mantendo apenas a conta.
	got := steamcmd.SanitizeArgs([]string{"+login", "dono_dayz", "MinhaSenha!99", "ABCDE", "+quit"})
	assert.Equal(t, "+login dono_dayz [redacted] [redacted] +quit", got)
	assert.NotContains(t, got, "MinhaSenha!99")
	assert.NotContains(t, got, "ABCDE")
	assert.Equal(t, []string{"+login", "dono_dayz", "+quit"}, steamcmd.LoginArgs("dono_dayz"))

	// Comandos normais da fila continuam legiveis.
	upd := steamcmd.SanitizeArgs(steamcmd.AppUpdateArgs(`C:\Program Files\DayZ\server`, "223350", "dono_dayz", true))
	assert.Equal(t, `+force_install_dir "C:\Program Files\DayZ\server" +login dono_dayz +app_update 223350 validate +quit`, upd)

	ws := steamcmd.SanitizeArgs(steamcmd.WorkshopDownloadArgs(`C:\depot\cache`, "dono_dayz", "1559212036"))
	assert.Equal(t, `+force_install_dir C:\depot\cache +login dono_dayz +workshop_download_item 221100 1559212036 validate +quit`, ws)

	info := steamcmd.SanitizeArgs(steamcmd.AppInfoArgs("223350", ""))
	assert.Equal(t, "+login anonymous +app_info_update 1 +app_info_print 223350 +quit", info)

	// Flags sensiveis extras e pares chave=valor.
	extra := steamcmd.SanitizeArgs([]string{"+set_steam_guard_code", "Z9999", "--token", "tok123", "--password=abc", "api_key=xyz"})
	assert.NotContains(t, extra, "Z9999")
	assert.NotContains(t, extra, "tok123")
	assert.NotContains(t, extra, "abc")
	assert.NotContains(t, extra, "xyz")
	assert.Contains(t, extra, "[redacted]")
}

func TestSanitizeLine(t *testing.T) {
	cases := []struct {
		in      string
		forbid  []string
		contain string
	}{
		{
			in:      "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig123",
			forbid:  []string{"eyJhbGciOiJIUzI1NiJ9", "sig123"},
			contain: "[redacted]",
		},
		{
			in:      "error: password=SuperSecret123 token=tok_999 guard_code=54321",
			forbid:  []string{"SuperSecret123", "tok_999", "54321"},
			contain: "[redacted]",
		},
		{
			in:      "Password: minha_senha_secreta",
			forbid:  []string{"minha_senha_secreta"},
			contain: "[redacted]",
		},
		{
			in:      "Steam Guard code: XY789",
			forbid:  []string{"XY789"},
			contain: "[redacted]",
		},
		{
			in:      "exec: +login dono_dayz senhaSegreta 12345 +quit",
			forbid:  []string{"senhaSegreta", "12345"},
			contain: "+login dono_dayz [redacted] [redacted] +quit",
		},
		{
			in:      "key leaked ord_sk_abc123_secret999",
			forbid:  []string{"ord_sk_abc123_secret999"},
			contain: "[redacted]",
		},
	}
	for _, tc := range cases {
		got := steamcmd.SanitizeLine(tc.in)
		for _, f := range tc.forbid {
			assert.NotContains(t, got, f, tc.in)
		}
		assert.Contains(t, got, tc.contain, tc.in)
	}

	// Linhas normais do SteamCMD permanecem intactas.
	normal := "Update state (0x61) downloading, progress: 66.60 (199 / 300)"
	assert.Equal(t, normal, steamcmd.SanitizeLine(normal))
	assert.Equal(t, "Steam Guard code:", steamcmd.SanitizeLine("Steam Guard code:"))
	assert.Equal(t, "Steam Guard code provided.", steamcmd.SanitizeLine("Steam Guard code provided."))
}

func TestRunnerStreamsCommandProgressAndRespectsMemoryCap(t *testing.T) {
	defer goleak.VerifyNone(t)

	b := steamcmd.NewStreamBroker()
	ch, unsub := b.Subscribe(64)
	defer unsub()

	r := fakeRunner(t, "ok")
	r.SetStream(b)

	dir := filepath.Join(t.TempDir(), "server")
	ctx := steamcmd.WithRunMeta(context.Background(), steamcmd.RunMeta{JobID: "01JOBTEST", Operation: "deploy"})
	res, err := r.Run(ctx, steamcmd.AppUpdateArgs(dir, "223350", "dono_dayz", true), nil)
	require.NoError(t, err)
	assert.Empty(t, res.Output, "app_update nao precisa acumular buffer completo em memoria")

	snap := b.Snapshot()
	require.NotEmpty(t, snap)
	assert.Equal(t, steamcmd.KindCmd, snap[0].Kind)
	assert.Equal(t, "01JOBTEST", snap[0].JobID)
	assert.Equal(t, "deploy", snap[0].Operation)
	assert.Contains(t, snap[0].Text, "+app_update 223350 validate +quit")

	var gotProgress []float64
	gotDone := false
	for _, ev := range snap {
		assert.Equal(t, "01JOBTEST", ev.JobID)
		assert.Equal(t, "deploy", ev.Operation)
		if ev.Progress != nil {
			gotProgress = append(gotProgress, *ev.Progress)
		}
		if ev.Kind == steamcmd.KindStatus && strings.Contains(ev.Text, "concluido") {
			gotDone = true
		}
	}
	assert.Equal(t, []float64{0, 33.3, 66.6, 100}, gotProgress)
	assert.True(t, gotDone)

	// Assinante em tempo real recebeu o mesmo primeiro evento.
	firstLive := <-ch
	assert.Equal(t, steamcmd.KindCmd, firstLive.Kind)
	assert.Equal(t, "01JOBTEST", firstLive.JobID)
}

func TestRunnerStreamsRetryAndErrors(t *testing.T) {
	defer goleak.VerifyNone(t)

	b := steamcmd.NewStreamBroker()
	r := fakeRunner(t, "transient_once")
	r.Stream = b

	ctx := steamcmd.WithRunMeta(context.Background(), steamcmd.RunMeta{JobID: "01RETRY", Operation: "deploy"})
	res, err := r.Run(ctx, steamcmd.AppUpdateArgs(t.TempDir(), "223350", "dono_dayz", false), nil)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Attempts)

	hasRetryStatus := false
	for _, ev := range b.Snapshot() {
		if ev.Kind == steamcmd.KindStatus && strings.Contains(ev.Text, "nova tentativa") {
			hasRetryStatus = true
		}
	}
	assert.True(t, hasRetryStatus)

	bErr := steamcmd.NewStreamBroker()
	rErr := fakeRunner(t, "nosub")
	rErr.Stream = bErr
	_, err = rErr.Run(context.Background(), steamcmd.AppUpdateArgs(t.TempDir(), "223350", "dono_dayz", false), nil)
	require.Error(t, err)

	hasErrEvent := false
	for _, ev := range bErr.Snapshot() {
		if ev.Kind == steamcmd.KindError && strings.Contains(ev.Text, steamcmd.FailNoSubscribe) {
			hasErrEvent = true
		}
	}
	assert.True(t, hasErrEvent)
}

func TestRunnerRunOnceAndLoginArgsNeverLeakCredentialsToStream(t *testing.T) {
	defer goleak.VerifyNone(t)

	b := steamcmd.NewStreamBroker()
	r := fakeRunner(t, "ok")
	r.Stream = b

	// Login bem-sucedido via RunLogin (senha via stdin) nao publica nada no StreamBroker.
	_, err := r.RunLogin(context.Background(), "dono_dayz", "SenhaSuperSecreta", "12345", nil)
	require.NoError(t, err)
	assert.Empty(t, b.Snapshot(), "RunLogin nao deve publicar argumentos nem saida no broker")

	// Login recusado via RunLogin tambem nao publica nada.
	_, err = r.RunLogin(context.Background(), "dono_dayz", "errada", "99999", nil)
	require.Error(t, err)
	assert.Empty(t, b.Snapshot())

	// Defesa em profundidade: mesmo se argumentos com segredo apos +login fossem passados a Run, nada e vazado no broker.
	_, err = r.Run(context.Background(), []string{"+login", "dono_dayz", "OutraSenhaSecreta", "12345", "+quit"}, nil)
	require.NoError(t, err)
	assert.Empty(t, b.Snapshot(), "comandos com segredo apos +login nunca entram no stream")
}
