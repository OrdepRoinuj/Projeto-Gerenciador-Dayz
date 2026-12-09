package content_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/platform"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// typesFile e o nome do arquivo de tipos em disco nos testes: "Types.xml" onde o sistema de
// arquivos ignora maiusculas (NTFS, testa a grafia preservada) e "types.xml" no Linux, onde os
// dois nomes seriam arquivos diferentes.
var typesFile = map[bool]string{true: "Types.xml", false: "types.xml"}[platform.CaseInsensitiveFS]

const types = "<types>\n    <type name=\"AKM\">\n        <nominal>10</nominal>\n    </type>\n</types>\n"

func setup(t *testing.T) (*content.Service, string) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.Migrate(ctx)
	require.NoError(t, err)
	root := filepath.Join(dir, "instances", "chernarus_1")
	mission := filepath.Join(root, "server", "mpmissions", "ord.chernarusplus")
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "db"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", typesFile), []byte(types), 0o640))
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{ID: "chernarus_1", Name: "C", RootPath: root,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus", GamePort: 2302, QueryPort: 27016,
		RconPort: 2310, RconPasswordEnc: "x", CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1}))
	return &content.Service{Cfg: &config.Config{ContentMaxFileMB: 1}, Store: st}, mission
}

func TestDraftLifecycle(t *testing.T) {
	s, mission := setup(t)
	ctx := context.Background()
	st, err := s.Status(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Zero(t, st.DraftRev)
	assert.Empty(t, st.Files)

	f, err := s.Read(ctx, "chernarus_1", "db/types.xml")
	require.NoError(t, err, "le pelo nome em minusculas mesmo com Types.xml em disco (NTFS)")
	assert.Equal(t, types, string(f.Content))
	assert.False(t, f.InDraft)

	edited := []byte(types[:len(types)-40] + "<nominal>20</nominal>\n    </type>\n</types>\n")
	rev, err := s.Save(ctx, "chernarus_1", "db/types.xml", edited, f.DraftRev, "dono")
	require.NoError(t, err)
	assert.Equal(t, int64(1), rev)

	// segunda pessoa com a revisao velha: recusada
	_, err = s.Save(ctx, "chernarus_1", "db/types.xml", []byte("<types/>"), 0, "outro")
	require.ErrorIs(t, err, content.ErrStaleDraft)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))

	if runtime.GOOS == "windows" {
		_, err = s.Save(ctx, "chernarus_1", "db/Types.xml", edited, rev, "dono")
		require.NoError(t, err)
		st, _ = s.Status(ctx, "chernarus_1")
		require.Len(t, st.Files, 1, "db/Types.xml e db/types.xml sao uma linha so (T-35)")
	}

	f, err = s.Read(ctx, "chernarus_1", "db/types.xml")
	require.NoError(t, err)
	assert.True(t, f.InDraft)
	assert.Equal(t, string(edited), string(f.Content), "o editor ve o rascunho")
	assert.False(t, f.Conflict)
	disk, _ := os.ReadFile(filepath.Join(mission, "db", typesFile))
	assert.Equal(t, types, string(disk), "o disco nunca muda na edicao (spec §13.1)")

	// alguem mexeu no disco por fora: conflito visivel
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", typesFile), []byte(types+"<!-- x -->\n"), 0o640))
	f, _ = s.Read(ctx, "chernarus_1", "db/types.xml")
	assert.True(t, f.Conflict)
	require.NoError(t, os.WriteFile(filepath.Join(mission, "db", typesFile), []byte(types), 0o640))

	// arquivo novo
	rev, err = s.Save(ctx, "chernarus_1", "custom/my_types.xml", []byte("<types/>\n"), f.DraftRev, "dono")
	require.NoError(t, err)
	f, err = s.Read(ctx, "chernarus_1", "custom/my_types.xml")
	require.NoError(t, err)
	assert.False(t, f.Exists)
	assert.Nil(t, f.BaseSHA, "arquivo novo nao tem base")

	// voltar ao conteudo do disco tira do rascunho
	rev, err = s.Save(ctx, "chernarus_1", "db/types.xml", []byte(types), rev, "dono")
	require.NoError(t, err)
	st, _ = s.Status(ctx, "chernarus_1")
	require.Len(t, st.Files, 1)
	assert.Equal(t, "custom/my_types.xml", st.Files[0].Path)

	_, err = s.Drop(ctx, "chernarus_1", "db/types.xml", rev, "dono")
	require.Error(t, err, "nao esta no rascunho")
	_, err = s.Save(ctx, "chernarus_1", "../fora.xml", []byte("x"), rev, "dono")
	require.ErrorIs(t, err, content.ErrBadPath)
	_, err = s.Save(ctx, "chernarus_1", "db/CON.xml", []byte("x"), rev, "dono")
	require.ErrorIs(t, err, content.ErrBadPath)
	_, err = s.Save(ctx, "chernarus_1", "db/big.xml", make([]byte, 2<<20), rev, "dono")
	require.Error(t, err, "acima de ORD_CONTENT_MAX_FILE_MB")

	n, err := s.Discard(ctx, "chernarus_1")
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	st, _ = s.Status(ctx, "chernarus_1")
	assert.Empty(t, st.Files)
	assert.Zero(t, st.DraftRev)
}

func TestMapOfPrioritizesActiveMissionFolder(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ord.db"))
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	_, err = st.Migrate(ctx)
	require.NoError(t, err)

	root := filepath.Join(dir, "inst")
	require.NoError(t, st.W.CreateInstance(ctx, dbq.CreateInstanceParams{
		ID: "m1", Name: "M1", RootPath: root,
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "custom.namalsk",
		GamePort: 2302, QueryPort: 27016, RconPort: 2310, RconPasswordEnc: "x",
		CpuCount: 2, LimitFps: 60, CreatedAt: 1, UpdatedAt: 1,
	}))
	s := &content.Service{Cfg: &config.Config{DataDir: dir, ContentMaxFileMB: 1}, Store: st}

	m, err := s.MapOf(ctx, "m1")
	require.NoError(t, err)
	assert.Equal(t, "namalsk", m)

	info, err := s.Map(ctx, m)
	require.NoError(t, err)
	assert.Equal(t, float64(12800), info.WorldSize)
}

func TestC3BlockedPathsUTF8AndExtAllowlist(t *testing.T) {
	s, mission := setup(t)
	ctx := context.Background()

	require.NoError(t, os.MkdirAll(filepath.Join(mission, "storage_1"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "storage_1", "players.db"), []byte("sqlite"), 0o640))
	require.NoError(t, os.MkdirAll(filepath.Join(mission, "profiles"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(mission, "profiles", "server.txt"), []byte("log"), 0o640))

	for _, blocked := range []string{"storage_1/players.db", "STORAGE_1/data.xml", "profiles/server.txt", "PROFILES/cfg.json"} {
		_, err := s.Read(ctx, "chernarus_1", blocked)
		require.ErrorIs(t, err, content.ErrBadPath, "Read deve bloquear %s", blocked)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))

		_, err = s.Save(ctx, "chernarus_1", blocked, []byte("<x/>"), 0, "admin")
		require.ErrorIs(t, err, content.ErrBadPath, "Save deve bloquear %s", blocked)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
	}

	// Extensoes fora da allowlist (.xml, .json, .c, .txt) devem falhar com ExitUsage (HTTP 400).
	for _, forbidden := range []string{"db/payload.bin", "db/players.db", "db/tool.exe", "db/sem_extensao", "db/config.cfg"} {
		_, err := s.Save(ctx, "chernarus_1", forbidden, []byte("abc"), 0, "admin")
		require.Error(t, err, "Save deve recusar %s", forbidden)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
	}

	// Bytes nao-UTF-8 devem falhar com ExitUsage (HTTP 400).
	_, err := s.Save(ctx, "chernarus_1", "db/types.xml", []byte{0xff, 0xfe, 0x00, 0x80}, 0, "admin")
	require.Error(t, err, "Save deve recusar conteudo nao-UTF-8")
	assert.Equal(t, cli.ExitUsage, cli.Code(err))

	// Extensoes permitidas (case-insensitive) com UTF-8 valido sao aceitas.
	rev := int64(0)
	for _, okPath := range []string{"custom/a.XML", "custom/b.json", "custom/c.C", "custom/d.TXT"} {
		rev, err = s.Save(ctx, "chernarus_1", okPath, []byte("conteudo valido utf-8"), rev, "admin")
		require.NoError(t, err, "Save deve aceitar %s", okPath)
	}
}
