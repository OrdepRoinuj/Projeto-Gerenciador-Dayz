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
	t.Cleanup(hs.Close)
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

	// owner cria um moderador da chernarus_1 (sem TOTP)
	resp, body := h.do("POST", "/v1/auth/users", owner, api.UserCreate{Username: "mod", Password: "senha-do-mod-123"}, nil)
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
	assert.Equal(t, http.StatusOK, resp.StatusCode, "moderador da start")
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
	resp, body := h.do("POST", "/v1/auth/users", owner, api.UserCreate{Username: "olheiro", Password: "senha-do-olheiro"}, nil)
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
	resp, body := h.do("POST", "/v1/auth/users", owner, api.UserCreate{Username: "olheiro", Password: "senha-do-olheiro"}, nil)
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
	srv := &api.Server{Store: st, Sup: &fakeSup{st: st}, Audit: audit.New(st), Auth: svc, Version: "teste"}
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
