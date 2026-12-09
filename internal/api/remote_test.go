package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/auth"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

const ownerPW = "senha-do-dono-123"

type remote struct {
	t    *testing.T
	url  string
	st   *store.Store
	svc  *auth.Service
	sup  *fakeSup
	totp string     // segredo do owner
	now  *time.Time // relogio do auth.Service
}

func newRemote(t *testing.T) *remote {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	for _, id := range []string{"chernarus_1", "deerisle_1"} {
		slot := int64(len(id) % 2)
		require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{ID: id, Name: id, RootPath: `C:\x\` + id,
			MissionTemplate: "t", MissionFolder: "f", PortSlot: slot, GamePort: 2302 + 100*slot, QueryPort: 27016 + 10*slot,
			RconPort: 2310 + 100*slot, RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1}))
		require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{InstanceID: id, Hostname: id, AdminPasswordEnc: "x", MaxPlayers: 10}))
	}
	key, _ := secrets.GenerateKey()
	box, _ := secrets.NewBox(key)
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	svc := &auth.Service{Store: st, Box: box, Secret: []byte("0123456789abcdef0123456789abcdef"), AccessTTL: 15 * time.Minute, RefreshTTL: time.Hour,
		Now: func() time.Time { return now }}
	_, enr, err := svc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)
	sup := &fakeSup{st: st}
	srv := &api.Server{Store: st, Sup: sup, Audit: audit.New(st), Auth: svc, Version: "teste",
		Content: &content.Service{Cfg: &config.Config{ContentMaxFileMB: 1}, Store: st}, ContentMaxMB: 1}
	hs := httptest.NewServer(srv.RemoteHandler())
	t.Cleanup(func() {
		hs.Close()
		srv.WaitAsyncOps()
	})
	return &remote{t: t, url: hs.URL, st: st, svc: svc, sup: sup, totp: enr.Secret, now: &now}
}

func (h *remote) do(method, path, token string, body any, hdr map[string]string) (*http.Response, []byte) {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, h.url+path, rd)
	require.NoError(h.t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(h.t, err)
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func (h *remote) login(user, pw string) (string, *http.Cookie) {
	h.t.Helper()
	resp, body := h.do("POST", "/api/auth/login", "", api.LoginRequest{Username: user, Password: pw}, nil)
	require.Equal(h.t, http.StatusOK, resp.StatusCode, string(body))
	var sess auth.Session
	require.NoError(h.t, json.Unmarshal(body, &sess))
	for _, c := range resp.Cookies() {
		if c.Name == api.RefreshCookie {
			return sess.AccessToken, c
		}
	}
	h.t.Fatal("sem cookie de refresh")
	return "", nil
}

// otp avanca o relogio um passo (cada codigo vale uma vez) e gera o codigo do momento.
func (h *remote) otp() string {
	*h.now = h.now.Add(30 * time.Second)
	code, err := totp.GenerateCode(h.totp, *h.now)
	require.NoError(h.t, err)
	return code
}

func TestRemoteLoginCookieAndRefresh(t *testing.T) {
	h := newRemote(t)
	resp, _ := h.do("GET", "/v1/instances", "", nil, nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	resp, _ = h.do("POST", "/api/auth/login", "", api.LoginRequest{Username: "dono", Password: "errada-errada"}, nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	tok, cookie := h.login("dono", ownerPW)
	assert.True(t, cookie.HttpOnly)
	assert.False(t, cookie.Secure, "HTTP local direto nao marca Secure")
	assert.Equal(t, http.SameSiteStrictMode, cookie.SameSite)
	assert.Equal(t, "/api/auth", cookie.Path)
	assert.Zero(t, cookie.MaxAge, "cookie de sessao sem Max-Age persistente")
	assert.True(t, cookie.Expires.IsZero(), "cookie de sessao sem Expires persistente")

	resp, body := h.do("GET", "/v1/instances", tok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	var list []api.Instance
	require.NoError(t, json.Unmarshal(body, &list))
	assert.Len(t, list, 2)

	resp, body = h.do("GET", "/api/auth/me", tok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var me api.Me
	require.NoError(t, json.Unmarshal(body, &me))
	assert.Equal(t, "owner", me.Global)
	assert.True(t, me.HasTOTP)

	// refresh pelo cookie; outra origem e recusada
	cookieHdr := map[string]string{"Cookie": api.RefreshCookie + "=" + cookie.Value}
	resp, _ = h.do("POST", "/api/auth/refresh", "", nil, map[string]string{"Cookie": cookieHdr["Cookie"], "Origin": "https://malicioso.example"})
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, body = h.do("POST", "/api/auth/refresh", "", nil, cookieHdr)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	// reusar o cookie antigo derruba a familia
	resp, _ = h.do("POST", "/api/auth/refresh", "", nil, cookieHdr)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	rows, _ := h.st.R.ListAuditChain(context.Background())
	found := false
	for _, r := range rows {
		if r.Action == "auth.login" && r.ActorType == "user" && r.ActorID == "dono" && r.Result == "success" {
			found = true
		}
	}
	assert.True(t, found, "login auditado como usuario")
}

func TestRemoteRBACAndMFA(t *testing.T) {
	h := newRemote(t)
	ctx := context.Background()
	owner, _ := h.login("dono", ownerPW)

	// owner cria um moderador da chernarus_1 (sem TOTP); criacao de usuario exige MFA (C7)
	resp, _ := h.do("POST", "/v1/auth/users", owner, api.UserCreate{Username: "mod", Password: "senha-do-mod-123"}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "criar usuario exige MFA")
	resp, body := h.do("POST", "/v1/auth/users", owner, api.UserCreate{Username: "mod", Password: "senha-do-mod-123"}, map[string]string{api.OTPHeader: h.otp()})
	require.Equal(t, http.StatusCreated, resp.StatusCode, string(body))
	var created api.UserCreated
	require.NoError(t, json.Unmarshal(body, &created))
	resp, body = h.do("POST", "/v1/auth/users/"+created.User.ID+"/roles", owner, api.RoleSet{InstanceID: "chernarus_1", Role: "moderator"}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))

	mod, _ := h.login("mod", "senha-do-mod-123")
	resp, body = h.do("GET", "/v1/instances", mod, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var list []api.Instance
	require.NoError(t, json.Unmarshal(body, &list))
	require.Len(t, list, 1, "so as instancias em que tem papel")
	assert.Equal(t, "chernarus_1", list[0].ID)

	resp, _ = h.do("POST", "/v1/instances/chernarus_1/start", mod, nil, nil)
	assert.Equal(t, http.StatusAccepted, resp.StatusCode, "moderador da start (202 Accepted)")
	resp, _ = h.do("POST", "/v1/instances/deerisle_1/start", mod, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "outra instancia")
	resp, _ = h.do("GET", "/v1/instances/deerisle_1", mod, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = h.do("POST", "/v1/instances/chernarus_1/relink", mod, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "relink e admin")
	resp, _ = h.do("GET", "/v1/auth/users", mod, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, _ = h.do("POST", "/v1/instances/chernarus_1/stop", mod, api.StopRequest{Force: true}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "force kill exige MFA e o moderador nao tem TOTP")

	// MFA: exclusao sem codigo e recusada; com codigo passa da autorizacao (sem provisionador: 500)
	resp, body = h.do("DELETE", "/v1/instances/deerisle_1", owner, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, string(body))
	assert.Contains(t, string(body), "TOTP")
	code := h.otp()
	resp, _ = h.do("DELETE", "/v1/instances/deerisle_1", owner, nil, map[string]string{api.OTPHeader: code})
	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode, "autorizado; provisionamento indisponivel no teste")
	resp, _ = h.do("DELETE", "/v1/instances/deerisle_1", owner, nil, map[string]string{api.OTPHeader: code})
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "mesmo codigo nao vale duas vezes")

	// API key: criacao exige MFA; key de viewer so le; key nunca faz acao com MFA
	resp, _ = h.do("POST", "/v1/auth/keys", owner, api.KeyCreate{Name: "ci", Role: "admin", ExpiresIn: "90d"}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, body = h.do("POST", "/v1/auth/keys", owner, api.KeyCreate{Name: "ci", Role: "admin", ExpiresIn: "90d"}, map[string]string{api.OTPHeader: h.otp()})
	require.Equal(t, http.StatusCreated, resp.StatusCode, string(body))
	var key auth.CreatedKey
	require.NoError(t, json.Unmarshal(body, &key))
	resp, _ = h.do("POST", "/v1/instances/chernarus_1/relink", key.Plain, nil, nil)
	assert.Equal(t, http.StatusOK, resp.StatusCode, "key admin global")
	resp, body = h.do("POST", "/v1/instances/chernarus_1/wipe", key.Plain, api.WipeRequest{Mode: "world"}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Contains(t, string(body), "API key")

	rows, _ := h.st.R.ListAuditChain(ctx)
	denied := 0
	for _, r := range rows {
		if r.Result == "denied" {
			denied++
		}
	}
	assert.GreaterOrEqual(t, denied, 5, "acessos negados ficam na auditoria")
}

func TestSPA(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	web := fstest.MapFS{
		"index.html":           {Data: []byte("<!doctype html><div id=root></div>")},
		"assets/app-abc123.js": {Data: []byte("console.log(1)")},
		"logo.svg":             {Data: []byte("<svg/>")},
	}
	srv := &api.Server{Store: st, Web: web, Version: "teste"}
	hs := httptest.NewServer(srv.RemoteHandler())
	t.Cleanup(hs.Close)
	get := func(path string) (*http.Response, string) {
		resp, err := http.Get(hs.URL + path)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}
	resp, body := get("/ops/instances/chernarus_1")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, "id=root", "rota do app devolve o index.html")
	assert.Contains(t, resp.Header.Get("Content-Security-Policy"), "default-src 'self'")
	assert.Equal(t, "no-cache", resp.Header.Get("Cache-Control"))
	assert.Equal(t, "DENY", resp.Header.Get("X-Frame-Options"))

	resp, _ = get("/assets/app-abc123.js")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Cache-Control"), "immutable")

	resp, _ = get("/assets/nao-existe.js")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "arquivo inexistente nao vira index.html")
	resp, _ = get("/api/qualquer")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	resp, _ = get("/v1/instances")
	assert.NotEqual(t, http.StatusOK, resp.StatusCode, "/v1 nao cai na SPA e continua exigindo autenticacao")

	empty := &api.Server{Store: st, Web: fstest.MapFS{".gitkeep": {}}}
	hs2 := httptest.NewServer(empty.RemoteHandler())
	t.Cleanup(hs2.Close)
	r2, err := http.Get(hs2.URL + "/")
	require.NoError(t, err)
	_ = r2.Body.Close()
	assert.Equal(t, http.StatusServiceUnavailable, r2.StatusCode, "sem build: mensagem clara")
}

func TestRemotePlayersWipesAndAuditFilters(t *testing.T) {
	h := newRemote(t)
	owner, _ := h.login("dono", ownerPW)
	resp, body := h.do("POST", "/v1/auth/users", owner, api.UserCreate{Username: "olheiro", Password: "senha-do-olheiro"}, map[string]string{api.OTPHeader: h.otp()})
	require.Equal(t, http.StatusCreated, resp.StatusCode, string(body))
	var created api.UserCreated
	require.NoError(t, json.Unmarshal(body, &created))
	resp, _ = h.do("POST", "/v1/auth/users/"+created.User.ID+"/roles", owner, api.RoleSet{InstanceID: "chernarus_1", Role: "viewer"}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	viewer, _ := h.login("olheiro", "senha-do-olheiro")

	var pr api.PlayersResponse
	resp, body = h.do("GET", "/v1/instances/chernarus_1/players", owner, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.NoError(t, json.Unmarshal(body, &pr))
	require.Len(t, pr.Players, 1)
	assert.Equal(t, "192.168.1.10", pr.Players[0].IP, "owner ve o IP")
	resp, body = h.do("GET", "/v1/instances/chernarus_1/players", viewer, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, json.Unmarshal(body, &pr))
	assert.Empty(t, pr.Players[0].IP, "viewer nao ve IP")
	assert.Empty(t, pr.Players[0].GUID, "viewer nao ve GUID")
	assert.Equal(t, "Fulano", pr.Players[0].Name)

	resp, body = h.do("GET", "/v1/instances/chernarus_1/wipes", viewer, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.JSONEq(t, "[]", string(body))

	resp, body = h.do("GET", "/v1/audit?action=user.&limit=10", owner, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var evs []api.AuditEvent
	require.NoError(t, json.Unmarshal(body, &evs))
	require.Len(t, evs, 2, "user.create e user.role")
	for _, e := range evs {
		assert.Contains(t, e.Action, "user.")
	}
	resp, body = h.do("GET", "/v1/audit?actor=olheiro", owner, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, json.Unmarshal(body, &evs))
	require.Len(t, evs, 1)
	assert.Equal(t, "auth.login", evs[0].Action)
	_, body = h.do("GET", "/v1/audit?limit=2", owner, nil, nil)
	require.NoError(t, json.Unmarshal(body, &evs))
	require.Len(t, evs, 2)
	resp, body = h.do("GET", "/v1/audit?limit=50&before="+strconv.FormatInt(evs[1].ID, 10), owner, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var older []api.AuditEvent
	require.NoError(t, json.Unmarshal(body, &older))
	for _, e := range older {
		assert.Less(t, e.ID, evs[1].ID, "paginacao por before")
	}
	resp, _ = h.do("GET", "/v1/audit", viewer, nil, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

// TestRemoteCLIClient: o mesmo api.Client da CLI fala com a API HTTP usando a API key.
func TestRemoteCLIClient(t *testing.T) {
	h := newRemote(t)
	ctx := context.Background()
	owner, err := h.svc.UserPrincipal(ctx, mustUserID(t, h), "")
	require.NoError(t, err)
	k, err := h.svc.CreateAPIKey(ctx, owner.ID, "ci", auth.RoleModerator, "chernarus_1", time.Hour)
	require.NoError(t, err)

	t.Setenv(api.CLIKeyEnv, k.Plain)
	c, err := api.NewClient(h.url) // httptest: http://127.0.0.1:porta (loopback)
	require.NoError(t, err)
	hl, err := c.Health(ctx)
	require.NoError(t, err)
	assert.Equal(t, "teste", hl.Version)
	list, err := c.ListInstances(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1, "key restrita a chernarus_1")
	_, err = c.Start(ctx, "chernarus_1")
	require.NoError(t, err, "moderator inicia")
	_, err = c.Start(ctx, "deerisle_1")
	assert.Equal(t, cli.ExitAuth, cli.Code(err), "fora do escopo da key")
	_, err = c.Relink(ctx, "chernarus_1")
	assert.Equal(t, cli.ExitAuth, cli.Code(err), "relink exige admin")

	t.Setenv(api.CLIKeyEnv, k.Plain+"x")
	bad, err := api.NewClient(h.url)
	require.NoError(t, err)
	_, err = bad.Health(ctx)
	assert.Equal(t, cli.ExitAuth, cli.Code(err), "key errada")

	rows, _ := h.st.R.ListAuditChain(ctx)
	found := false
	for _, r := range rows {
		if r.Action == "instance.start" && r.ActorType == "api_key" && strings.HasPrefix(r.ActorID, "ord_sk_") {
			found = true
		}
	}
	assert.True(t, found, "acao auditada com o prefixo da key, nunca a key inteira")
}

func mustUserID(t *testing.T, h *remote) string {
	t.Helper()
	u, err := h.st.R.GetUserByName(context.Background(), "dono")
	require.NoError(t, err)
	return u.ID
}

func TestRemoteContentDraft(t *testing.T) {
	h := newRemote(t)
	root := t.TempDir()
	mission := filepath.Join(root, "server", "mpmissions", "f")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", "types.xml"), []byte("<types/>\n"), 0o640))
	_, err := h.st.Write.Exec(`UPDATE instances SET root_path = ? WHERE id = 'chernarus_1'`, root)
	require.NoError(t, err)

	owner, _ := h.login("dono", ownerPW)
	resp, body := h.do("POST", "/v1/auth/users", owner, api.UserCreate{Username: "olheiro", Password: "senha-do-olheiro"}, map[string]string{api.OTPHeader: h.otp()})
	require.Equal(t, http.StatusCreated, resp.StatusCode, string(body))
	var cu api.UserCreated
	require.NoError(t, json.Unmarshal(body, &cu))
	h.do("POST", "/v1/auth/users/"+cu.User.ID+"/roles", owner, api.RoleSet{InstanceID: "chernarus_1", Role: "viewer"}, nil)
	viewer, _ := h.login("olheiro", "senha-do-olheiro")

	resp, body = h.do("GET", "/v1/instances/chernarus_1/content/file?path=db/types.xml", viewer, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var f api.ContentFile
	require.NoError(t, json.Unmarshal(body, &f))
	assert.Equal(t, "<types/>\n", f.Content)

	resp, _ = h.do("PUT", "/v1/instances/chernarus_1/content/file?path=db/types.xml", viewer, api.ContentSave{Content: "<types></types>\n"}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "viewer nao edita")
	resp, body = h.do("PUT", "/v1/instances/chernarus_1/content/file?path=db/types.xml", owner, api.ContentSave{Content: "<types></types>\n", DraftRev: f.DraftRev}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var rev api.DraftRev
	require.NoError(t, json.Unmarshal(body, &rev))
	assert.Equal(t, int64(1), rev.DraftRev)
	resp, _ = h.do("PUT", "/v1/instances/chernarus_1/content/file?path=db/types.xml", owner, api.ContentSave{Content: "<x/>", DraftRev: 0}, nil)
	assert.Equal(t, http.StatusConflict, resp.StatusCode, "draft_rev desatualizado")
	resp, _ = h.do("PUT", "/v1/instances/chernarus_1/content/file?path=db/CON.xml", owner, api.ContentSave{Content: "<x/>", DraftRev: 1}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "nome reservado")

	resp, body = h.do("GET", "/v1/instances/chernarus_1/content", viewer, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var st content.Status
	require.NoError(t, json.Unmarshal(body, &st))
	require.Len(t, st.Files, 1)
	disk, _ := os.ReadFile(filepath.Join(mission, "db", "types.xml"))
	assert.Equal(t, "<types/>\n", string(disk), "o disco nao muda")

	resp, _ = h.do("DELETE", "/v1/instances/chernarus_1/content", owner, nil, nil)
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
}

func assertSessionCookieHeader(t *testing.T, resp *http.Response, wantSecure bool) *http.Cookie {
	t.Helper()
	var found *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == api.RefreshCookie {
			found = c
			break
		}
	}
	require.NotNil(t, found, "cookie de sessao %s ausente", api.RefreshCookie)
	assert.NotEmpty(t, found.Value)
	assert.True(t, found.HttpOnly)
	assert.Equal(t, http.SameSiteStrictMode, found.SameSite)
	assert.Equal(t, "/api/auth", found.Path)
	assert.Equal(t, wantSecure, found.Secure)
	assert.LessOrEqual(t, found.MaxAge, 0, "nao deve definir Max-Age > 0")
	assert.Zero(t, found.MaxAge, "cookie ativo nao deve definir Max-Age")
	assert.True(t, found.Expires.IsZero(), "cookie ativo nao deve definir Expires persistente")

	raw := strings.ToLower(strings.Join(resp.Header.Values("Set-Cookie"), "\n"))
	assert.NotContains(t, raw, "max-age=", "Set-Cookie ativo nao deve emitir Max-Age")
	assert.NotContains(t, raw, "expires=", "Set-Cookie ativo nao deve emitir Expires")
	return found
}

func assertClearedCookieHeader(t *testing.T, resp *http.Response, wantSecure bool) {
	t.Helper()
	var found *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == api.RefreshCookie {
			found = c
			break
		}
	}
	require.NotNil(t, found, "cookie de limpeza %s ausente", api.RefreshCookie)
	assert.Empty(t, found.Value)
	assert.True(t, found.HttpOnly)
	assert.Equal(t, http.SameSiteStrictMode, found.SameSite)
	assert.Equal(t, "/api/auth", found.Path)
	assert.Equal(t, wantSecure, found.Secure)
	assert.Less(t, found.MaxAge, 0, "limpeza do cookie deve expirar imediatamente (Max-Age=0)")
}

func TestSessionCookieAttributesAndLogout(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	box, err := secrets.NewBox(key)
	require.NoError(t, err)
	now := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)
	svc := &auth.Service{
		Store: st, Box: box, Secret: []byte("0123456789abcdef0123456789abcdef"),
		AccessTTL: 15 * time.Minute, RefreshTTL: 168 * time.Hour,
		Now: func() time.Time { return now },
	}
	_, _, err = svc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)
	srv := &api.Server{Store: st, Sup: &fakeSup{st: st}, Audit: audit.New(st), Auth: svc, TrustedProxy: api.TrustedProxyCloudflare, Version: "teste"}
	handler := srv.RemoteHandler()

	// 1. HTTPS direto (TLS): Secure=true, HttpOnly=true, SameSite=Strict, sem Max-Age/Expires persistente.
	tlsSrv := httptest.NewTLSServer(handler)
	t.Cleanup(tlsSrv.Close)
	tlsClient := tlsSrv.Client()

	post := func(client *http.Client, target string, body any, hdr map[string]string) *http.Response {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			require.NoError(t, err)
			rd = bytes.NewReader(b)
		}
		req, err := http.NewRequest(http.MethodPost, target, rd)
		require.NoError(t, err)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		require.NoError(t, err)
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}

	resp := post(tlsClient, tlsSrv.URL+"/api/auth/login", api.LoginRequest{Username: "dono", Password: ownerPW}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	cTLS := assertSessionCookieHeader(t, resp, true)

	// Refresh em TLS mantem o cookie como session cookie com Secure=true.
	resp = post(tlsClient, tlsSrv.URL+"/api/auth/refresh", nil, map[string]string{"Cookie": api.RefreshCookie + "=" + cTLS.Value})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	cTLS2 := assertSessionCookieHeader(t, resp, true)

	// Logout de origem nao permitida e recusado e nao revoga o token.
	resp = post(tlsClient, tlsSrv.URL+"/api/auth/logout", nil, map[string]string{
		"Cookie": api.RefreshCookie + "=" + cTLS2.Value,
		"Origin": "https://malicioso.example",
	})
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// Logout valido limpa o cookie (Secure=true) e revoga o token no servidor.
	resp = post(tlsClient, tlsSrv.URL+"/api/auth/logout", nil, map[string]string{
		"Cookie": api.RefreshCookie + "=" + cTLS2.Value,
	})
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	assertClearedCookieHeader(t, resp, true)

	// Tentar renovar apos logout falha com 401 e limpa o cookie.
	resp = post(tlsClient, tlsSrv.URL+"/api/auth/refresh", nil, map[string]string{
		"Cookie": api.RefreshCookie + "=" + cTLS2.Value,
	})
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assertClearedCookieHeader(t, resp, true)

	// 2. Proxy local confiavel (loopback + X-Forwarded-Proto: https) marca Secure=true.
	httpSrv := httptest.NewServer(handler)
	t.Cleanup(httpSrv.Close)

	resp = post(httpSrv.Client(), httpSrv.URL+"/api/auth/login", api.LoginRequest{Username: "dono", Password: ownerPW}, map[string]string{
		"X-Forwarded-Proto": "https",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	cProxy := assertSessionCookieHeader(t, resp, true)

	// X-Forwarded-Proto terminado em http (spoof + proxy acrescentando http) nao marca Secure.
	resp = post(httpSrv.Client(), httpSrv.URL+"/api/auth/login", api.LoginRequest{Username: "dono", Password: ownerPW}, map[string]string{
		"X-Forwarded-Proto": "https, http",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_ = assertSessionCookieHeader(t, resp, false)

	// 3. Peer nao-loopback tentando forjar X-Forwarded-Proto: https sem TLS nao marca Secure.
	loginBody, err := json.Marshal(api.LoginRequest{Username: "dono", Password: ownerPW})
	require.NoError(t, err)
	spoofReq := httptest.NewRequest(http.MethodPost, "http://panel.local/api/auth/login", bytes.NewReader(loginBody))
	spoofReq.RemoteAddr = "192.0.2.50:44321"
	spoofReq.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, spoofReq)
	require.Equal(t, http.StatusOK, rec.Code)
	_ = assertSessionCookieHeader(t, rec.Result(), false)

	// 4. Revogacao global no boot (store.RevokeActiveRefreshTokens) invalida o refresh cookie com 401.
	revoked, err := st.RevokeActiveRefreshTokens(ctx, now.Add(time.Minute))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, revoked, int64(3))

	resp = post(httpSrv.Client(), httpSrv.URL+"/api/auth/refresh", nil, map[string]string{
		"Cookie":            api.RefreshCookie + "=" + cProxy.Value,
		"X-Forwarded-Proto": "https",
	})
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assertClearedCookieHeader(t, resp, true)

	// Cadeia de auditoria segue integra e sem vazamento de tokens.
	nAudit, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.Greater(t, nAudit, 0)
	rows, err := st.R.ListAuditChain(ctx)
	require.NoError(t, err)
	for _, r := range rows {
		assert.NotContains(t, r.MetadataJson, cTLS.Value)
		assert.NotContains(t, r.MetadataJson, cTLS2.Value)
		assert.NotContains(t, r.MetadataJson, cProxy.Value)
		assert.NotContains(t, r.MetadataJson, ownerPW)
	}
}

func TestClientIP(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		mode       string
		remoteAddr string
		headers    http.Header
		want       string
	}{
		{
			name:       "padrao_none_ignora_cf_e_xff_mesmo_em_loopback",
			mode:       api.TrustedProxyNone,
			remoteAddr: "127.0.0.1:54321",
			headers: http.Header{
				"Cf-Connecting-Ip": {"203.0.113.42"},
				"X-Forwarded-For":  {"198.51.100.99"},
			},
			want: "127.0.0.1",
		},
		{
			name:       "cloudflare_loopback_ipv4_com_cf_ipv4_valido",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "127.0.0.1:54321",
			headers:    http.Header{"Cf-Connecting-Ip": {"203.0.113.42"}},
			want:       "203.0.113.42",
		},
		{
			name:       "cloudflare_loopback_ipv6_com_cf_ipv6_normalizado",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "[::1]:54321",
			headers:    http.Header{"Cf-Connecting-Ip": {"  2001:0DB8:0000:0000:0000:0000:0000:0009  "}},
			want:       "2001:db8::9",
		},
		{
			name:       "cloudflare_loopback_ipv6_com_zona_windows_e_cf_valido",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "[::1%1]:54321",
			headers:    http.Header{"Cf-Connecting-Ip": {"198.51.100.12"}},
			want:       "198.51.100.12",
		},
		{
			name:       "cloudflare_loopback_ipv4_mapped_ipv6_desmapeia_cf_ip",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "[::ffff:127.0.0.1]:54321",
			headers:    http.Header{"Cf-Connecting-Ip": {"::ffff:203.0.113.77"}},
			want:       "203.0.113.77",
		},
		{
			name:       "cloudflare_loopback_chave_nao_canonica_no_mapa_header",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "127.0.0.1:54321",
			headers:    http.Header{"CF-Connecting-IP": {"198.51.100.33"}},
			want:       "198.51.100.33",
		},
		{
			name:       "cloudflare_loopback_sem_cf_ignora_x_forwarded_for",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "[::1]:54321",
			headers:    http.Header{"X-Forwarded-For": {"198.51.100.99"}},
			want:       "::1",
		},
		{
			name:       "cloudflare_loopback_cf_vazio_cai_no_remote_addr",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "127.0.0.1:54321",
			headers:    http.Header{"Cf-Connecting-Ip": {"   "}},
			want:       "127.0.0.1",
		},
		{
			name:       "cloudflare_loopback_cf_texto_invalido_cai_no_remote_addr",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "[::1]:54321",
			headers:    http.Header{"Cf-Connecting-Ip": {"nao-e-um-ip"}},
			want:       "::1",
		},
		{
			name:       "cloudflare_loopback_cf_lista_com_virgula_cai_no_remote_addr",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "127.0.0.1:54321",
			headers:    http.Header{"Cf-Connecting-Ip": {"203.0.113.1, 10.0.0.1"}},
			want:       "127.0.0.1",
		},
		{
			name:       "cloudflare_loopback_cf_com_porta_cai_no_remote_addr",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "127.0.0.1:54321",
			headers:    http.Header{"Cf-Connecting-Ip": {"203.0.113.1:8443"}},
			want:       "127.0.0.1",
		},
		{
			name:       "cloudflare_loopback_cf_com_zona_ipv6_cai_no_remote_addr",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "[::1]:54321",
			headers:    http.Header{"Cf-Connecting-Ip": {"fe80::1%eth0"}},
			want:       "::1",
		},
		{
			name:       "cloudflare_loopback_cf_nao_especificado_zero_cai_no_remote_addr",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "127.0.0.1:54321",
			headers:    http.Header{"Cf-Connecting-Ip": {"0.0.0.0"}},
			want:       "127.0.0.1",
		},
		{
			name:       "cloudflare_loopback_cf_ipv6_nao_especificado_cai_no_remote_addr",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "[::1]:54321",
			headers:    http.Header{"Cf-Connecting-Ip": {"::"}},
			want:       "::1",
		},
		{
			name:       "cloudflare_loopback_cf_duplicado_rejeitado_cai_no_remote_addr",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "127.0.0.1:54321",
			headers: http.Header{
				"Cf-Connecting-Ip": {"203.0.113.1", "203.0.113.2"},
			},
			want: "127.0.0.1",
		},
		{
			name:       "cloudflare_fora_do_loopback_ipv4_ignora_cf_forjado",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "192.0.2.50:44321",
			headers:    http.Header{"Cf-Connecting-Ip": {"203.0.113.99"}},
			want:       "192.0.2.50",
		},
		{
			name:       "cloudflare_fora_do_loopback_ipv6_ignora_cf_forjado_e_normaliza_host",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "[2001:0DB8::0050]:44321",
			headers:    http.Header{"Cf-Connecting-Ip": {"203.0.113.99"}},
			want:       "2001:db8::50",
		},
		{
			name:       "cloudflare_fora_do_loopback_lan_privada_ignora_cf_forjado",
			mode:       api.TrustedProxyCloudflare,
			remoteAddr: "10.0.0.25:55111",
			headers:    http.Header{"Cf-Connecting-Ip": {"203.0.113.99"}},
			want:       "10.0.0.25",
		},
		{
			name:       "xff_loopback_aceita_primeiro_ip_valido",
			mode:       api.TrustedProxyXFF,
			remoteAddr: "127.0.0.1:54321",
			headers:    http.Header{"X-Forwarded-For": {"203.0.113.15, 10.0.0.1"}},
			want:       "203.0.113.15",
		},
		{
			name:       "xff_loopback_pula_token_invalido_e_aceita_primeiro_valido",
			mode:       api.TrustedProxyXFF,
			remoteAddr: "[::1]:54321",
			headers:    http.Header{"X-Forwarded-For": {"invalido, 0.0.0.0, 2001:0DB8::0010, 198.51.100.1"}},
			want:       "2001:db8::10",
		},
		{
			name:       "xff_loopback_ignora_cf_connecting_ip",
			mode:       api.TrustedProxyXFF,
			remoteAddr: "127.0.0.1:54321",
			headers:    http.Header{"Cf-Connecting-Ip": {"203.0.113.42"}},
			want:       "127.0.0.1",
		},
		{
			name:       "xff_fora_do_loopback_ignora_xff_forjado",
			mode:       api.TrustedProxyXFF,
			remoteAddr: "192.0.2.50:44321",
			headers:    http.Header{"X-Forwarded-For": {"203.0.113.15"}},
			want:       "192.0.2.50",
		},
	}

	assert.Empty(t, api.ClientIP(nil))
	assert.Empty(t, api.ClientIPWithProxy(nil, api.TrustedProxyCloudflare))
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "http://panel.local/v1/health", nil)
			req.RemoteAddr = tc.remoteAddr
			req.Header = tc.headers.Clone()
			assert.Equal(t, tc.want, api.ClientIPWithProxy(req, tc.mode))
		})
	}
	// ClientIP padrao sempre usa modo "none".
	defReq := httptest.NewRequest(http.MethodGet, "http://panel.local/v1/health", nil)
	defReq.RemoteAddr = "127.0.0.1:54321"
	defReq.Header.Set("CF-Connecting-IP", "203.0.113.42")
	defReq.Header.Set("X-Forwarded-For", "198.51.100.99")
	assert.Equal(t, "127.0.0.1", api.ClientIP(defReq))
}

func TestRemoteCFConnectingIPAuditAndSpoofing(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "chernarus_1", Name: "chernarus_1", RootPath: `C:\x\chernarus_1`,
		MissionTemplate: "t", MissionFolder: "f", PortSlot: 0, GamePort: 2302, QueryPort: 27016,
		RconPort: 2310, RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
	}))
	require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
		InstanceID: "chernarus_1", Hostname: "chernarus_1", AdminPasswordEnc: "x", MaxPlayers: 10,
	}))

	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	box, err := secrets.NewBox(key)
	require.NoError(t, err)
	now := time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC)
	svc := &auth.Service{
		Store: st, Box: box, Secret: []byte("0123456789abcdef0123456789abcdef"),
		AccessTTL: 15 * time.Minute, RefreshTTL: time.Hour,
		Now: func() time.Time { return now },
	}
	_, enr, err := svc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)

	srv := &api.Server{Store: st, Sup: &fakeSup{st: st}, Audit: audit.New(st), Auth: svc, TrustedProxy: api.TrustedProxyCloudflare, Version: "teste"}
	handler := srv.RemoteHandler()

	nextOTP := func() string {
		now = now.Add(30 * time.Second)
		code, oerr := totp.GenerateCode(enr.Secret, now)
		require.NoError(t, oerr)
		return code
	}

	serveReq := func(method, path, remoteAddr, token string, body any, hdr map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, merr := json.Marshal(body)
			require.NoError(t, merr)
			rd = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, "http://toxicloopz.ordmodding.com"+path, rd)
		req.RemoteAddr = remoteAddr
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// (a) Loopback IPv4 (127.0.0.1) e IPv6 ([::1]) com CF-Connecting-IP valido.
	loginRec := serveReq(http.MethodPost, "/api/auth/login", "127.0.0.1:52000", "", api.LoginRequest{
		Username: "dono", Password: ownerPW,
	}, map[string]string{
		"CF-Connecting-IP":  "203.0.113.10",
		"X-Forwarded-Proto": "https",
	})
	require.Equal(t, http.StatusOK, loginRec.Code, loginRec.Body.String())
	refreshCookie := assertSessionCookieHeader(t, loginRec.Result(), true)
	var sess auth.Session
	require.NoError(t, json.Unmarshal(loginRec.Body.Bytes(), &sess))

	// Acao autenticada via [::1] com CF-Connecting-IP IPv6 nao-canonico -> normalizado em audit_logs.
	rec := serveReq(http.MethodPost, "/v1/instances/chernarus_1/start", "[::1]:52001", sess.AccessToken, nil, map[string]string{
		"CF-Connecting-IP": "2001:0DB8:0000:0000:0000:0000:0000:002A",
	})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	srv.WaitAsyncOps()

	// Criacao e uso de API key com step-up MFA atras do tunel loopback.
	otpCode := nextOTP()
	rec = serveReq(http.MethodPost, "/v1/auth/keys", "[::1]:52002", sess.AccessToken, api.KeyCreate{
		Name: "tunnel-ci", Role: "admin", ExpiresIn: "24h",
	}, map[string]string{
		"CF-Connecting-IP": "203.0.113.10",
		api.OTPHeader:      otpCode,
	})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var createdKey auth.CreatedKey
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &createdKey))

	rec = serveReq(http.MethodPost, "/v1/instances/chernarus_1/relink", "127.0.0.1:52003", createdKey.Plain, nil, map[string]string{
		"CF-Connecting-IP": "198.51.100.44",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Rate-limiting por IP real atras do tunel: 5 falhas de um atacante nao bloqueiam o IP do operador.
	badPW := "senha-atacante-errada"
	for range 5 {
		r := serveReq(http.MethodPost, "/api/auth/login", "[::1]:52010", "", api.LoginRequest{
			Username: "dono", Password: badPW,
		}, map[string]string{"CF-Connecting-IP": "198.51.100.66"})
		assert.Equal(t, http.StatusUnauthorized, r.Code)
	}
	blocked := serveReq(http.MethodPost, "/api/auth/login", "[::1]:52011", "", api.LoginRequest{
		Username: "dono", Password: ownerPW,
	}, map[string]string{"CF-Connecting-IP": "198.51.100.66"})
	assert.Equal(t, http.StatusTooManyRequests, blocked.Code, "IP atacante fica em lockout (429)")

	legit := serveReq(http.MethodPost, "/api/auth/login", "[::1]:52012", "", api.LoginRequest{
		Username: "dono", Password: ownerPW,
	}, map[string]string{"CF-Connecting-IP": "203.0.113.10"})
	require.Equal(t, http.StatusOK, legit.Code, "outro CF-Connecting-IP legitimo nao sofre lockout do atacante")

	// (b) CF-Connecting-IP vazio ou invalido em loopback faz fallback para o host de RemoteAddr.
	rec = serveReq(http.MethodPost, "/v1/instances/chernarus_1/stop", "127.0.0.1:53001", sess.AccessToken, api.StopRequest{}, map[string]string{
		"CF-Connecting-IP": "",
	})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	srv.WaitAsyncOps()

	rec = serveReq(http.MethodPost, "/v1/instances/chernarus_1/restart", "[::1]:53002", sess.AccessToken, api.RestartRequest{Reason: "teste"}, map[string]string{
		"CF-Connecting-IP": "invalido, 1.2.3.4",
		"X-Forwarded-For":  "198.51.100.99",
	})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	srv.WaitAsyncOps()

	// (c) Fora de loopback com CF-Connecting-IP forjado ignora o cabecalho e usa RemoteAddr.
	rec = serveReq(http.MethodPost, "/api/auth/login", "192.0.2.50:44321", "", api.LoginRequest{
		Username: "dono", Password: ownerPW,
	}, map[string]string{"CF-Connecting-IP": "203.0.113.200"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = serveReq(http.MethodPost, "/v1/instances/chernarus_1/wipe", "[2001:0DB8::0050]:44321", sess.AccessToken, api.WipeRequest{Mode: "world"}, map[string]string{
		"CF-Connecting-IP": "203.0.113.200",
	})
	assert.Equal(t, http.StatusForbidden, rec.Code, "sem OTP gera access.denied com o IP real da conexao direta")

	// (d) Verifica os IPs gravados em audit_logs, integridade audit.Verify e zero vazamento de segredos.
	nVerified, err := audit.Verify(ctx, st)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, nVerified, 11)

	verifyRec := serveReq(http.MethodGet, "/v1/audit/verify", "127.0.0.1:54000", sess.AccessToken, nil, nil)
	require.Equal(t, http.StatusOK, verifyRec.Code)
	var av api.AuditVerify
	require.NoError(t, json.Unmarshal(verifyRec.Body.Bytes(), &av))
	assert.True(t, av.OK)
	assert.Equal(t, nVerified, av.Rows)

	rows, err := st.R.ListAuditChain(ctx)
	require.NoError(t, err)

	ipByAction := map[string][]string{}
	for _, row := range rows {
		ipByAction[row.Action+":"+row.Result] = append(ipByAction[row.Action+":"+row.Result], row.ActorIp)
		for _, secret := range []string{
			ownerPW,
			badPW,
			sess.AccessToken,
			refreshCookie.Value,
			createdKey.Plain,
			enr.Secret,
			otpCode,
		} {
			assert.NotContains(t, row.MetadataJson, secret, "segredo vazou em metadata_json na acao %s", row.Action)
			assert.NotContains(t, row.ActorID, secret, "segredo vazou em actor_id na acao %s", row.Action)
			assert.NotContains(t, row.ActorIp, secret, "segredo vazou em actor_ip na acao %s", row.Action)
		}
	}

	assert.Contains(t, ipByAction["auth.login:success"], "203.0.113.10", "login via loopback com CF-Connecting-IP valido")
	assert.Contains(t, ipByAction["auth.login:success"], "192.0.2.50", "login fora de loopback ignora CF-Connecting-IP forjado")
	assert.NotContains(t, ipByAction["auth.login:success"], "203.0.113.200", "CF-Connecting-IP forjado nunca entra em audit_logs")
	assert.Contains(t, ipByAction["auth.login:failure"], "198.51.100.66", "falha de login registra CF-Connecting-IP do atacante")
	assert.Contains(t, ipByAction["instance.start:success"], "2001:db8::2a", "IPv6 em CF-Connecting-IP e normalizado")
	assert.Contains(t, ipByAction["auth.create_key:success"], "203.0.113.10")
	assert.Contains(t, ipByAction["instance.relink:success"], "198.51.100.44", "API key registra CF-Connecting-IP valido")
	assert.Contains(t, ipByAction["instance.stop:success"], "127.0.0.1", "CF-Connecting-IP vazio cai em 127.0.0.1")
	assert.Contains(t, ipByAction["instance.restart:success"], "::1", "CF-Connecting-IP invalido cai em ::1")
	assert.Contains(t, ipByAction["access.denied:denied"], "2001:db8::50", "access.denied fora de loopback ignora CF-Connecting-IP forjado")
}

// TestT56ContentSecurityHardening valida o criterio T-56 (C3):
//   - Viewer lendo storage_1/players.db recebe 400;
//   - Admin gravando storage_1/players.db recebe 400;
//   - Save com bytes nao-UTF-8 ou extensao proibida (.bin, .db, .exe) retorna 400.
func TestT56ContentSecurityHardening(t *testing.T) {
	h := newRemote(t)
	root := t.TempDir()
	mission := filepath.Join(root, "server", "mpmissions", "f")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "storage_1"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "profiles"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", "types.xml"), []byte("<types/>\n"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "storage_1", "players.db"), []byte("SQLite format 3"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "profiles", "DayZServer.RPT"), []byte("rpt"), 0o640))
	_, err := h.st.Write.Exec(`UPDATE instances SET root_path = ? WHERE id = 'chernarus_1'`, root)
	require.NoError(t, err)

	owner, _ := h.login("dono", ownerPW)

	// Cria Viewer e Admin de instancia.
	resp, body := h.do("POST", "/v1/auth/users", owner, api.UserCreate{Username: "olheiro", Password: "senha-do-olheiro"}, map[string]string{api.OTPHeader: h.otp()})
	require.Equal(t, http.StatusCreated, resp.StatusCode, string(body))
	var viewerUser api.UserCreated
	require.NoError(t, json.Unmarshal(body, &viewerUser))
	resp, _ = h.do("POST", "/v1/auth/users/"+viewerUser.User.ID+"/roles", owner, api.RoleSet{InstanceID: "chernarus_1", Role: "viewer"}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	viewer, _ := h.login("olheiro", "senha-do-olheiro")

	resp, body = h.do("POST", "/v1/auth/users", owner, api.UserCreate{Username: "adm1", Password: "senha-do-admin-123"}, map[string]string{api.OTPHeader: h.otp()})
	require.Equal(t, http.StatusCreated, resp.StatusCode, string(body))
	var adminUser api.UserCreated
	require.NoError(t, json.Unmarshal(body, &adminUser))
	resp, _ = h.do("POST", "/v1/auth/users/"+adminUser.User.ID+"/roles", owner, api.RoleSet{InstanceID: "chernarus_1", Role: "admin"}, map[string]string{api.OTPHeader: h.otp()})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	adminTok, _ := h.login("adm1", "senha-do-admin-123")

	// Viewer tentando ler storage_1/players.db ou profiles -> 400.
	resp, _ = h.do("GET", "/v1/instances/chernarus_1/content/file?path=storage_1/players.db", viewer, nil, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "T-56: Viewer lendo storage_1/players.db deve receber 400")
	resp, _ = h.do("GET", "/v1/instances/chernarus_1/content/file?path=profiles/DayZServer.RPT", viewer, nil, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "Viewer lendo profiles deve receber 400")

	// Admin tentando gravar storage_1/players.db -> 400.
	resp, _ = h.do("PUT", "/v1/instances/chernarus_1/content/file?path=storage_1/players.db", adminTok, api.ContentSave{Content: "overwrite", DraftRev: 0}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "T-56: Admin gravando storage_1/players.db deve receber 400")

	// Extensoes proibidas -> 400.
	for _, p := range []string{"db/blob.bin", "db/data.db", "db/run.exe"} {
		resp, _ = h.do("PUT", "/v1/instances/chernarus_1/content/file?path="+p, adminTok, api.ContentSave{Content: "abc", DraftRev: 0}, nil)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "extensao proibida %s deve retornar 400", p)
	}

	// Payload HTTP com bytes nao-UTF-8 -> 400.
	rawInvalidUTF8 := []byte(`{"content":"` + string([]byte{0xff, 0xfe}) + `","draft_rev":0}`)
	req, err := http.NewRequest(http.MethodPut, h.url+"/v1/instances/chernarus_1/content/file?path=db/types.xml", bytes.NewReader(rawInvalidUTF8))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	req.Header.Set("Content-Type", "application/json")
	httpResp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = httpResp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, httpResp.StatusCode, "bytes nao-UTF-8 devem retornar 400")
}

func TestRemoteC7MFAHardening(t *testing.T) {
	h := newRemote(t)
	ctx := context.Background()
	owner, _ := h.login("dono", ownerPW)

	// 1. POST /v1/auth/users exige MFA.
	resp, _ := h.do("POST", "/v1/auth/users", owner, api.UserCreate{Username: "novo1", Password: "senha-do-novo-123"}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp, body := h.do("POST", "/v1/auth/users", owner, api.UserCreate{Username: "novo1", Password: "senha-do-novo-123"}, map[string]string{api.OTPHeader: h.otp()})
	require.Equal(t, http.StatusCreated, resp.StatusCode, string(body))
	var created api.UserCreated
	require.NoError(t, json.Unmarshal(body, &created))

	// 2. POST /v1/auth/users/{uid}/roles: viewer/moderator nao exigem MFA; admin/owner exigem MFA.
	resp, _ = h.do("POST", "/v1/auth/users/"+created.User.ID+"/roles", owner, api.RoleSet{InstanceID: "chernarus_1", Role: "viewer"}, nil)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	resp, _ = h.do("POST", "/v1/auth/users/"+created.User.ID+"/roles", owner, api.RoleSet{InstanceID: "chernarus_1", Role: "admin"}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "conceder admin exige MFA")
	resp, _ = h.do("POST", "/v1/auth/users/"+created.User.ID+"/roles", owner, api.RoleSet{InstanceID: "chernarus_1", Role: "admin"}, map[string]string{api.OTPHeader: h.otp()})
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	resp, _ = h.do("POST", "/v1/auth/users/"+created.User.ID+"/roles", owner, api.RoleSet{InstanceID: "", Role: "owner"}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "conceder owner exige MFA")
	resp, _ = h.do("POST", "/v1/auth/users/"+created.User.ID+"/roles", owner, api.RoleSet{InstanceID: "", Role: "owner"}, map[string]string{api.OTPHeader: h.otp()})
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	// 3. Enrolamento TOTP em duas etapas (POST /api/auth/totp + POST /api/auth/totp/confirm).
	userTok, _ := h.login("novo1", "senha-do-novo-123")
	resp, _ = h.do("POST", "/api/auth/totp", userTok, api.TOTPEnrollRequest{}, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "senha atual obrigatoria")
	resp, _ = h.do("POST", "/api/auth/totp", userTok, api.TOTPEnrollRequest{CurrentPassword: "senha-errada-123"}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "senha atual incorreta")

	resp, body = h.do("POST", "/api/auth/totp", userTok, api.TOTPEnrollRequest{CurrentPassword: "senha-do-novo-123"}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var enr auth.Enrollment
	require.NoError(t, json.Unmarshal(body, &enr))
	require.NotEmpty(t, enr.Secret)

	// Ainda nao esta ativo antes de confirmar.
	resp, body = h.do("GET", "/api/auth/me", userTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var me api.Me
	require.NoError(t, json.Unmarshal(body, &me))
	assert.False(t, me.HasTOTP, "segredo pendente nao ativa TOTP antes da confirmacao")

	// Confirmacao com codigo errado falha e nao ativa.
	resp, _ = h.do("POST", "/api/auth/totp/confirm", userTok, api.TOTPConfirmRequest{Code: "000000"}, nil)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// Confirmacao com codigo valido ativa o TOTP.
	*h.now = h.now.Add(30 * time.Second)
	confirmCode, err := totp.GenerateCode(enr.Secret, *h.now)
	require.NoError(t, err)
	resp, _ = h.do("POST", "/api/auth/totp/confirm", userTok, api.TOTPConfirmRequest{Code: confirmCode}, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode)

	resp, body = h.do("GET", "/api/auth/me", userTok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, json.Unmarshal(body, &me))
	assert.True(t, me.HasTOTP, "TOTP ativo apos confirmacao")

	// 4. Lockout apos 5 falhas consecutivas de TOTP -> HTTP 429 + auditoria mfa.locked sem vazamento.
	for range 4 {
		resp, _ = h.do("POST", "/v1/auth/keys", userTok, api.KeyCreate{Name: "k", Role: "viewer"}, map[string]string{api.OTPHeader: "999999"})
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	}
	resp, _ = h.do("POST", "/v1/auth/keys", userTok, api.KeyCreate{Name: "k", Role: "viewer"}, map[string]string{api.OTPHeader: "999999"})
	assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode, "5a falha consecutiva bloqueia TOTP (429)")

	*h.now = h.now.Add(30 * time.Second)
	goodWhileLocked, err := totp.GenerateCode(enr.Secret, *h.now)
	require.NoError(t, err)
	resp, _ = h.do("POST", "/v1/auth/keys", userTok, api.KeyCreate{Name: "k", Role: "viewer"}, map[string]string{api.OTPHeader: goodWhileLocked})
	assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode, "codigo valido recusado durante lockout")

	nVerified, err := audit.Verify(ctx, h.st)
	require.NoError(t, err)
	assert.Greater(t, nVerified, 0)
	rows, err := h.st.R.ListAuditChain(ctx)
	require.NoError(t, err)
	foundLocked := false
	for _, r := range rows {
		if r.Action == "mfa.locked" {
			foundLocked = true
		}
		assert.NotContains(t, r.MetadataJson, enr.Secret)
		assert.NotContains(t, r.MetadataJson, confirmCode)
		assert.NotContains(t, r.MetadataJson, "999999")
		assert.NotContains(t, r.MetadataJson, "senha-do-novo-123")
	}
	assert.True(t, foundLocked, "evento mfa.locked deve ser auditado")
}

func TestRemoteC8TrustedProxyAndArgon429(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	key, err := secrets.GenerateKey()
	require.NoError(t, err)
	box, err := secrets.NewBox(key)
	require.NoError(t, err)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	svc := &auth.Service{
		Store: st, Box: box, Secret: []byte("0123456789abcdef0123456789abcdef"),
		AccessTTL: 15 * time.Minute, RefreshTTL: time.Hour,
		Now: func() time.Time { return now },
	}
	_, _, err = svc.InitOwner(ctx, "dono", ownerPW)
	require.NoError(t, err)

	loginReq := func(handler http.Handler, remoteAddr string, hdr map[string]string) *httptest.ResponseRecorder {
		b, merr := json.Marshal(api.LoginRequest{Username: "dono", Password: ownerPW})
		require.NoError(t, merr)
		req := httptest.NewRequest(http.MethodPost, "http://panel.local/api/auth/login", bytes.NewReader(b))
		req.RemoteAddr = remoteAddr
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Padrao TrustedProxy="" ("none") ignora CF-Connecting-IP e X-Forwarded-For mesmo de loopback.
	srvNone := &api.Server{Store: st, Audit: audit.New(st), Auth: svc, Version: "teste"}
	rec := loginReq(srvNone.RemoteHandler(), "127.0.0.1:50001", map[string]string{
		"CF-Connecting-IP": "203.0.113.11",
		"X-Forwarded-For":  "198.51.100.22",
	})
	require.Equal(t, http.StatusOK, rec.Code)

	// 2. TrustedProxy="xff" aceita primeiro IP valido de X-Forwarded-For apenas de loopback.
	srvXFF := &api.Server{Store: st, Audit: audit.New(st), Auth: svc, TrustedProxy: api.TrustedProxyXFF, Version: "teste"}
	rec = loginReq(srvXFF.RemoteHandler(), "127.0.0.1:50002", map[string]string{
		"X-Forwarded-For": "198.51.100.77, 10.0.0.2",
	})
	require.Equal(t, http.StatusOK, rec.Code)
	rec = loginReq(srvXFF.RemoteHandler(), "192.0.2.80:50003", map[string]string{
		"X-Forwarded-For": "198.51.100.88",
	})
	require.Equal(t, http.StatusOK, rec.Code)

	// 3. Semaforo Argon2id (2 slots) sob logins simultaneos -> HTTP 429 Too Many Requests.
	const burst = 12
	ready := make(chan struct{})
	codes := make(chan int, burst)
	var wg sync.WaitGroup
	hNone := srvNone.RemoteHandler()
	for i := range burst {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-ready
			r := loginReq(hNone, "127.0.0.1:"+strconv.Itoa(51000+idx), nil)
			codes <- r.Code
		}(i)
	}
	close(ready)
	wg.Wait()
	close(codes)

	got200, got429 := 0, 0
	for code := range codes {
		switch code {
		case http.StatusOK:
			got200++
		case http.StatusTooManyRequests:
			got429++
		default:
			t.Fatalf("status inesperado sob concorrencia de login: %d", code)
		}
	}
	assert.GreaterOrEqual(t, got200, 1, "pelo menos um login valido deve completar")
	assert.GreaterOrEqual(t, got429, 1, "semaforo Argon2id de 2 slots deve retornar HTTP 429 sob rajada simultanea")

	rows, err := st.R.ListAuditChain(ctx)
	require.NoError(t, err)
	var ips []string
	for _, r := range rows {
		if r.Action == "auth.login" && r.Result == audit.ResultSuccess {
			ips = append(ips, r.ActorIp)
		}
	}
	assert.Contains(t, ips, "127.0.0.1", "modo none usa RemoteAddr")
	assert.NotContains(t, ips, "203.0.113.11", "modo none ignora CF-Connecting-IP")
	assert.NotContains(t, ips, "198.51.100.22", "modo none ignora X-Forwarded-For")
	assert.Contains(t, ips, "198.51.100.77", "modo xff aceita primeiro IP valido de loopback")
	assert.Contains(t, ips, "192.0.2.80", "modo xff ignora XFF fora de loopback")
	assert.NotContains(t, ips, "198.51.100.88")
}
