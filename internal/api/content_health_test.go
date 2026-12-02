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

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
)

func TestContentHealthEndpointAndRBAC(t *testing.T) {
	h := newRemote(t)
	ctx := context.Background()

	// Cria uma missao real no RootPath temporario para chernarus_1
	root := filepath.Join(t.TempDir(), "chernarus_1")
	mission := filepath.Join(root, "server", "mpmissions", "f")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", "types.xml"), []byte(`<types>
    <type name="AKM">
        <nominal>10</nominal>
        <min>5</min>
        <lifetime>14400</lifetime>
        <restock>0</restock>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="weapons"/>
        <usage name="Military"/>
    </type>
    <type name="OrphanTool">
        <nominal>4</nominal>
        <min>2</min>
        <lifetime>3600</lifetime>
        <restock>0</restock>
        <cost>100</cost>
        <flags count_in_map="1" crafted="0" deloot="0"/>
        <category name="tools"/>
        <usage name="Industrial"/>
    </type>
</types>
`), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "mapgroupproto.xml"), []byte(`<prototype>
    <groups>
        <group name="Land_Mil_Barracks1" lootmax="4">
            <usage name="Military"/>
            <container name="lootFloor" lootmax="4">
                <category name="weapons"/>
                <point pos="1 0 1"/>
                <point pos="2 0 2"/>
                <point pos="3 0 3"/>
                <point pos="4 0 4"/>
            </container>
        </group>
    </groups>
</prototype>
`), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "mapgrouppos.xml"), []byte(`<map>
    <group name="Land_Mil_Barracks1" pos="100 0 100" rpy="0 0 0" a="0"/>
    <group name="Land_Mil_Barracks1" pos="200 0 200" rpy="0 0 0" a="0"/>
</map>
`), 0o640))
	_, err := h.st.Write.Exec(`UPDATE instances SET root_path = ? WHERE id = 'chernarus_1'`, root)
	require.NoError(t, err)

	// 1. Nao autenticado -> 401 no formato padrao JSON
	resp, body := h.do("GET", "/v1/instances/chernarus_1/content/health", "", nil, nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, string(body))
	var errBody map[string]any
	require.NoError(t, json.Unmarshal(body, &errBody))
	assert.NotEmpty(t, errBody["error"])

	// 2. Usuario sem papel em chernarus_1 (apenas Viewer em deerisle_1) -> 403 no formato padrao JSON
	uOther, _, err := h.svc.CreateUser(ctx, "outro_viewer", "senha-viewer-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uOther.ID, "deerisle_1", auth.RoleViewer))
	otherTok, _ := h.login("outro_viewer", "senha-viewer-123")
	resp, body = h.do("GET", "/v1/instances/chernarus_1/content/health", otherTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, string(body))
	errBody = map[string]any{}
	require.NoError(t, json.Unmarshal(body, &errBody))
	assert.Contains(t, errBody["error"], "permissao insuficiente")

	// 3. Usuario com papel Viewer em chernarus_1 -> 200 OK com relatorio completo
	uViewer, _, err := h.svc.CreateUser(ctx, "leitor", "senha-leitor-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uViewer.ID, "chernarus_1", auth.RoleViewer))
	viewerTok, _ := h.login("leitor", "senha-leitor-123")
	resp, body = h.do("GET", "/v1/instances/chernarus_1/content/health", viewerTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))

	var rep content.EconomyHealthReport
	require.NoError(t, json.Unmarshal(body, &rep))
	assert.Equal(t, "chernarus_1", rep.InstanceID)
	assert.True(t, rep.HasMapData)
	assert.Equal(t, 2, rep.Summary.TotalTypes)
	assert.Equal(t, 1, rep.Summary.DeadLoot, "OrphanTool tem 0 pontos elegiveis")
	assert.Equal(t, 1, rep.Summary.OverloadedLoot, "AKM nominal 10 > 8 pontos (2x4)")
}
