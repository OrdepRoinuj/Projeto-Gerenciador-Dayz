package alerts_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/alerts"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

func TestValidateWebhook(t *testing.T) {
	assert.NoError(t, alerts.ValidateWebhook("https://discord.com/api/webhooks/123/abc"))
	assert.NoError(t, alerts.ValidateWebhook("https://ptb.discord.com/api/webhooks/123/abc"))
	for _, bad := range []string{"http://discord.com/api/webhooks/1/a", "https://evil.example/api/webhooks/1/a", "https://discord.com/channels/1", "nada"} {
		assert.Error(t, alerts.ValidateWebhook(bad), bad)
	}
}

type hook struct {
	mu    sync.Mutex
	posts []string
	limit int // responde 429 nas primeiras N chamadas
}

func (h *hook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.limit > 0 {
		h.limit--
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"retry_after": 0.05}`))
		return
	}
	var body struct {
		Embeds []struct {
			Title       string `json:"title"`
			Description string `json:"description"`
			Footer      *struct {
				Text string `json:"text"`
			} `json:"footer"`
		} `json:"embeds"`
	}
	_ = json.Unmarshal(b, &body)
	for _, e := range body.Embeds {
		footer := ""
		if e.Footer != nil {
			footer = e.Footer.Text
		}
		h.posts = append(h.posts, e.Title+" | "+e.Description+" | "+footer)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *hook) all() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.posts, "\n")
}

func TestAlerts(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{ID: "chernarus_1", Name: "C", RootPath: `C:\x`, MissionTemplate: "t",
		MissionFolder: "f", GamePort: 2302, QueryPort: 27016, RconPort: 2310, RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1}))
	_, err = st.Write.Exec(`UPDATE instances SET status='running' WHERE id='chernarus_1'`)
	require.NoError(t, err)
	require.NoError(t, audit.New(st).Record(ctx, audit.Entry{ActorType: audit.ActorSystem, ActorID: "ordd", Action: "teste", Result: audit.ResultSuccess}))

	h := &hook{limit: 1}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	svc := &alerts.Service{URL: srv.URL + "/api/webhooks/1/token-secreto", Store: st, Interval: 20 * time.Millisecond, FirstAnchor: time.Nanosecond}
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { svc.Run(rctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	require.Eventually(t, func() bool { return strings.Contains(h.all(), "Âncora da auditoria") }, 3*time.Second, 20*time.Millisecond, "ancora apos 429 e retry")
	time.Sleep(60 * time.Millisecond) // primeira leitura das instancias so monta o estado
	_, err = st.Write.Exec(`UPDATE instances SET status='crash_loop', last_boot_failure_json='{"code":"missing_addon","message":"Missing addon X"}' WHERE id='chernarus_1'`)
	require.NoError(t, err)
	now := time.Now().UnixMilli() + 1000
	_, err = st.Write.Exec(`INSERT INTO jobs (id, queue, instance_id, job_type, status, requested_by, created_at, finished_at, error_message)
		VALUES ('J1','steamcmd','chernarus_1','download_mod','failed','system',1,?,'steam_guard: codigo necessario')`, now)
	require.NoError(t, err)
	svc.Event("chernarus_1", "instance.mem_restart", map[string]any{"private_mb": int64(9000), "limit_mb": int64(8000)})
	svc.Event("", "mfa.locked", map[string]any{"user_id": "u1", "username": "dono", "attempts": 5, "lockout_minutes": 15})

	require.Eventually(t, func() bool {
		a := h.all()
		return strings.Contains(a, "Crash loop · chernarus_1") && strings.Contains(a, "Missing addon X") &&
			strings.Contains(a, "Job falhou: download_mod") && strings.Contains(a, "steam_guard") && strings.Contains(a, "Restart por memória") &&
			strings.Contains(a, "MFA bloqueado por falhas consecutivas") && strings.Contains(a, "dono")
	}, 3*time.Second, 20*time.Millisecond, h.all())

	_, err = st.Write.Exec(`UPDATE instances SET status='running' WHERE id='chernarus_1'`)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(h.all(), "Instância recuperada") }, 3*time.Second, 20*time.Millisecond)
	assert.NotContains(t, h.all(), "token-secreto")
	assert.Contains(t, h.all(), "ToxicLoopZ · ORD Modding")
	assert.NotContains(t, h.all(), "DIE")
	assert.NotContains(t, h.all(), "Divisão ADM")
}

func TestDisabledDoesNothing(t *testing.T) {
	var s *alerts.Service
	s.Notify(alerts.Message{Title: "x"}) // nil seguro
	s2 := &alerts.Service{}
	assert.False(t, s2.Enabled())
	s2.Notify(alerts.Message{Title: "x"})
}
