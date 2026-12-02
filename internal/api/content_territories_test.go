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

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
)

func TestContentTerritoriesEndpointRBACAndAudit(t *testing.T) {
	h := newRemote(t)
	ctx := context.Background()

	root := filepath.Join(t.TempDir(), "chernarus_1")
	mission := filepath.Join(root, "server", "mpmissions", "f")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "env"), 0o750))
	cfgEnv := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<env>
    <territories>
        <file path="env/zombie_territories.xml"/>
        <territory type="Ambient" name="Zombie" behavior="DZZombieBeh">
            <file usable="zombie_territories"/>
        </territory>
    </territories>
</env>
`
	origZombies := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<territory-type>
    <!-- Comentario original -->
    <territory color="4294901760">
        <zone name="InfectedTown" smin="0" smax="0" dmin="2" dmax="4" x="6500" z="2500" r="80"/>
    </territory>
</territory-type>
`
	require.NoError(t, os.WriteFile(filepath.Join(mission, "cfgenvironment.xml"), []byte(cfgEnv), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "env", "zombie_territories.xml"), []byte(origZombies), 0o640))
	_, err := h.st.Write.Exec(`UPDATE instances SET root_path = ? WHERE id = 'chernarus_1'`, root)
	require.NoError(t, err)

	uViewer, _, err := h.svc.CreateUser(ctx, "ter_viewer", "senha-viewer-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uViewer.ID, "chernarus_1", auth.RoleViewer))
	viewerTok, _ := h.login("ter_viewer", "senha-viewer-123")

	uAdmin, _, err := h.svc.CreateUser(ctx, "ter_admin", "senha-admin-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uAdmin.ID, "chernarus_1", auth.RoleAdmin))
	adminTok, _ := h.login("ter_admin", "senha-admin-123")

	// 1. Viewer le territórios (200) mas recebe 403 ao tentar mutar
	resp, body := h.do("GET", "/v1/instances/chernarus_1/content/territories", viewerTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var view content.TerritoriesView
	require.NoError(t, json.Unmarshal(body, &view))
	require.Len(t, view.Files, 1)
	assert.Equal(t, "env/zombie_territories.xml", view.Files[0].Path)
	assert.Equal(t, 1, view.Files[0].ZoneCount)

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/territories/zone", viewerTok, content.SaveTerritoryZoneRequest{
		Action: "add", File: "env/zombie_territories.xml", GroupIndex: 0,
		Name: "ViewerZone", X: 1000, Z: 1000, R: 50, SMin: 0, SMax: 0, DMin: 1, DMax: 2, DraftRev: 0,
	}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, string(body))

	// 2. Admin recebe 400 para raio invalido e para path traversal
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/territories/zone", adminTok, content.SaveTerritoryZoneRequest{
		Action: "add", File: "env/zombie_territories.xml", GroupIndex: 0,
		Name: "BadRadius", X: 1000, Z: 1000, R: 0, SMin: 0, SMax: 0, DMin: 1, DMax: 2, DraftRev: 0,
	}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/territories/zone", adminTok, content.SaveTerritoryZoneRequest{
		Action: "add", File: "../db/types.xml", GroupIndex: 0,
		Name: "Traversal", X: 1000, Z: 1000, R: 50, SMin: 0, SMax: 0, DMin: 1, DMax: 2, DraftRev: 0,
	}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))

	// 3. Admin adiciona, edita e remove zona apenas no rascunho
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/territories/zone", adminTok, content.SaveTerritoryZoneRequest{
		Action: "add", File: "env/zombie_territories.xml", GroupIndex: 0,
		Name: "InfectedPort", X: 7200, Z: 3100, R: 120, SMin: 0, SMax: 1, DMin: 3, DMax: 6, DraftRev: 0,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var addRes content.TerritoryMutationResult
	require.NoError(t, json.Unmarshal(body, &addRes))
	assert.Equal(t, int64(1), addRes.DraftRev)
	assert.Equal(t, 1, addRes.ZoneIndex)

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/territories/zone", adminTok, content.SaveTerritoryZoneRequest{
		Action: "update", File: "env/zombie_territories.xml", GroupIndex: 0, ZoneIndex: 1,
		Name: "InfectedPortV2", X: 7250, Z: 3150, R: 140, SMin: 0, SMax: 2, DMin: 4, DMax: 7, DraftRev: addRes.DraftRev,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var updRes content.TerritoryMutationResult
	require.NoError(t, json.Unmarshal(body, &updRes))
	assert.Equal(t, int64(2), updRes.DraftRev)

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/territories/zone", adminTok, content.SaveTerritoryZoneRequest{
		Action: "delete", File: "env/zombie_territories.xml", GroupIndex: 0, ZoneIndex: 1, DraftRev: updRes.DraftRev,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))

	// Disco permanece 100% intocado
	diskBytes, err := os.ReadFile(filepath.Join(mission, "env", "zombie_territories.xml"))
	require.NoError(t, err)
	assert.Equal(t, origZombies, string(diskBytes))

	// Cadeia de auditoria valida e contendo content.territories_save
	verified, err := audit.Verify(ctx, h.st)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, verified, 3)

	var count int
	require.NoError(t, h.st.Read.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_logs WHERE instance_id = 'chernarus_1' AND action = 'content.territories_save' AND result = 'success'`,
	).Scan(&count))
	assert.Equal(t, 3, count)
}
