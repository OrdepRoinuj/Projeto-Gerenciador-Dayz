package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
)

func TestContentConfigsEndpointRBACBlockedAndAudit(t *testing.T) {
	h := newRemote(t)
	ctx := context.Background()

	root := filepath.Join(t.TempDir(), "chernarus_1")
	mission := filepath.Join(root, "server", "mpmissions", "f")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	origJSON := "{\n    \"Areas\": []\n}\n"
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", "types.xml"), []byte("<types/>\n"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "cfgEffectArea.json"), []byte(origJSON), 0o640))
	_, err := h.st.Write.Exec(`UPDATE instances SET root_path = ? WHERE id = 'chernarus_1'`, root)
	require.NoError(t, err)

	uViewer, _, err := h.svc.CreateUser(ctx, "cfg_viewer", "senha-viewer-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uViewer.ID, "chernarus_1", auth.RoleViewer))
	viewerTok, _ := h.login("cfg_viewer", "senha-viewer-123")

	uAdmin, _, err := h.svc.CreateUser(ctx, "cfg_admin", "senha-admin-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uAdmin.ID, "chernarus_1", auth.RoleAdmin))
	adminTok, _ := h.login("cfg_admin", "senha-admin-123")

	// 1. T-50: abrir db/types.xml no editor bruto -> 409 com metadados de bloqueio e redirecionamento para loot
	resp, body := h.do("GET", "/v1/instances/chernarus_1/content/configs/file?path=db/types.xml", viewerTok, nil, nil)
	require.Equal(t, http.StatusConflict, resp.StatusCode, string(body))
	var blocked api.ConfigBlockedResponse
	require.NoError(t, json.Unmarshal(body, &blocked))
	assert.True(t, blocked.Blocked)
	assert.Equal(t, "loot", blocked.Editor)
	assert.Equal(t, "/content/chernarus_1/loot", blocked.RedirectPath)

	// 2. Viewer lista e le cfgEffectArea.json (200), mas recebe 403 ao tentar salvar
	resp, body = h.do("GET", "/v1/instances/chernarus_1/content/configs", viewerTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	resp, body = h.do("GET", "/v1/instances/chernarus_1/content/configs/file?path=cfgEffectArea.json", viewerTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))

	resp, body = h.do("PUT", "/v1/instances/chernarus_1/content/configs/file", viewerTok, content.SaveMissionConfigRequest{
		Path: "cfgEffectArea.json", Content: `{"Areas":[]}`, DraftRev: 0,
	}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, string(body))

	// 3. Admin recebe 400 para JSON malformado, 409 para db/types.xml e 200 para JSON valido no rascunho
	resp, body = h.do("PUT", "/v1/instances/chernarus_1/content/configs/file", adminTok, content.SaveMissionConfigRequest{
		Path: "cfgEffectArea.json", Content: `{"Areas": [}`, DraftRev: 0,
	}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))

	resp, body = h.do("PUT", "/v1/instances/chernarus_1/content/configs/file", adminTok, content.SaveMissionConfigRequest{
		Path: "db/types.xml", Content: `<types/>`, DraftRev: 0,
	}, nil)
	assert.Equal(t, http.StatusConflict, resp.StatusCode, string(body))

	resp, body = h.do("PUT", "/v1/instances/chernarus_1/content/configs/file", adminTok, content.SaveMissionConfigRequest{
		Path: "cfgEffectArea.json", Content: "{\n    \"Areas\": [{\"AreaName\": \"Rify\"}]\n}\n", DraftRev: 0,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var saved content.SaveMissionConfigResult
	require.NoError(t, json.Unmarshal(body, &saved))
	assert.Equal(t, int64(1), saved.DraftRev)
	assert.Equal(t, "json", saved.Format)

	// Disco permanece intocado
	diskBytes, err := os.ReadFile(filepath.Join(mission, "cfgEffectArea.json"))
	require.NoError(t, err)
	assert.Equal(t, origJSON, string(diskBytes))

	// Cadeia de auditoria valida com content.config_save
	verified, err := audit.Verify(ctx, h.st)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, verified, 1)

	var count int
	require.NoError(t, h.st.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs WHERE instance_id = 'chernarus_1' AND action = 'content.config_save' AND result = 'success'`).Scan(&count))
	assert.Equal(t, 1, count)
}
