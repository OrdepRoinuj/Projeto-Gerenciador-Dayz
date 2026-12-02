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

func TestContentDefinitionsRBACAndAudit(t *testing.T) {
	h := newRemote(t)
	ctx := context.Background()

	root := filepath.Join(t.TempDir(), "chernarus_1")
	mission := filepath.Join(root, "server", "mpmissions", "f")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	limitsOrig := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<lists>
    <categories>
        <category name="weapons"/>
    </categories>
    <tags>
        <tag name="floor"/>
    </tags>
    <usageflags>
        <usage name="Military"/>
    </usageflags>
    <valueflags>
        <value name="Tier1"/>
    </valueflags>
</lists>
`
	typesOrig := `<types>
    <type name="AKM">
        <nominal>10</nominal>
        <usage name="Military"/>
    </type>
</types>
`
	require.NoError(t, os.WriteFile(filepath.Join(mission, "cfglimitsdefinition.xml"), []byte(limitsOrig), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", "types.xml"), []byte(typesOrig), 0o640))
	_, err := h.st.Write.Exec(`UPDATE instances SET root_path = ? WHERE id = 'chernarus_1'`, root)
	require.NoError(t, err)

	// Cria Viewer e Admin em chernarus_1
	uViewer, _, err := h.svc.CreateUser(ctx, "def_viewer", "senha-viewer-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uViewer.ID, "chernarus_1", auth.RoleViewer))
	viewerTok, _ := h.login("def_viewer", "senha-viewer-123")

	uAdmin, _, err := h.svc.CreateUser(ctx, "def_admin", "senha-admin-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uAdmin.ID, "chernarus_1", auth.RoleAdmin))
	adminTok, _ := h.login("def_admin", "senha-admin-123")

	// 1. Viewer consegue ler definitions e usages (200)
	resp, body := h.do("GET", "/v1/instances/chernarus_1/content/definitions", viewerTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var view content.DefinitionsView
	require.NoError(t, json.Unmarshal(body, &view))
	assert.Equal(t, []string{"Military"}, view.Usages)

	resp, body = h.do("GET", "/v1/instances/chernarus_1/content/definitions/usages?kind=usage&name=Military", viewerTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var usages content.DefinitionUsages
	require.NoError(t, json.Unmarshal(body, &usages))
	assert.Equal(t, 1, usages.Total)

	// 2. Viewer recebe 403 em add / rename / delete
	for _, tc := range []struct {
		path string
		body any
	}{
		{"/v1/instances/chernarus_1/content/definitions/add", content.AddDefinitionRequest{Kind: "usage", Name: "Police", DraftRev: 0}},
		{"/v1/instances/chernarus_1/content/definitions/rename", content.RenameDefinitionRequest{Kind: "usage", OldName: "Military", NewName: "Mil2", UpdateUsages: true, DraftRev: 0}},
		{"/v1/instances/chernarus_1/content/definitions/delete", content.DeleteDefinitionRequest{Kind: "usage", Name: "Military", RemoveUsages: true, DraftRev: 0}},
	} {
		resp, body = h.do("POST", tc.path, viewerTok, tc.body, nil)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, "%s: %s", tc.path, string(body))
	}

	// 3. Admin consegue add, rename e delete no rascunho (disco intacto) + auditoria integra
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/definitions/add", adminTok, content.AddDefinitionRequest{
		Kind: "usage", Name: "Police", DraftRev: 0,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var res content.DefinitionMutationResult
	require.NoError(t, json.Unmarshal(body, &res))
	assert.Equal(t, int64(1), res.DraftRev)

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/definitions/rename", adminTok, content.RenameDefinitionRequest{
		Kind: "usage", OldName: "Military", NewName: "MilOps", UpdateUsages: true, DraftRev: res.DraftRev,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.NoError(t, json.Unmarshal(body, &res))
	assert.Equal(t, int64(2), res.DraftRev)
	assert.Equal(t, 1, res.UpdatedUsages)

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/definitions/delete", adminTok, content.DeleteDefinitionRequest{
		Kind: "usage", Name: "Police", DraftRev: res.DraftRev,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.NoError(t, json.Unmarshal(body, &res))
	assert.Equal(t, int64(3), res.DraftRev)

	// Disco permanece inalterado ate publicacao
	diskLimits, err := os.ReadFile(filepath.Join(mission, "cfglimitsdefinition.xml"))
	require.NoError(t, err)
	assert.Equal(t, limitsOrig, string(diskLimits))

	// Cadeia de auditoria valida e contendo as 3 acoes
	verified, err := audit.Verify(ctx, h.st)
	require.NoError(t, err, "cadeia de auditoria deve continuar integra")
	assert.GreaterOrEqual(t, verified, 3)

	rows, err := h.st.Read.QueryContext(ctx, `SELECT action, result FROM audit_logs WHERE instance_id = 'chernarus_1' AND action LIKE 'content.definitions_%' ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var gotActions []string
	for rows.Next() {
		var act, resStr string
		require.NoError(t, rows.Scan(&act, &resStr))
		gotActions = append(gotActions, act+":"+resStr)
	}
	assert.Equal(t, []string{
		"content.definitions_add:success",
		"content.definitions_rename:success",
		"content.definitions_delete:success",
	}, gotActions)
}
