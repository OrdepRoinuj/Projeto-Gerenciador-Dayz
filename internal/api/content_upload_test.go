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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/api"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/audit"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

type blockingContentControl struct {
	api.ContentControl
	saveStarted chan struct{}
	saveRelease chan struct{}
	mapStarted  chan struct{}
	mapRelease  chan struct{}
}

func (b *blockingContentControl) Save(ctx context.Context, id, rel string, data []byte, expectRev int64, by string) (int64, error) {
	if b.saveStarted != nil {
		select {
		case b.saveStarted <- struct{}{}:
		default:
		}
	}
	if b.saveRelease != nil {
		<-b.saveRelease
	}
	return b.ContentControl.Save(ctx, id, rel, data, expectRev, by)
}

func (b *blockingContentControl) SaveMapImage(ctx context.Context, m string, r io.Reader, by string) error {
	if b.mapStarted != nil {
		select {
		case b.mapStarted <- struct{}{}:
		default:
		}
	}
	if b.mapRelease != nil {
		<-b.mapRelease
	}
	return b.ContentControl.SaveMapImage(ctx, m, r, by)
}

type repeatZeroReader struct {
	remaining int64
}

func (z *repeatZeroReader) Read(p []byte) (int, error) {
	if z.remaining <= 0 {
		return 0, io.EOF
	}
	n := int64(len(p))
	if n > z.remaining {
		n = z.remaining
	}
	clear(p[:n])
	z.remaining -= n
	return int(n), nil
}

func setupContentUploadTest(t *testing.T, maxMB, maxConcurrent int) (*api.Server, *store.Store, string, string) {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dataDir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	instRoot := filepath.Join(dataDir, "instances", "chernarus_1")
	mission := filepath.Join(instRoot, "server", "mpmissions", "dayzOffline.chernarusplus")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "storage_1"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", "types.xml"), []byte("<types/>\n"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "storage_1", "players.db"), []byte("sqlite"), 0o640))

	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "chernarus_1", Name: "Chernarus", RootPath: instRoot,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "dayzOffline.chernarusplus",
		PortSlot: 0, GamePort: 2302, QueryPort: 27016, RconPort: 2310, RconPasswordEnc: "enc",
		CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
	}))
	require.NoError(t, st.W.CreateServerCfg(ctx, dbq.CreateServerCfgParams{
		InstanceID: "chernarus_1", Hostname: "Chernarus", AdminPasswordEnc: "enc", MaxPlayers: 60,
	}))

	cs := &content.Service{
		Cfg:   &config.Config{DataDir: dataDir, ContentMaxFileMB: maxMB},
		Store: st,
	}
	srv := &api.Server{
		Store:                st,
		Audit:                audit.New(st),
		Content:              cs,
		ContentMaxMB:         maxMB,
		MaxConcurrentUploads: maxConcurrent,
		Version:              "teste",
	}
	return srv, st, dataDir, mission
}

func TestContentSaveRawOctetStreamAndIfMatch(t *testing.T) {
	srv, _, _, _ := setupContentUploadTest(t, 1, 2)
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)

	putRaw := func(relPath string, body []byte, ifMatch string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPut, hs.URL+"/v1/instances/chernarus_1/content/file?path="+relPath, bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/octet-stream")
		if ifMatch != "" {
			req.Header.Set("If-Match", ifMatch)
		}
		resp, err := hs.Client().Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp, b
	}

	// 1. Sem If-Match -> 412 Precondition Failed.
	resp, _ := putRaw("db/types.xml", []byte("<types><type name=\"Apple\"/></types>\n"), "")
	assert.Equal(t, http.StatusPreconditionFailed, resp.StatusCode)

	// 2. If-Match malformado -> 400 Bad Request.
	resp, _ = putRaw("db/types.xml", []byte("<types/>\n"), "nao-numerico")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// 3. Sucesso com application/octet-stream + If-Match: 0.
	resp, body := putRaw("db/types.xml", []byte("<types><type name=\"Apple\"/></types>\n"), "0")
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.Equal(t, `"1"`, resp.Header.Get("ETag"))
	var rev api.DraftRev
	require.NoError(t, json.Unmarshal(body, &rev))
	assert.Equal(t, int64(1), rev.DraftRev)

	// 4. Conflito de revisao com If-Match desatualizado -> 412 Precondition Failed.
	resp, _ = putRaw("db/types.xml", []byte("<types><type name=\"Pear\"/></types>\n"), "0")
	assert.Equal(t, http.StatusPreconditionFailed, resp.StatusCode)

	// 5. Aceita ETag com aspas (If-Match: "1").
	resp, body = putRaw("db/types.xml", []byte("<types><type name=\"Pear\"/></types>\n"), `"1"`)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	require.NoError(t, json.Unmarshal(body, &rev))
	assert.Equal(t, int64(2), rev.DraftRev)

	// 6. C3: storage_1 e profiles bloqueados mesmo em octet-stream -> 400.
	resp, _ = putRaw("storage_1/players.db", []byte("evil"), "2")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	resp, _ = putRaw("profiles/server.txt", []byte("evil"), "2")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// 7. C3: extensao proibida bloqueada -> 400.
	resp, _ = putRaw("db/payload.exe", []byte("MZ"), "2")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// 8. C3: bytes nao-UTF-8 bloqueados -> 400.
	resp, _ = putRaw("db/types.xml", []byte{0xff, 0xfe, 0x00}, "2")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// 9. Acima de content_max_file_mb (1 MiB) -> 413 Request Entity Too Large.
	oversized := bytes.Repeat([]byte("a"), (1<<20)+1)
	resp, _ = putRaw("db/types.xml", oversized, "2")
	assert.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)

	// 10. Conteudo gravado no rascunho corresponde ao ultimo upload valido.
	getResp, err := hs.Client().Get(hs.URL + "/v1/instances/chernarus_1/content/file?path=db/types.xml")
	require.NoError(t, err)
	defer func() { _ = getResp.Body.Close() }()
	var cf api.ContentFile
	require.NoError(t, json.NewDecoder(getResp.Body).Decode(&cf))
	assert.Equal(t, "<types><type name=\"Pear\"/></types>\n", cf.Content)
	assert.Equal(t, int64(2), cf.DraftRev)
}

func TestContentUploadSemaphore429(t *testing.T) {
	srv, _, _, _ := setupContentUploadTest(t, 1, 1)
	blocker := &blockingContentControl{
		ContentControl: srv.Content,
		saveStarted:    make(chan struct{}, 1),
		saveRelease:    make(chan struct{}),
	}
	srv.Content = blocker

	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)

	var wg sync.WaitGroup
	wg.Add(1)
	var firstCode int
	go func() {
		defer wg.Done()
		req, err := http.NewRequest(http.MethodPut, hs.URL+"/v1/instances/chernarus_1/content/file?path=db/types.xml", strings.NewReader("<types><a/></types>\n"))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("If-Match", "0")
		resp, err := hs.Client().Do(req)
		if err != nil {
			return
		}
		defer func() { _ = resp.Body.Close() }()
		firstCode = resp.StatusCode
	}()

	select {
	case <-blocker.saveStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("primeiro upload nao entrou em Save")
	}

	// Segundo upload concorrente enquanto o unico slot esta ocupado -> 429 Too Many Requests.
	req2, err := http.NewRequest(http.MethodPut, hs.URL+"/v1/instances/chernarus_1/content/file?path=db/types.xml", strings.NewReader("<types><b/></types>\n"))
	require.NoError(t, err)
	req2.Header.Set("Content-Type", "application/octet-stream")
	req2.Header.Set("If-Match", "0")
	resp2, err := hs.Client().Do(req2)
	require.NoError(t, err)
	_ = resp2.Body.Close()
	assert.Equal(t, http.StatusTooManyRequests, resp2.StatusCode)

	// Libera o primeiro upload e garante que o slot foi devolvido.
	close(blocker.saveRelease)
	wg.Wait()
	assert.Equal(t, http.StatusOK, firstCode)

	// Novo upload apos liberacao deve passar com If-Match: 1.
	blocker.saveStarted = nil
	blocker.saveRelease = nil
	req3, err := http.NewRequest(http.MethodPut, hs.URL+"/v1/instances/chernarus_1/content/file?path=db/types.xml", strings.NewReader("<types><c/></types>\n"))
	require.NoError(t, err)
	req3.Header.Set("Content-Type", "application/octet-stream")
	req3.Header.Set("If-Match", "1")
	resp3, err := hs.Client().Do(req3)
	require.NoError(t, err)
	_ = resp3.Body.Close()
	assert.Equal(t, http.StatusOK, resp3.StatusCode)
}

func TestSaveMapImageStreamingValidationAndLimits(t *testing.T) {
	srv, _, dataDir, _ := setupContentUploadTest(t, 1, 2)
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)

	mapsDir := filepath.Join(dataDir, "maps")
	pngMagic := []byte("\x89PNG\r\n\x1a\nfake-png-payload-data")
	jpgMagic := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	webpMagic := []byte("RIFF\x24\x00\x00\x00WEBPVP8 ")

	putImg := func(r io.Reader, ct string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPut, hs.URL+"/v1/maps/chernarusplus/image", r)
		require.NoError(t, err)
		req.Header.Set("Content-Type", ct)
		resp, err := hs.Client().Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp, b
	}

	// 1. Formato invalido rejeitado pelos magic bytes -> 400.
	resp, _ := putImg(bytes.NewReader([]byte("not an image file at all")), "application/octet-stream")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// 2. Upload PNG em streaming -> 200 e arquivo salvo atomicamente sem sobrar .ord.tmp.
	resp, body := putImg(bytes.NewReader(pngMagic), "image/png")
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	savedPNG, err := os.ReadFile(filepath.Join(mapsDir, "chernarusplus.png"))
	require.NoError(t, err)
	assert.Equal(t, pngMagic, savedPNG)

	// 3. Acima de 32 MiB em streaming (sem alocar 32 MiB em RAM no teste) -> 413 e preserva PNG anterior.
	tooBig := io.MultiReader(bytes.NewReader(pngMagic), &repeatZeroReader{remaining: (content.MapImageMaxMB << 20) + 1 - int64(len(pngMagic))})
	resp, _ = putImg(tooBig, "image/png")
	assert.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)

	// Imagem antiga continua intacta e nenhum temporario sobrou em maps/.
	stillPNG, err := os.ReadFile(filepath.Join(mapsDir, "chernarusplus.png"))
	require.NoError(t, err)
	assert.Equal(t, pngMagic, stillPNG)
	entries, err := os.ReadDir(mapsDir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.False(t, strings.HasSuffix(e.Name(), ".ord.tmp"), "nao deve sobrar arquivo temporario: %s", e.Name())
	}

	// 4. Trocar PNG por JPEG remove .png antigo e grava .jpg.
	resp, body = putImg(bytes.NewReader(jpgMagic), "image/jpeg")
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	_, err = os.Stat(filepath.Join(mapsDir, "chernarusplus.png"))
	assert.True(t, os.IsNotExist(err), "extensao antiga removida apos troca atomica")
	savedJPG, err := os.ReadFile(filepath.Join(mapsDir, "chernarusplus.jpg"))
	require.NoError(t, err)
	assert.Equal(t, jpgMagic, savedJPG)

	// 5. WebP tambem aceito em streaming.
	resp, body = putImg(bytes.NewReader(webpMagic), "image/webp")
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	savedWebP, err := os.ReadFile(filepath.Join(mapsDir, "chernarusplus.webp"))
	require.NoError(t, err)
	assert.Equal(t, webpMagic, savedWebP)
}
