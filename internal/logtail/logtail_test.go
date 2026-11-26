package logtail_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/logtail"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestTailAndNewest(t *testing.T) {
	dir := t.TempDir()
	var lines []string
	for i := range 5000 {
		lines = append(lines, fmt.Sprintf("linha %04d com algum texto para ocupar espaco", i))
	}
	old := filepath.Join(dir, "DayZServer_x64_old.RPT")
	require.NoError(t, os.WriteFile(old, []byte("antigo\n"), 0o640))
	past := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(old, past, past))
	cur := filepath.Join(dir, "DayZServer_x64_new.RPT")
	require.NoError(t, os.WriteFile(cur, []byte(strings.Join(lines, "\r\n")+"\r\n"), 0o640))

	p, err := logtail.Newest(dir, "rpt")
	require.NoError(t, err)
	assert.Equal(t, cur, p)
	out, size, err := logtail.Tail(p, 3)
	require.NoError(t, err)
	assert.Equal(t, 3, strings.Count(string(out), "\n"))
	assert.Contains(t, string(out), "linha 4999")
	st, _ := os.Stat(cur)
	assert.Equal(t, st.Size(), size)

	_, err = logtail.Newest(dir, "xml")
	require.Error(t, err)
	_, err = logtail.Newest(dir, "crash")
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestFollowAppendsAndSwitchesOnRestart(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "DayZServer_x64_1.RPT")
	require.NoError(t, os.WriteFile(first, []byte("boot\n"), 0o640))
	ctx, cancel := context.WithCancel(context.Background())
	out := &syncBuf{}
	done := make(chan struct{})
	go func() {
		_ = logtail.Follow(ctx, dir, "rpt", first, 5, out, nil, 20*time.Millisecond)
		close(done)
	}()

	f, _ := os.OpenFile(first, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("jogador conectou\n")
	_ = f.Close()
	require.Eventually(t, func() bool { return strings.Contains(out.String(), "jogador conectou") }, 2*time.Second, 10*time.Millisecond)

	time.Sleep(30 * time.Millisecond)
	second := filepath.Join(dir, "DayZServer_x64_2.RPT") // restart: arquivo novo
	require.NoError(t, os.WriteFile(second, []byte("novo boot\n"), 0o640))
	require.Eventually(t, func() bool { return strings.Contains(out.String(), "==> DayZServer_x64_2.RPT <==\nnovo boot") }, 2*time.Second, 10*time.Millisecond)
	assert.NotContains(t, out.String(), "boot\nboot", "nao repete o que ja tinha sido mostrado")
	cancel()
	<-done
}
