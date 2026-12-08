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

func TestContentEconomyCoreRBACAndAudit(t *testing.T) {
	h := newRemote(t)
	ctx := context.Background()

	root := filepath.Join(t.TempDir(), "chernarus_1")
	mission := filepath.Join(root, "server", "mpmissions", "f")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	ecoOrig := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<economycore>
    <classes>
        <rootclass name="DefaultWeapon"/>
    </classes>
</economycore>
`
	typesOrig := `<types>
    <type name="AKM">
        <nominal>10</nominal>
    </type>
    <type name="M4A1">
        <nominal>5</nominal>
    </type>
</types>
`
	require.NoError(t, os.WriteFile(filepath.Join(mission, "cfgeconomycore.xml"), []byte(ecoOrig), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", "types.xml"), []byte(typesOrig), 0o640))
	_, err := h.st.Write.Exec(`UPDATE instances SET root_path = ? WHERE id = 'chernarus_1'`, root)
	require.NoError(t, err)

	uViewer, _, err := h.svc.CreateUser(ctx, "eco_viewer", "senha-viewer-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uViewer.ID, "chernarus_1", auth.RoleViewer))
	viewerTok, _ := h.login("eco_viewer", "senha-viewer-123")

	uAdmin, _, err := h.svc.CreateUser(ctx, "eco_admin", "senha-admin-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uAdmin.ID, "chernarus_1", auth.RoleAdmin))
	adminTok, _ := h.login("eco_admin", "senha-admin-123")

	// 1. Viewer consegue GET .../economy-core (200)
	resp, body := h.do("GET", "/v1/instances/chernarus_1/content/economy-core", viewerTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var view content.EconomyCoreView
	require.NoError(t, json.Unmarshal(body, &view))
	assert.True(t, view.Exists)
	require.Len(t, view.RootClasses, 1)
	assert.Equal(t, "DefaultWeapon", view.RootClasses[0].Name)

	// 2. Viewer recebe 403 nas rotas POST (ce, rootclasses, split)
	for _, tc := range []struct {
		path string
		body any
	}{
		{"/v1/instances/chernarus_1/content/economy-core/ce", content.EconomyCoreCERequest{Action: "add", Folder: "custom", Name: "x.xml", Type: "types"}},
		{"/v1/instances/chernarus_1/content/economy-core/rootclasses", content.RootClassRequest{Action: "add", Name: "CarScript"}},
		{"/v1/instances/chernarus_1/content/economy-core/split", content.SplitTypesRequest{SourceFile: "db/types.xml", Classnames: []string{"AKM"}, TargetFolder: "custom", TargetFile: "w.xml", Mode: "move"}},
	} {
		resp, body = h.do("POST", tc.path, viewerTok, tc.body, nil)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, "%s: %s", tc.path, string(body))
	}

	// 3. Admin consegue executar ce, rootclasses e split no rascunho (disco intacto) + auditoria integra
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/economy-core/ce", adminTok, content.EconomyCoreCERequest{
		Action: "add", Folder: "custom", Name: "ev.xml", Type: "events", DraftRev: 0,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var mut content.EconomyCoreMutationResult
	require.NoError(t, json.Unmarshal(body, &mut))
	assert.Equal(t, int64(1), mut.DraftRev)

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/economy-core/rootclasses", adminTok, content.RootClassRequest{
		Action: "add", Name: "CarScript", Act: "car", DraftRev: mut.DraftRev,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.NoError(t, json.Unmarshal(body, &mut))
	assert.Equal(t, int64(2), mut.DraftRev)

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/economy-core/split", adminTok, content.SplitTypesRequest{
		SourceFile: "db/types.xml", Classnames: []string{"AKM"}, TargetFolder: "custom", TargetFile: "weapons_types.xml", Mode: "move", DraftRev: mut.DraftRev,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var splitRes content.SplitTypesResult
	require.NoError(t, json.Unmarshal(body, &splitRes))
	assert.Equal(t, int64(3), splitRes.DraftRev)
	assert.Equal(t, 1, splitRes.Count)
	assert.Equal(t, "custom/weapons_types.xml", splitRes.TargetPath)

	// Disco permanece intacto
	diskEco, err := os.ReadFile(filepath.Join(mission, "cfgeconomycore.xml"))
	require.NoError(t, err)
	assert.Equal(t, ecoOrig, string(diskEco))
	_, statErr := os.Stat(filepath.Join(mission, "custom", "weapons_types.xml"))
	assert.True(t, os.IsNotExist(statErr))

	// Cadeia de auditoria valida
	verified, err := audit.Verify(ctx, h.st)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, verified, 3)

	rows, err := h.st.Read.QueryContext(ctx, `SELECT action, result FROM audit_logs WHERE instance_id = 'chernarus_1' AND action IN ('content.economy_core_ce','content.economy_core_rootclass','content.types_split') ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var act, resStr string
		require.NoError(t, rows.Scan(&act, &resStr))
		got = append(got, act+":"+resStr)
	}
	assert.Equal(t, []string{
		"content.economy_core_ce:success",
		"content.economy_core_rootclass:success",
		"content.types_split:success",
	}, got)
}

func TestContentEconomyCoreImportModTypesRBACValidationAndAudit(t *testing.T) {
	h := newRemote(t)
	ctx := context.Background()

	root := filepath.Join(t.TempDir(), "chernarus_1")
	mission := filepath.Join(root, "server", "mpmissions", "f")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "cfgeconomycore.xml"), []byte("<economycore/>\n"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", "types.xml"), []byte("<types>\n    <type name=\"AKM\"><nominal>5</nominal></type>\n</types>\n"), 0o640))
	_, err := h.st.Write.Exec(`UPDATE instances SET root_path = ? WHERE id = 'chernarus_1'`, root)
	require.NoError(t, err)

	modDir := filepath.Join(t.TempDir(), "depot", "mods", "1559212036", "1")
	require.NoError(t, os.MkdirAll(filepath.Join(modDir, "Extras"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(modDir, "Extras", "a_types.xml"), []byte("<types><type name=\"ModItemA\"><nominal>2</nominal></type></types>\n"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(modDir, "Extras", "b_types.xml"), []byte("<types><type name=\"ModItemB\"><nominal>2</nominal></type></types>\n"), 0o640))
	_, err = h.st.Write.Exec(`INSERT INTO mods (workshop_id, name, source) VALUES ('1559212036','Community Framework','steam')`)
	require.NoError(t, err)
	_, err = h.st.Write.Exec(`INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, installed_at) VALUES ('1559212036','1',?,1,'h',1)`, modDir)
	require.NoError(t, err)
	_, err = h.st.Write.Exec(`INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version) VALUES ('chernarus_1','1559212036','mod',1,1,'1')`)
	require.NoError(t, err)

	uViewer, _, err := h.svc.CreateUser(ctx, "mod_viewer", "senha-viewer-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uViewer.ID, "chernarus_1", auth.RoleViewer))
	viewerTok, _ := h.login("mod_viewer", "senha-viewer-123")

	uAdmin, _, err := h.svc.CreateUser(ctx, "mod_admin", "senha-admin-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uAdmin.ID, "chernarus_1", auth.RoleAdmin))
	adminTok, _ := h.login("mod_admin", "senha-admin-123")

	// 1. Viewer bloqueado com 403
	resp, body := h.do("POST", "/v1/instances/chernarus_1/content/economy-core/mod-types", viewerTok, content.ImportModTypesRequest{
		ModID: "1559212036", TargetFolder: "custom", TargetFile: "meu_mod.xml", DraftRev: 0,
	}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, string(body))

	// 2. Validacao de path traversal (400), reservado Windows (400) e arquivo protegido (409)
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/economy-core/mod-types", adminTok, content.ImportModTypesRequest{
		ModID: "1559212036", TargetFolder: "custom", TargetFile: "../escape.xml", DraftRev: 0,
	}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/economy-core/mod-types", adminTok, content.ImportModTypesRequest{
		ModID: "1559212036", TargetFolder: "custom", TargetFile: "NUL.xml", DraftRev: 0,
	}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/economy-core/mod-types", adminTok, content.ImportModTypesRequest{
		ModID: "1559212036", TargetFolder: "db", TargetFile: "types.xml", DraftRev: 0,
	}, nil)
	assert.Equal(t, http.StatusConflict, resp.StatusCode, string(body))

	// 3. Admin consolida os 2 XMLs do mod em nome customizado limpo no rascunho (disco intacto)
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/economy-core/mod-types", adminTok, content.ImportModTypesRequest{
		ModID: "1559212036", TargetFolder: "custom", TargetFile: "meu_cf.xml", DraftRev: 0,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var res content.ImportModTypesResult
	require.NoError(t, json.Unmarshal(body, &res))
	assert.Equal(t, "custom/meu_cf.xml", res.TargetPath)
	assert.Equal(t, 2, res.AddedCount)
	assert.ElementsMatch(t, []string{"cfgeconomycore.xml", "custom/meu_cf.xml"}, res.Files)

	_, statErr := os.Stat(filepath.Join(mission, "custom", "meu_cf.xml"))
	assert.True(t, os.IsNotExist(statErr), "disco nao muda antes da publicacao")

	// 4. Auditoria integra (audit.Verify) com content.economy_core_mod_types registrado
	nVerified, err := audit.Verify(ctx, h.st)
	require.NoError(t, err)
	assert.Greater(t, nVerified, 0)
	var count int
	require.NoError(t, h.st.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs WHERE instance_id = 'chernarus_1' AND action = 'content.economy_core_mod_types' AND result = 'success'`).Scan(&count))
	assert.Equal(t, 1, count)
}
