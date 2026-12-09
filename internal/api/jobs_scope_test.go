package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
)

func TestJobsScopeFilteringByInstanceAndGlobalRole(t *testing.T) {
	h := newRemote(t)
	ctx := context.Background()

	// Operador restrito apenas a chernarus_1 (sem papel global).
	opCh1, _, err := h.svc.CreateUser(ctx, "op_ch1", "SenhaOperador!123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, opCh1.ID, "chernarus_1", auth.RoleModerator))

	// Viewer global (enxerga todas as instancias e jobs globais).
	globalViewer, _, err := h.svc.CreateUser(ctx, "global_viewer", "SenhaViewer!1234", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, globalViewer.ID, "", auth.RoleViewer))

	// Popula jobs em ambas as filas: chernarus_1, deerisle_1 e global (instance_id NULL).
	_, err = h.st.Write.Exec(`INSERT INTO jobs (id, queue, instance_id, job_type, status, requested_by, created_at) VALUES
		('J_STEAM_CH1', 'steamcmd', 'chernarus_1', 'deploy', 'completed', 'dono', 1),
		('J_STEAM_DE1', 'steamcmd', 'deerisle_1', 'deploy', 'completed', 'dono', 2),
		('J_STEAM_GLOBAL', 'steamcmd', NULL, 'download_mod', 'completed', 'dono', 3),
		('J_INST_CH1', 'instance', 'chernarus_1', 'restart', 'completed', 'dono', 4),
		('J_INST_DE1', 'instance', 'deerisle_1', 'restart', 'completed', 'dono', 5)`)
	require.NoError(t, err)

	opTok, _ := h.login("op_ch1", "SenhaOperador!123")
	gViewTok, _ := h.login("global_viewer", "SenhaViewer!1234")
	ownerTok, _ := h.login("dono", ownerPW)

	jobIDs := func(tok, path string) []string {
		t.Helper()
		resp, body := h.do(http.MethodGet, path, tok, nil, nil)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		var list []api.Job
		require.NoError(t, json.Unmarshal(body, &list))
		ids := make([]string, 0, len(list))
		for _, j := range list {
			ids = append(ids, j.ID)
		}
		return ids
	}

	// 1. Operador restrito a chernarus_1 ve apenas os jobs da sua instancia (nunca deerisle_1 nem globais).
	assert.Equal(t, []string{"J_STEAM_CH1"}, jobIDs(opTok, "/v1/jobs?queue=steamcmd"))
	assert.Equal(t, []string{"J_INST_CH1"}, jobIDs(opTok, "/v1/jobs?queue=instance"))

	// GET /v1/jobs/{id} tambem respeita o escopo do operador.
	resp, _ := h.do(http.MethodGet, "/v1/jobs/J_STEAM_CH1", opTok, nil, nil)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	resp, _ = h.do(http.MethodGet, "/v1/jobs/J_STEAM_DE1", opTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = h.do(http.MethodGet, "/v1/jobs/J_STEAM_GLOBAL", opTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// 2. Viewer global e Owner veem jobs de todas as instancias e jobs globais.
	for _, tok := range []string{gViewTok, ownerTok} {
		assert.ElementsMatch(t, []string{"J_STEAM_CH1", "J_STEAM_DE1", "J_STEAM_GLOBAL"}, jobIDs(tok, "/v1/jobs?queue=steamcmd"))
		assert.ElementsMatch(t, []string{"J_INST_CH1", "J_INST_DE1"}, jobIDs(tok, "/v1/jobs?queue=instance"))
		resp, _ = h.do(http.MethodGet, "/v1/jobs/J_STEAM_GLOBAL", tok, nil, nil)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	}
}
