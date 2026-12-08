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

func TestContentValidateInteractiveEndpointsAndRBAC(t *testing.T) {
	h := newRemote(t)
	ctx := context.Background()

	root := filepath.Join(t.TempDir(), "chernarus_1")
	mission := filepath.Join(root, "server", "mpmissions", "f")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", "types.xml"), []byte(`<types>
    <type name="ImprovisedExplosive">
        <nominal>5</nominal>
        <min>2</min>
        <lifetime>3600</lifetime>
        <restock>0</restock>
        <cost>100</cost>
        <flags count_in_map="1" crafted="1" deloot="0"/>
    </type>
    <type name="ExtraDup">
        <nominal>3</nominal>
        <min>1</min>
    </type>
    <type name="extradup">
        <nominal>1</nominal>
    </type>
</types>
`), 0o640))
	_, err := h.st.Write.Exec(`UPDATE instances SET root_path = ? WHERE id = 'chernarus_1'`, root)
	require.NoError(t, err)

	// 1. Nao autenticado -> 401
	resp, body := h.do("GET", "/v1/instances/chernarus_1/content/validate", "", nil, nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, string(body))

	// 2. Viewer consegue ler validate (com target, fix e remove), mas recebe 403 ao tentar aplicar fix/remocao
	uViewer, _, err := h.svc.CreateUser(ctx, "val_viewer", "senha-viewer-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uViewer.ID, "chernarus_1", auth.RoleViewer))
	viewerTok, _ := h.login("val_viewer", "senha-viewer-123")

	resp, body = h.do("GET", "/v1/instances/chernarus_1/content/validate", viewerTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var probs []content.Problem
	require.NoError(t, json.Unmarshal(body, &probs))
	require.Len(t, probs, 2)

	var crafted, dup *content.Problem
	for i := range probs {
		switch probs[i].Rule {
		case content.RuleCraftedSpawn:
			crafted = &probs[i]
		case content.RuleDuplicate:
			dup = &probs[i]
		}
	}
	require.NotNil(t, crafted)
	require.NotNil(t, crafted.Target)
	assert.Equal(t, "types", crafted.Target.Screen)
	assert.Equal(t, "ImprovisedExplosive", crafted.Target.Params["q"])
	require.NotNil(t, crafted.Fix)
	require.NotNil(t, crafted.Remove)

	require.NotNil(t, dup)
	require.NotNil(t, dup.Remove)

	// Viewer bloqueado com 403 em POST /content/fix
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/fix", viewerTok, map[string]any{
		"fix_ids":   []string{crafted.Fix.ID},
		"draft_rev": 0,
	}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, string(body))

	// 3. Admin aplica correcao proposta (crafted="1") -> 200 OK
	uAdmin, _, err := h.svc.CreateUser(ctx, "val_admin", "senha-admin-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uAdmin.ID, "chernarus_1", auth.RoleAdmin))
	adminTok, _ := h.login("val_admin", "senha-admin-123")

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/fix", adminTok, map[string]any{
		"fix_ids":   []string{crafted.Fix.ID},
		"draft_rev": 0,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var fixRes struct {
		DraftRev int64    `json:"draft_rev"`
		Files    []string `json:"files"`
	}
	require.NoError(t, json.Unmarshal(body, &fixRes))
	assert.Equal(t, int64(1), fixRes.DraftRev)
	assert.Equal(t, []string{"db/types.xml"}, fixRes.Files)

	// 4. Conflito (409) ao reaplicar fix obsoleto ou draft_rev defasado
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/fix", adminTok, map[string]any{
		"fix_ids":   []string{crafted.Fix.ID},
		"draft_rev": fixRes.DraftRev,
	}, nil)
	assert.Equal(t, http.StatusConflict, resp.StatusCode, string(body))

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/fix", adminTok, map[string]any{
		"fix_ids":   []string{dup.Remove.ID},
		"draft_rev": 0,
	}, nil)
	assert.Equal(t, http.StatusConflict, resp.StatusCode, string(body))

	// 5. Admin remove o item duplicado via Remove.ID -> 200 OK e revalidacao limpa
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/fix", adminTok, map[string]any{
		"fix_ids":   []string{dup.Remove.ID},
		"draft_rev": fixRes.DraftRev,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))

	resp, body = h.do("GET", "/v1/instances/chernarus_1/content/validate", adminTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	probs = nil
	require.NoError(t, json.Unmarshal(body, &probs))
	assert.Empty(t, probs, "todos os problemas resolvidos no rascunho")
}

func TestContentValidateDeferUndeferFixGroupRBACAndAudit(t *testing.T) {
	h := newRemote(t)
	ctx := context.Background()

	root := filepath.Join(t.TempDir(), "chernarus_1")
	mission := filepath.Join(root, "server", "mpmissions", "f")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", "types.xml"), []byte(`<types>
    <type name="LifeA">
        <nominal>2</nominal>
        <lifetime>0</lifetime>
        <min>1</min>
    </type>
    <type name="LifeB">
        <nominal>2</nominal>
        <lifetime>-10</lifetime>
        <min>1</min>
    </type>
</types>
`), 0o640))
	_, err := h.st.Write.Exec(`UPDATE instances SET root_path = ? WHERE id = 'chernarus_1'`, root)
	require.NoError(t, err)

	uViewer, _, err := h.svc.CreateUser(ctx, "def_viewer", "senha-viewer-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uViewer.ID, "chernarus_1", auth.RoleViewer))
	viewerTok, _ := h.login("def_viewer", "senha-viewer-123")

	uAdmin, _, err := h.svc.CreateUser(ctx, "def_admin", "senha-admin-123", false)
	require.NoError(t, err)
	require.NoError(t, h.svc.SetRole(ctx, uAdmin.ID, "chernarus_1", auth.RoleAdmin))
	adminTok, _ := h.login("def_admin", "senha-admin-123")

	resp, body := h.do("GET", "/v1/instances/chernarus_1/content/validate", adminTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var probs []content.Problem
	require.NoError(t, json.Unmarshal(body, &probs))
	require.Len(t, probs, 2)
	var pA, pB *content.Problem
	for i := range probs {
		switch probs[i].ItemKey {
		case "LifeA:lifetime":
			pA = &probs[i]
		case "LifeB:lifetime":
			pB = &probs[i]
		}
	}
	require.NotNil(t, pA)
	require.NotNil(t, pB)
	require.NotNil(t, pA.Fix)
	assert.Equal(t, "3888000", pA.Fix.SuggestedValue)
	assert.Equal(t, content.RuleTypeInvalid+":lifetime", pA.Fix.FixGroup)

	// 1. Nao autenticado -> 401
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/validate/defer", "", map[string]any{
		"fingerprint": pA.Fingerprint,
	}, nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, string(body))

	resp, body = h.do("DELETE", "/v1/instances/chernarus_1/content/validate/defer/"+pA.Fingerprint, "", nil, nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, string(body))

	// 2. Viewer -> 403
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/validate/defer", viewerTok, map[string]any{
		"fingerprint": pA.Fingerprint,
	}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, string(body))

	resp, body = h.do("DELETE", "/v1/instances/chernarus_1/content/validate/defer/"+pA.Fingerprint, viewerTok, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, string(body))

	// 3. Admin marca LifeA como pendente -> 200 OK
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/validate/defer", adminTok, map[string]any{
		"fingerprint": pA.Fingerprint,
		"reason":      "ajuste futuro",
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var deferred content.ValidatorPendingRule
	require.NoError(t, json.Unmarshal(body, &deferred))
	assert.Equal(t, pA.Fingerprint, deferred.Fingerprint)
	assert.Equal(t, content.RuleTypeInvalid, deferred.Rule)
	assert.Equal(t, "def_admin", deferred.MarkedBy)

	// 4. Fingerprint inexistente -> 409 Conflict
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/validate/defer", adminTok, map[string]any{
		"fingerprint": "0000000000000000000000000000000000000000000000000000000000000000",
	}, nil)
	assert.Equal(t, http.StatusConflict, resp.StatusCode, string(body))

	// 5. Aplicar fix_group via API corrige LifeB (pulando LifeA que esta pendente)
	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/fix", adminTok, map[string]any{
		"fix_group": content.RuleTypeInvalid + ":lifetime",
		"draft_rev": 0,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var fixRes struct {
		DraftRev int64    `json:"draft_rev"`
		Files    []string `json:"files"`
	}
	require.NoError(t, json.Unmarshal(body, &fixRes))
	assert.Equal(t, int64(1), fixRes.DraftRev)
	assert.Equal(t, []string{"db/types.xml"}, fixRes.Files)

	// 6. Revalidacao mostra apenas LifeA marcado como deferred=true
	resp, body = h.do("GET", "/v1/instances/chernarus_1/content/validate", adminTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	probs = nil
	require.NoError(t, json.Unmarshal(body, &probs))
	require.Len(t, probs, 1)
	assert.Equal(t, pA.Fingerprint, probs[0].Fingerprint)
	assert.True(t, probs[0].Deferred)
	assert.Equal(t, "def_admin", probs[0].DeferredBy)
	assert.Equal(t, "ajuste futuro", probs[0].DeferReason)

	// 7. Admin desmarca pendente -> 200 OK
	resp, body = h.do("DELETE", "/v1/instances/chernarus_1/content/validate/defer/"+pA.Fingerprint, adminTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var undefRes struct {
		Fingerprint string `json:"fingerprint"`
		Removed     bool   `json:"removed"`
	}
	require.NoError(t, json.Unmarshal(body, &undefRes))
	assert.Equal(t, pA.Fingerprint, undefRes.Fingerprint)
	assert.True(t, undefRes.Removed)

	// 8. Erro de sintaxe XML bloqueado com 400 Bad Request ao tentar marcar pendente
	resp, body = h.do("PUT", "/v1/instances/chernarus_1/content/file?path=db/types.xml", adminTok, map[string]any{
		"content":   "<types><type name=\"Broken\"></types>",
		"draft_rev": fixRes.DraftRev,
	}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))

	resp, body = h.do("GET", "/v1/instances/chernarus_1/content/validate", adminTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	probs = nil
	require.NoError(t, json.Unmarshal(body, &probs))
	require.Len(t, probs, 1)
	assert.Equal(t, content.RuleSyntax, probs[0].Rule)

	resp, body = h.do("POST", "/v1/instances/chernarus_1/content/validate/defer", adminTok, map[string]any{
		"fingerprint": probs[0].Fingerprint,
	}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(body))

	// 9. Auditoria: content.validator_defer e content.validator_undefer registrados e cadeia SHA-256 integra
	rows, err := h.st.Read.QueryContext(ctx, `SELECT action, result, metadata_json FROM audit_logs WHERE action IN ('content.validator_defer','content.validator_undefer') ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var gotDefer, gotUndefer bool
	for rows.Next() {
		var action, result, meta string
		require.NoError(t, rows.Scan(&action, &result, &meta))
		assert.NotContains(t, meta, "senha-admin-123")
		assert.NotContains(t, meta, adminTok)
		if action == "content.validator_defer" && result == "success" {
			gotDefer = true
			assert.Contains(t, meta, pA.Fingerprint)
		}
		if action == "content.validator_undefer" && result == "success" {
			gotUndefer = true
			assert.Contains(t, meta, pA.Fingerprint)
		}
	}
	require.NoError(t, rows.Err())
	assert.True(t, gotDefer, "evento content.validator_defer deve estar em audit_logs")
	assert.True(t, gotUndefer, "evento content.validator_undefer deve estar em audit_logs")

	nVerified, err := audit.Verify(ctx, h.st)
	require.NoError(t, err, "cadeia SHA-256 de audit_logs deve permanecer integra")
	assert.Greater(t, nVerified, 0)
}
