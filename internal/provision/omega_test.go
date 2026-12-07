package provision_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/mods"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/provision"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

func setupOmegaFixture(t *testing.T) (rootDir, serverDir string) {
	t.Helper()
	rootDir = filepath.Join(t.TempDir(), "OmegaManager")
	serverDir = filepath.Join(rootDir, "servers", "1")
	require.NoError(t, os.MkdirAll(filepath.Join(serverDir, "mpmissions", "empty.deerisle", "storage_1", "data"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(serverDir, "mpmissions", "empty.deerisle", "storage_2"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(serverDir, "profiles", "TraderPlus"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(serverDir, "@ORD Custom"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(serverDir, "@ORD Custom", "mod.cpp"), []byte(`name = "ORD Custom";`), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(serverDir, "mpmissions", "empty.deerisle", "init.c"), []byte("void main() {}"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(serverDir, "mpmissions", "empty.deerisle", "storage_1", "data", "players.bin"), []byte("playerdata"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(serverDir, "profiles", "TraderPlus", "config.json"), []byte(`{"ok":true}`), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(serverDir, "profiles", "crash.rpt"), []byte("noise"), 0o640))
	require.NoError(t, os.WriteFile(filepath.Join(serverDir, "profiles", "server.log"), []byte("noise"), 0o640))

	serverDZ := `
hostname = "Ordep Playground";
password = "SUPER_SECRET_JOIN_PASS";
passwordAdmin = "SUPER_SECRET_ADMIN_PASS";
maxPlayers = 32;
instanceId = 1;
steamQueryPort = 27016;
verifySignatures = 2;
disable3rdPerson = 1;
disableCrosshair = 0;
serverTime = "2026/11/11/08/00";
serverTimeAcceleration = 6;
serverNightTimeAcceleration = 2;
guaranteedUpdates = 1;
customApiToken = "SHOULD_BE_DROPPED_SECRET";
class Missions
{
	class DayZ
	{
		template="empty.deerisle";
	};
};
`
	require.NoError(t, os.WriteFile(filepath.Join(serverDir, "serverDZ.cfg"), []byte(serverDZ), 0o640))

	omegaCfg := `{
  "cftools": { "service_api_key": "CFTOOLS_SECRET_KEY_999" },
  "server": {
    "gameport": 2302,
    "launch_parameters": ["-freezecheck", "-dologs", "-port=9999", "-password=LEAK"]
  },
  "mods": [
    { "directory": "@CF", "file_id": 1559212036, "server_side": false, "disabled": false, "disable_updates": false },
    { "directory": "@Deerisle", "file_id": 1602372402, "server_side": false, "disabled": false, "disable_updates": false },
    { "directory": "@ORD Custom", "file_id": 0, "server_side": true, "disabled": false, "disable_updates": true },
    { "directory": "@MissingLocal", "file_id": 0, "server_side": false, "disabled": false, "disable_updates": true }
  ]
}`
	require.NoError(t, os.WriteFile(filepath.Join(serverDir, "omega.cfg"), []byte(omegaCfg), 0o640))
	return rootDir, serverDir
}

func setupOmegaEnv(t *testing.T) *env {
	t.Helper()
	e := setup(t, "ok")
	e.prov.Cfg.DataDir = e.dir
	e.prov.Cfg.DepotDir = filepath.Join(e.dir, "depot")
	e.prov.Cfg.Ports = config.Ports{BaseGame: 2302, StrideGame: 100, BaseQuery: 27016, StrideQuery: 10, RConOffset: 8, MaxSlots: 4}
	q := jobs.New(e.st, e.prov.Log)
	e.prov.Queue = q
	mm := &mods.Manager{Cfg: e.prov.Cfg, Store: e.st, Queue: q, Log: e.prov.Log}
	e.prov.Mods = mm
	return e
}

func seedDepotMod(t *testing.T, e *env, workshopID, name, version string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, e.st.W.UpsertSteamMod(ctx, dbq.UpsertSteamModParams{
		WorkshopID: workshopID, Name: name, RemoteStatus: "ok",
	}))
	p := filepath.Join(e.prov.Cfg.DepotDir, workshopID, version)
	require.NoError(t, os.MkdirAll(p, 0o750))
	require.NoError(t, e.st.W.InsertModVersion(ctx, dbq.InsertModVersionParams{
		WorkshopID: workshopID, Version: version, Path: p, SizeBytes: 10, ContentHash: "abc", BikeysJson: "[]", InstalledAt: time.Now().UnixMilli(),
	}))
}

func TestPreviewOmega_RootAndServer_NoSecretLeak(t *testing.T) {
	ctx := context.Background()
	e := setupOmegaEnv(t)
	rootDir, serverDir := setupOmegaFixture(t)
	seedDepotMod(t, e, "1559212036", "CF", "1700000000")

	// 1) Manager root lists candidates.
	rootPrev, err := e.prov.PreviewOmega(ctx, provision.OmegaRequest{SourcePath: rootDir})
	require.NoError(t, err)
	assert.Equal(t, "manager_root", rootPrev.Layout)
	assert.True(t, rootPrev.NeedsSelection)
	assert.Equal(t, []string{serverDir}, rootPrev.Candidates)

	// 2) Server preview detects everything and never leaks secrets.
	prev, err := e.prov.PreviewOmega(ctx, provision.OmegaRequest{SourcePath: serverDir})
	require.NoError(t, err)
	assert.Equal(t, "server", prev.Layout)
	assert.False(t, prev.NeedsSelection)
	assert.Equal(t, "ordep_playground", prev.SuggestedSlug)
	assert.True(t, prev.SlugOK)
	assert.Equal(t, "deerisle", prev.Map)
	assert.Equal(t, "empty.deerisle", prev.MissionTemplate)
	assert.Equal(t, "ord.deerisle", prev.MissionFolder)
	assert.True(t, prev.MissionFound)
	assert.True(t, prev.Storage.Found)
	assert.Equal(t, "storage_1", prev.Storage.Dir)
	assert.Equal(t, []string{"storage_2"}, prev.Storage.Others)
	assert.True(t, prev.Profiles.Found)
	assert.Equal(t, 1, prev.Profiles.Files) // crash.rpt and server.log filtered out
	assert.True(t, prev.HasJoinPassword)
	assert.True(t, prev.HasAdminPass)
	assert.False(t, prev.AutoRestart)
	assert.Equal(t, []string{"-freezecheck", "-dologs"}, prev.ExtraFlags)
	assert.Equal(t, 1, prev.ExtraKeys) // guaranteedUpdates only; customApiToken dropped

	require.Len(t, prev.Mods, 4)
	assert.Equal(t, "link", prev.Mods[0].Action)
	assert.True(t, prev.Mods[0].InDepot)
	assert.Equal(t, "download", prev.Mods[1].Action)
	assert.False(t, prev.Mods[1].InDepot)
	assert.Equal(t, "import_local", prev.Mods[2].Action)
	assert.Equal(t, "servermod", prev.Mods[2].Type)
	assert.Equal(t, "skip", prev.Mods[3].Action)

	raw, err := json.Marshal(prev)
	require.NoError(t, err)
	body := string(raw)
	for _, secret := range []string{"SUPER_SECRET_JOIN_PASS", "SUPER_SECRET_ADMIN_PASS", "CFTOOLS_SECRET_KEY_999", "SHOULD_BE_DROPPED_SECRET", "LEAK"} {
		assert.NotContains(t, body, secret)
	}
}

func TestPreviewOmega_PathValidationAndJunctions(t *testing.T) {
	ctx := context.Background()
	e := setupOmegaEnv(t)
	_, serverDir := setupOmegaFixture(t)

	for _, bad := range []string{
		"",
		`relative\path`,
		serverDir + `\..\1`,
		`\\.\PhysicalDrive0`,
		`\\?\C:\Windows`,
		e.prov.Cfg.InstancesDir,
		e.prov.Cfg.DataDir,
	} {
		_, err := e.prov.PreviewOmega(ctx, provision.OmegaRequest{SourcePath: bad})
		require.Error(t, err, "esperava erro para %q", bad)
		assert.Equal(t, cli.ExitUsage, cli.Code(err), "caminho %q", bad)
	}

	// Junction pointing to serverDir must be rejected.
	link := filepath.Join(t.TempDir(), "omega_link")
	if jerr := depot.CreateJunction(link, serverDir); jerr != nil {
		t.Logf("CreateJunction indisponivel neste ambiente (%v); pulando subteste de junction", jerr)
	} else {
		_, err := e.prov.PreviewOmega(ctx, provision.OmegaRequest{SourcePath: link})
		require.Error(t, err)
		assert.Equal(t, cli.ExitUsage, cli.Code(err))
	}
}

func TestPreviewOmega_PortAndSlugConflicts(t *testing.T) {
	ctx := context.Background()
	e := setupOmegaEnv(t)
	_, serverDir := setupOmegaFixture(t)

	// Seed an existing instance using slot 0 (game=2302, query=27016, rcon=2310).
	now := time.Now().UnixMilli()
	require.NoError(t, e.st.W.InsertInstance(ctx, dbq.InsertInstanceParams{
		ID: "ordep_playground", Name: "Existente", ServerAppID: provision.AppStable,
		RootPath:        filepath.Join(e.prov.Cfg.InstancesDir, "ordep_playground"),
		MissionTemplate: "dayzOffline.chernarusplus", MissionFolder: "ord.chernarusplus",
		PortSlot: 0, GamePort: 2302, QueryPort: 27016, RconPort: 2310,
		RconPasswordEnc: "enc", CreatedAt: now, UpdatedAt: now,
	}))

	prev, err := e.prov.PreviewOmega(ctx, provision.OmegaRequest{SourcePath: serverDir, Slug: "ordep_playground"})
	require.NoError(t, err)
	assert.Equal(t, "ordep_playground_2", prev.SuggestedSlug)
	assert.False(t, prev.SlugOK)
	assert.NotEmpty(t, prev.SlugError)
	assert.NotEmpty(t, prev.Ports.Conflicts)
	assert.Equal(t, 2402, prev.Ports.Suggested.Game)
	assert.Equal(t, 27026, prev.Ports.Suggested.Query)
}

func TestImportOmega_FullFlowAndOptions(t *testing.T) {
	ctx := context.Background()
	e := setupOmegaEnv(t)
	_, serverDir := setupOmegaFixture(t)
	seedDepotMod(t, e, "1559212036", "CF", "1700000000")

	res, err := e.prov.ImportOmega(ctx, provision.OmegaImportRequest{
		SourcePath:  serverDir,
		Slug:        "deer_migrated",
		Name:        "Deerisle Migrado",
		RequestedBy: "admin",
	})
	require.NoError(t, err)
	assert.Equal(t, "deer_migrated", res.ID)
	assert.NotEmpty(t, res.JobID)
	assert.Equal(t, 3, res.ModsLinked) // CF + Deerisle + ORD Custom
	assert.Equal(t, 1, res.LocalImported)
	assert.Len(t, res.DownloadJobs, 1) // Deerisle queued for download
	assert.True(t, res.StorageCopied)
	assert.True(t, res.ProfilesCopied)

	// No secrets in result or logs.
	raw, _ := json.Marshal(res)
	for _, secret := range []string{"SUPER_SECRET_JOIN_PASS", "SUPER_SECRET_ADMIN_PASS", "CFTOOLS_SECRET_KEY_999"} {
		assert.NotContains(t, string(raw), secret)
		assert.NotContains(t, e.logs.String(), secret)
	}

	// Verify DB state: auto_restart = 0, encrypted passwords, mods linked.
	inst, err := e.st.R.GetInstance(ctx, "deer_migrated")
	require.NoError(t, err)
	assert.Equal(t, int64(0), inst.AutoRestart)
	assert.Equal(t, "ord.deerisle", inst.MissionFolder)
	assert.Equal(t, int64(2302), inst.GamePort)

	scfg, err := e.st.R.GetServerCfg(ctx, "deer_migrated")
	require.NoError(t, err)
	require.NotNil(t, scfg.PasswordEnc)
	joinDec, err := e.box.Decrypt(*scfg.PasswordEnc)
	require.NoError(t, err)
	assert.Equal(t, "SUPER_SECRET_JOIN_PASS", joinDec)
	adminDec, err := e.box.Decrypt(scfg.AdminPasswordEnc)
	require.NoError(t, err)
	assert.Equal(t, "SUPER_SECRET_ADMIN_PASS", adminDec)

	// Verify atomic serverDZ.cfg was written and mission/storage/profiles were copied.
	cfgBytes, err := os.ReadFile(filepath.Join(inst.RootPath, "configs", "serverDZ.cfg"))
	require.NoError(t, err)
	assert.Contains(t, string(cfgBytes), `hostname = "Deerisle Migrado";`)
	assert.Contains(t, string(cfgBytes), `template = "ord.deerisle";`)
	assert.FileExists(t, filepath.Join(inst.RootPath, "server", "mpmissions", "ord.deerisle", "init.c"))
	assert.FileExists(t, filepath.Join(inst.RootPath, "server", "mpmissions", "ord.deerisle", "storage_1", "data", "players.bin"))
	assert.NoFileExists(t, filepath.Join(inst.RootPath, "server", "mpmissions", "ord.deerisle", "storage_2"))
	assert.FileExists(t, filepath.Join(inst.RootPath, "profiles", "TraderPlus", "config.json"))
	assert.NoFileExists(t, filepath.Join(inst.RootPath, "profiles", "crash.rpt"))

	// Second import with IncludeStorage=false & IncludeProfiles=false and port conflict check.
	f := false
	_, err = e.prov.ImportOmega(ctx, provision.OmegaImportRequest{
		SourcePath: serverDir,
		Slug:       "deer_conflict_port",
		Ports:      &provision.OmegaPortSet{Game: 2302, Query: 27099, RCon: 2399},
	})
	require.Error(t, err)
	assert.Equal(t, cli.ExitConflict, cli.Code(err))

	res2, err := e.prov.ImportOmega(ctx, provision.OmegaImportRequest{
		SourcePath:      serverDir,
		Slug:            "deer_nostorage",
		IncludeStorage:  &f,
		IncludeProfiles: &f,
		RequestedBy:     "admin",
	})
	require.NoError(t, err)
	assert.False(t, res2.StorageCopied)
	assert.False(t, res2.ProfilesCopied)
	inst2, err := e.st.R.GetInstance(ctx, "deer_nostorage")
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(inst2.RootPath, "server", "mpmissions", "ord.deerisle", "storage_1"))
	assert.NoDirExists(t, filepath.Join(inst2.RootPath, "profiles", "TraderPlus"))
}
