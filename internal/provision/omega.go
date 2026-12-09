package provision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/config"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/gamecfg"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/jobs"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/secrets"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Limites de leitura da origem (o Omega Manager nao e confiavel: so le o que precisa).
const (
	omegaMaxCfgBytes = 1 << 20
	omegaMaxMods     = 500
)

var (
	serverTimeRe  = regexp.MustCompile(`^(SystemTime|\d{4}/\d{1,2}/\d{1,2}/\d{1,2}/\d{1,2})$`)
	nonSlugRe     = regexp.MustCompile(`[^a-z0-9_]+`)
	sensitiveName = regexp.MustCompile(`(?i)pass|secret|token|rcon|apikey|api_key`)
)

// OmegaMod e um mod detectado no omega.cfg.
type OmegaMod struct {
	Directory  string `json:"directory"`
	WorkshopID string `json:"workshop_id"` // ID Steam ou local_<slug>
	Kind       string `json:"kind"`        // steam | local
	Type       string `json:"type"`        // mod | servermod
	Enabled    bool   `json:"enabled"`
	AutoUpdate bool   `json:"auto_update"`
	DirFound   bool   `json:"dir_found"`
	InDepot    bool   `json:"in_depot"`
	Version    string `json:"version,omitempty"`
	// Action: link (ja no deposito), download (enfileira download_mod), import_local, skip.
	Action string `json:"action"`
	Note   string `json:"note,omitempty"`

	localPath string
	localSlug string
	order     int64
}

// OmegaPortSet agrupa as portas de uma instancia.
type OmegaPortSet struct {
	Game  int `json:"game"`
	Query int `json:"query"`
	RCon  int `json:"rcon"`
}

// OmegaPortConflict descreve uma porta detectada que ja pertence a outra instancia.
type OmegaPortConflict struct {
	Port     int    `json:"port"`
	Role     string `json:"role"` // game | query | rcon
	Instance string `json:"instance"`
}

// OmegaPart descreve uma parte opcional copiada (persistencia, profiles).
type OmegaPart struct {
	Found  bool     `json:"found"`
	Dir    string   `json:"dir,omitempty"`
	Files  int      `json:"files"`
	Bytes  int64    `json:"bytes"`
	Others []string `json:"others,omitempty"`
}

// OmegaPreview e a inspecao sem mutacao de uma pasta do Omega Manager. Nunca contem senhas:
// so indicadores booleanos de existencia.
type OmegaPreview struct {
	SourcePath     string   `json:"source_path"`
	Layout         string   `json:"layout"` // server | manager_root
	NeedsSelection bool     `json:"needs_selection"`
	Candidates     []string `json:"candidates,omitempty"`

	SuggestedSlug string `json:"suggested_slug"`
	Slug          string `json:"slug"`
	SlugOK        bool   `json:"slug_ok"`
	SlugError     string `json:"slug_error,omitempty"`
	Name          string `json:"name"`

	Map             string `json:"map"`
	MissionTemplate string `json:"mission_template"`
	MissionFolder   string `json:"mission_folder"`
	MissionFound    bool   `json:"mission_found"`
	MissionFiles    int    `json:"mission_files"`
	MissionBytes    int64  `json:"mission_bytes"`

	Ports struct {
		Detected  OmegaPortSet        `json:"detected"`
		Suggested OmegaPortSet        `json:"suggested"`
		Conflicts []OmegaPortConflict `json:"conflicts"`
	} `json:"ports"`

	Storage  OmegaPart `json:"storage"`
	Profiles OmegaPart `json:"profiles"`

	MaxPlayers      int      `json:"max_players"`
	InstanceID      int      `json:"instance_id"`
	HasJoinPassword bool     `json:"has_join_password"`
	HasAdminPass    bool     `json:"has_admin_password"`
	ExtraKeys       int      `json:"extra_keys"`
	ExtraFlags      []string `json:"extra_flags"`
	AutoRestart     bool     `json:"auto_restart"` // sempre false: inicio manual

	Mods     []OmegaMod `json:"mods"`
	Warnings []string   `json:"warnings"`
}

// OmegaRequest e a entrada de preview.
type OmegaRequest struct {
	SourcePath string `json:"source_path"`
	Slug       string `json:"slug,omitempty"`
}

// OmegaImportRequest e a entrada da importacao.
type OmegaImportRequest struct {
	SourcePath      string        `json:"source_path"`
	Slug            string        `json:"slug"`
	Name            string        `json:"name,omitempty"`
	Ports           *OmegaPortSet `json:"ports,omitempty"` // nil = proximo slot livre
	IncludeStorage  *bool         `json:"include_storage,omitempty"`
	IncludeProfiles *bool         `json:"include_profiles,omitempty"`
	RequestedBy     string        `json:"-"`
}

// OmegaImported e o resultado da importacao.
type OmegaImported struct {
	ID             string       `json:"id"`
	JobID          string       `json:"job_id"`
	Ports          OmegaPortSet `json:"ports"`
	ModsLinked     int          `json:"mods_linked"`
	LocalImported  int          `json:"local_imported"`
	DownloadJobs   []string     `json:"download_jobs"`
	StorageCopied  bool         `json:"storage_copied"`
	ProfilesCopied bool         `json:"profiles_copied"`
	Warnings       []string     `json:"warnings"`
}

// ModDepot e o que a importacao precisa do gerenciador de mods (mods.Manager).
type ModDepot interface {
	EnqueueDownload(ctx context.Context, workshopID, requestedBy string) (string, error)
	ImportLocalFromRoot(ctx context.Context, allowedRoot, slug, path, name string) (string, string, error)
}

// ---- validacao de caminhos ------------------------------------------------------------------

func isReparse(fi fs.FileInfo) bool { return fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 }

func within(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func realOrClean(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// resolveSource valida o caminho de origem: absoluto, sem "..", sem caminhos de dispositivo, sem
// links simbolicos/junctions em nenhum componente e fora das pastas do proprio ToxicLoopZ.
func (p *Provisioner) resolveSource(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", usage("informe o caminho da pasta do Omega Manager")
	}
	if strings.ContainsRune(raw, 0) || len(raw) > 1024 {
		return "", usage("caminho de origem invalido")
	}
	if strings.HasPrefix(raw, `\\.\`) || strings.HasPrefix(raw, `\\?\`) {
		return "", usage("caminhos de dispositivo (\\\\.\\ e \\\\?\\) nao sao aceitos")
	}
	if !filepath.IsAbs(raw) {
		return "", usage("o caminho de origem precisa ser absoluto")
	}
	for _, seg := range strings.FieldsFunc(raw, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", usage("o caminho de origem nao pode conter \"..\"")
		}
	}
	clean := filepath.Clean(raw)
	// Nenhum componente pode ser link simbolico/junction (escape do escopo informado).
	vol := filepath.VolumeName(clean)
	rest := strings.TrimPrefix(clean, vol)
	cur := vol + string(filepath.Separator)
	for _, seg := range strings.Split(strings.Trim(rest, `\/`), string(filepath.Separator)) {
		if seg == "" {
			continue
		}
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if err != nil {
			return "", usage("pasta de origem inexistente ou inacessivel: %s", clean)
		}
		if isReparse(fi) {
			return "", usage("%s e um link simbolico/junction; informe o caminho real", cur)
		}
	}
	st, err := os.Stat(clean)
	if err != nil || !st.IsDir() {
		return "", usage("pasta de origem inexistente: %s", clean)
	}
	real := realOrClean(clean)
	for _, zone := range []string{p.Cfg.DataDir, p.Cfg.InstancesDir, p.Cfg.DepotDir} {
		if zone == "" {
			continue
		}
		z := realOrClean(zone)
		if within(z, real) || within(real, z) {
			return "", usage("a origem nao pode estar dentro (nem conter) as pastas de dados do ToxicLoopZ (%s)", zone)
		}
	}
	return real, nil
}

// safeJoin junta nomes simples (sem separadores) a uma base, recusando escapes.
func safeJoin(base, name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\:`) || strings.Contains(name, "..") {
		return "", fmt.Errorf("nome %q invalido", name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7F {
			return "", fmt.Errorf("nome %q com caractere de controle", name)
		}
	}
	return filepath.Join(base, name), nil
}

// lstatDir devolve true se p e uma pasta real (nao link/junction).
func lstatDir(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.IsDir() && !isReparse(fi)
}

func readSmallFile(p string) ([]byte, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if isReparse(fi) || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s nao e um arquivo regular", filepath.Base(p))
	}
	if fi.Size() > omegaMaxCfgBytes {
		return nil, fmt.Errorf("%s maior que %d bytes", filepath.Base(p), omegaMaxCfgBytes)
	}
	return os.ReadFile(p)
}

// ---- varredura e copia ----------------------------------------------------------------------

type treeFilter func(rel string, d fs.DirEntry) bool // false = ignora (e nao desce em pastas)

type treeStats struct {
	Files   int
	Bytes   int64
	Skipped int // links/junctions recusados
}

func isLogLike(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".rpt", ".adm", ".log", ".mdmp", ".bidmp", ".tmp":
		return true
	}
	return false
}

func scanTree(ctx context.Context, root string, keep treeFilter) (treeStats, error) {
	var st treeStats
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if path == root {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		if d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			st.Skipped++
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if keep != nil && !keep(rel, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			info, ierr := d.Info()
			if ierr != nil {
				return ierr
			}
			st.Files++
			st.Bytes += info.Size()
		}
		return nil
	})
	return st, err
}

// copyTree copia src para dst em streaming (nunca carrega arquivos inteiros em memoria),
// ignorando links/junctions e o que o filtro recusar. dst nao pode existir.
func copyTree(ctx context.Context, src, dst string, keep treeFilter) error {
	if err := os.MkdirAll(dst, 0o750); err != nil {
		return fmt.Errorf("criando %s: %w", dst, err)
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if path == src {
			return nil
		}
		rel, rerr := filepath.Rel(src, path)
		if rerr != nil {
			return rerr
		}
		if d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if keep != nil && !keep(rel, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyFileStream(path, target)
	})
}

func copyFileStream(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
	}()
	_, err = io.Copy(out, in)
	return err
}

// ---- inspecao -------------------------------------------------------------------------------

type omegaCfgFile struct {
	Server struct {
		GamePort int      `json:"gameport"`
		Launch   []string `json:"launch_parameters"`
	} `json:"server"`
	Mods []struct {
		Directory      string `json:"directory"`
		DisableUpdates bool   `json:"disable_updates"`
		Disabled       bool   `json:"disabled"`
		FileID         int64  `json:"file_id"`
		ServerSide     bool   `json:"server_side"`
	} `json:"mods"`
}

type omegaInspection struct {
	prev      OmegaPreview
	srv       string // pasta real do servidor
	cfg       parsedServerCfg
	hasCfg    bool
	adminPw   string
	joinPw    string
	extraJSON string
	launch    []string
	storageID int
}

func slugFrom(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = nonSlugRe.ReplaceAllString(s, "_")
	s = strings.Trim(s, "_")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "_")
	}
	return s
}

func validPassword(s string) bool {
	return s != "" && !strings.ContainsAny(s, "\"\r\n") && len(s) <= 128
}

// PreviewOmega inspeciona a pasta do Omega Manager sem gravar nada (nem no banco, nem em disco).
func (p *Provisioner) PreviewOmega(ctx context.Context, req OmegaRequest) (OmegaPreview, error) {
	ins, err := p.inspectOmega(ctx, req.SourcePath, req.Slug)
	if err != nil {
		return OmegaPreview{}, err
	}
	return ins.prev, nil
}

func (p *Provisioner) inspectOmega(ctx context.Context, rawPath, wantSlug string) (*omegaInspection, error) {
	src, err := p.resolveSource(rawPath)
	if err != nil {
		return nil, err
	}
	ins := &omegaInspection{srv: src}
	pv := &ins.prev
	pv.SourcePath = src
	pv.Layout = "server"
	pv.Mods = []OmegaMod{}
	pv.Warnings = []string{}
	pv.ExtraFlags = []string{}
	pv.Ports.Conflicts = []OmegaPortConflict{}
	warn := func(format string, a ...any) { pv.Warnings = append(pv.Warnings, fmt.Sprintf(format, a...)) }

	isServer := func(dir string) bool {
		for _, f := range []string{"serverDZ.cfg", "omega.cfg"} {
			if fi, e := os.Lstat(filepath.Join(dir, f)); e == nil && fi.Mode().IsRegular() {
				return true
			}
		}
		return lstatDir(filepath.Join(dir, "mpmissions"))
	}
	if !isServer(src) {
		// Raiz do Omega Manager: lista os servidores em servers\<n>.
		serversDir := filepath.Join(src, "servers")
		if !lstatDir(serversDir) {
			return nil, usage("a pasta nao parece um servidor do Omega Manager (esperado serverDZ.cfg, omega.cfg ou mpmissions)")
		}
		entries, err := os.ReadDir(serversDir)
		if err != nil {
			return nil, fmt.Errorf("provision: lendo %s: %w", serversDir, err)
		}
		pv.Layout = "manager_root"
		pv.NeedsSelection = true
		pv.Candidates = []string{}
		for _, e := range entries {
			d := filepath.Join(serversDir, e.Name())
			if e.IsDir() && e.Type()&(fs.ModeSymlink|fs.ModeIrregular) == 0 && isServer(d) {
				pv.Candidates = append(pv.Candidates, d)
			}
		}
		sort.Strings(pv.Candidates)
		if len(pv.Candidates) == 0 {
			return nil, usage("nenhum servidor encontrado em %s", serversDir)
		}
		warn("selecione um dos servidores encontrados")
		return ins, nil
	}

	// serverDZ.cfg (opcional).
	if b, err := readSmallFile(filepath.Join(src, "serverDZ.cfg")); err == nil {
		ins.cfg = parseServerCfg(string(b))
		ins.hasCfg = true
	} else if errors.Is(err, fs.ErrNotExist) {
		ins.cfg = parsedServerCfg{Keys: map[string]cfgValue{}}
		warn("serverDZ.cfg ausente: usando padroes")
	} else {
		ins.cfg = parsedServerCfg{Keys: map[string]cfgValue{}}
		warn("serverDZ.cfg ilegivel (%v): usando padroes", err)
	}

	// omega.cfg (opcional): so decodifica os campos usados (webhooks/chaves nunca sao lidos).
	var oc omegaCfgFile
	if b, err := readSmallFile(filepath.Join(src, "omega.cfg")); err == nil {
		if jerr := json.Unmarshal(b, &oc); jerr != nil {
			warn("omega.cfg invalido: portas, flags e mods nao foram detectados")
			oc = omegaCfgFile{}
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		warn("omega.cfg ausente: portas, flags e mods nao foram detectados")
	} else {
		warn("omega.cfg ilegivel: portas, flags e mods nao foram detectados")
	}

	p.fillIdentity(ctx, ins, filepath.Base(src), wantSlug)
	if err := p.fillMission(ctx, ins, warn); err != nil {
		return nil, err
	}
	if err := p.fillParts(ctx, ins, warn); err != nil {
		return nil, err
	}
	if err := p.fillServerSettings(ins, oc.Server.Launch, warn); err != nil {
		return nil, err
	}
	if err := p.fillPorts(ctx, ins, oc.Server.GamePort, warn); err != nil {
		return nil, err
	}
	p.fillMods(ctx, ins, oc, warn)
	return ins, nil
}

func (p *Provisioner) fillIdentity(ctx context.Context, ins *omegaInspection, folder, wantSlug string) {
	pv := &ins.prev
	hn, _ := ins.cfg.get("hostname")
	name := strings.Join(strings.Fields(hn.Str), " ")
	if len([]rune(name)) > 80 {
		name = string([]rune(name)[:80])
	}
	base := slugFrom(name)
	if base == "" {
		base = slugFrom("omega_" + folder)
	}
	for len(base) < 3 {
		base += "_x"
	}
	pv.Name = name
	if pv.Name == "" {
		pv.Name = "Omega " + folder
	}
	existing, err := p.Store.R.ListInstances(ctx)
	if err != nil {
		pv.Warnings = append(pv.Warnings, "nao foi possivel listar as instancias existentes")
	}
	taken := map[string]bool{}
	for _, in := range existing {
		taken[in.ID] = true
	}
	sug := base
	for n := 2; taken[sug] || p.rootExists(sug); n++ {
		suffix := "_" + strconv.Itoa(n)
		b := base
		if len(b)+len(suffix) > 40 {
			b = b[:40-len(suffix)]
		}
		sug = b + suffix
	}
	pv.SuggestedSlug = sug
	pv.Slug = sug
	if wantSlug != "" {
		pv.Slug = wantSlug
	}
	switch {
	case !slugRe.MatchString(pv.Slug):
		pv.SlugError = "slug invalido (use ^[a-z0-9_]{3,40}$)"
	case taken[pv.Slug]:
		pv.SlugError = "ja existe uma instancia com este slug"
	case p.rootExists(pv.Slug):
		pv.SlugError = "a pasta da instancia ja existe e nao esta vazia"
	default:
		pv.SlugOK = true
	}
}

func (p *Provisioner) rootExists(slug string) bool {
	entries, err := os.ReadDir(filepath.Join(p.Cfg.InstancesDir, slug))
	return err == nil && len(entries) > 0
}

func (p *Provisioner) fillMission(ctx context.Context, ins *omegaInspection, warn func(string, ...any)) error {
	pv := &ins.prev
	mp := filepath.Join(ins.srv, "mpmissions")
	tpl := ins.cfg.Template
	if tpl == "" && lstatDir(mp) {
		// Sem serverDZ.cfg: se houver uma unica missao nao-vanilla, assume-a.
		if entries, err := os.ReadDir(mp); err == nil {
			var cands []string
			for _, e := range entries {
				if e.IsDir() && tplRe.MatchString(e.Name()) {
					cands = append(cands, e.Name())
				}
			}
			if len(cands) == 1 {
				tpl = cands[0]
			}
		}
	}
	if tpl == "" {
		warn("missao nao detectada (class Missions ausente no serverDZ.cfg)")
		return nil
	}
	if !tplRe.MatchString(tpl) {
		warn("template de missao %q invalido; a importacao sera recusada", tpl)
		return nil
	}
	pv.MissionTemplate = tpl
	pv.Map = tpl[strings.LastIndex(tpl, ".")+1:]
	if !mapRe.MatchString(pv.Map) {
		warn("mapa %q invalido; a importacao sera recusada", pv.Map)
		pv.Map = ""
		return nil
	}
	pv.MissionFolder = "ord." + pv.Map
	dir, err := safeJoin(mp, tpl)
	if err != nil || !lstatDir(dir) {
		warn("pasta da missao %s nao encontrada em mpmissions", tpl)
		return nil
	}
	pv.MissionFound = true
	st, err := scanTree(ctx, dir, func(rel string, d fs.DirEntry) bool {
		return !d.IsDir() || !strings.HasPrefix(strings.ToLower(d.Name()), "storage_") || strings.Contains(rel, string(filepath.Separator))
	})
	if err != nil {
		return fmt.Errorf("provision: inspecionando a missao: %w", err)
	}
	pv.MissionFiles, pv.MissionBytes = st.Files, st.Bytes
	if st.Skipped > 0 {
		warn("%d link(s)/junction(s) na missao serao ignorados", st.Skipped)
	}
	return nil
}

func (p *Provisioner) fillParts(ctx context.Context, ins *omegaInspection, warn func(string, ...any)) error {
	pv := &ins.prev
	ins.storageID = ins.cfg.int("instanceId", 1)
	if ins.storageID < 1 {
		ins.storageID = 1
	}
	if pv.MissionFound {
		mdir, _ := safeJoin(filepath.Join(ins.srv, "mpmissions"), pv.MissionTemplate)
		want := "storage_" + strconv.Itoa(ins.storageID)
		entries, err := os.ReadDir(mdir)
		if err != nil {
			return fmt.Errorf("provision: lendo a missao: %w", err)
		}
		for _, e := range entries {
			if !e.IsDir() || !strings.HasPrefix(strings.ToLower(e.Name()), "storage_") {
				continue
			}
			if e.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
				warn("%s e um link/junction e sera ignorado", e.Name())
				continue
			}
			if e.Name() == want {
				pv.Storage.Found, pv.Storage.Dir = true, e.Name()
			} else {
				pv.Storage.Others = append(pv.Storage.Others, e.Name())
			}
		}
		if pv.Storage.Found {
			st, err := scanTree(ctx, filepath.Join(mdir, want), nil)
			if err != nil {
				return fmt.Errorf("provision: inspecionando a persistencia: %w", err)
			}
			pv.Storage.Files, pv.Storage.Bytes = st.Files, st.Bytes
		} else {
			warn("persistencia %s nao encontrada na missao", want)
		}
		if len(pv.Storage.Others) > 0 {
			warn("outras pastas de persistencia nao serao copiadas: %s", strings.Join(pv.Storage.Others, ", "))
		}
		if pv.Storage.Found {
			warn("pare o servidor no Omega Manager antes de importar: a persistencia e copiada como esta no disco")
		}
	}
	prof := filepath.Join(ins.srv, "profiles")
	if lstatDir(prof) {
		st, err := scanTree(ctx, prof, profileFilter)
		if err != nil {
			return fmt.Errorf("provision: inspecionando profiles: %w", err)
		}
		pv.Profiles = OmegaPart{Found: true, Dir: "profiles", Files: st.Files, Bytes: st.Bytes}
	}
	return nil
}

func profileFilter(_ string, d fs.DirEntry) bool { return d.IsDir() || !isLogLike(d.Name()) }

func (p *Provisioner) fillServerSettings(ins *omegaInspection, launch []string, warn func(string, ...any)) error {
	pv := &ins.prev
	c := ins.cfg
	pv.MaxPlayers = 60
	if _, ok := c.get("maxPlayers"); ok {
		if n := c.int("maxPlayers", 0); n >= 1 && n <= 127 {
			pv.MaxPlayers = n
		} else {
			warn("maxPlayers invalido: usando 60")
		}
	}
	pv.InstanceID = ins.storageID
	if v, ok := c.get("password"); ok && validPassword(v.Str) {
		ins.joinPw = v.Str
		pv.HasJoinPassword = true
	}
	if v, ok := c.get("passwordAdmin"); ok {
		if validPassword(v.Str) {
			ins.adminPw = v.Str
			pv.HasAdminPass = true
		} else {
			warn("senha de admin do Omega invalida para o ToxicLoopZ: sera gerada uma nova")
		}
	}
	if !pv.HasAdminPass && ins.hasCfg {
		warn("senha de admin nao aproveitada: sera gerada uma senha aleatoria")
	}
	// Chaves extras: so escalares nao gerenciados e sem nome sensivel.
	extra := map[string]any{}
	managed := map[string]bool{}
	for _, k := range []string{"steamQueryPort", "instanceId", "maxPlayers", "hostname", "password", "passwordAdmin",
		"verifySignatures", "disable3rdPerson", "disableCrosshair", "serverTime", "serverTimeAcceleration", "serverNightTimeAcceleration", "class", "Missions"} {
		managed[strings.ToLower(k)] = true
	}
	dropped := 0
	for _, k := range c.Order {
		lk := strings.ToLower(k)
		if managed[lk] {
			continue
		}
		if sensitiveName.MatchString(k) {
			dropped++
			continue
		}
		v := c.Keys[lk]
		switch {
		case v.IsStr:
			if hasCtl(v.Str) {
				dropped++
				continue
			}
			extra[k] = v.Str
		default:
			if _, err := strconv.ParseFloat(v.Str, 64); err == nil {
				extra[k] = json.Number(v.Str)
			} else if v.Str != "" && !hasCtl(v.Str) {
				extra[k] = v.Str
			}
		}
	}
	if dropped > 0 {
		warn("%d chave(s) com nome sensivel ou invalida nao foram importadas", dropped)
	}
	if c.Skipped > 0 {
		warn("%d bloco(s)/array(s) do serverDZ.cfg nao foram importados", c.Skipped)
	}
	eb, err := json.Marshal(extra)
	if err != nil {
		return fmt.Errorf("provision: extra_json: %w", err)
	}
	ins.extraJSON = string(eb)
	pv.ExtraKeys = len(extra)

	// Flags de linha de comando: so as auxiliares validas pelo gamecfg.
	for _, f := range launch {
		if sensitiveName.MatchString(f) {
			warn("flag %q ignorada (nome sensivel)", flagName(f))
			continue
		}
		if err := gamecfg.ValidateExtraFlags([]string{f}); err != nil {
			warn("flag %q ignorada (estrutural ou invalida)", flagName(f))
			continue
		}
		if !slices.Contains(ins.launch, f) {
			ins.launch = append(ins.launch, f)
		}
	}
	pv.ExtraFlags = append(pv.ExtraFlags, ins.launch...)
	return nil
}

func hasCtl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7F {
			return true
		}
	}
	return false
}

func flagName(f string) string {
	if i := strings.IndexByte(f, '='); i >= 0 {
		return f[:i]
	}
	return f
}

// usedPorts mapeia cada porta ocupada (game..game+4, query, rcon) para o dono.
func usedPorts(list []dbq.Instance) map[int]OmegaPortConflict {
	m := map[int]OmegaPortConflict{}
	for _, in := range list {
		sp := config.SlotPorts{Game: int(in.GamePort), Query: int(in.QueryPort), RCon: int(in.RconPort)}
		for i, port := range sp.All() {
			role := "game"
			switch {
			case i == config.EngineSpan+1:
				role = "query"
			case i > config.EngineSpan+1:
				role = "rcon"
			}
			m[port] = OmegaPortConflict{Port: port, Role: role, Instance: in.ID}
		}
	}
	return m
}

func portConflicts(ps OmegaPortSet, owners map[int]OmegaPortConflict) []OmegaPortConflict {
	var out []OmegaPortConflict
	sp := config.SlotPorts{Game: ps.Game, Query: ps.Query, RCon: ps.RCon}
	for i, port := range sp.All() {
		if port <= 0 {
			continue
		}
		if o, ok := owners[port]; ok {
			role := "game"
			switch {
			case i == config.EngineSpan+1:
				role = "query"
			case i > config.EngineSpan+1:
				role = "rcon"
			}
			out = append(out, OmegaPortConflict{Port: port, Role: role, Instance: o.Instance})
		}
	}
	return out
}

func (p *Provisioner) fillPorts(ctx context.Context, ins *omegaInspection, gamePort int, warn func(string, ...any)) error {
	pv := &ins.prev
	list, err := p.Store.R.ListInstances(ctx)
	if err != nil {
		return fmt.Errorf("provision: listando instancias: %w", err)
	}
	owners := usedPorts(list)
	q := ins.cfg.int("steamQueryPort", 0)
	if q < 0 || q > 65535 {
		q = 0
	}
	if gamePort < 0 || gamePort > 65535 {
		gamePort = 0
	}
	pv.Ports.Detected = OmegaPortSet{Game: gamePort, Query: q}
	if gamePort == 0 {
		warn("porta do jogo nao detectada")
	}
	// Conflitos: so checa o que foi detectado.
	det := pv.Ports.Detected
	if det.Game > 0 {
		pv.Ports.Conflicts = append(pv.Ports.Conflicts, portConflicts(OmegaPortSet{Game: det.Game}, owners)...)
	}
	if det.Query > 0 {
		if o, ok := owners[det.Query]; ok {
			pv.Ports.Conflicts = append(pv.Ports.Conflicts, OmegaPortConflict{Port: det.Query, Role: "query", Instance: o.Instance})
		}
	}
	used := map[int]bool{}
	for _, in := range list {
		used[int(in.PortSlot)] = true
	}
	for s := range p.Cfg.Ports.MaxSlots {
		if !used[s] {
			sp := p.Cfg.Ports.ForSlot(s)
			pv.Ports.Suggested = OmegaPortSet{Game: sp.Game, Query: sp.Query, RCon: sp.RCon}
			return nil
		}
	}
	warn("todos os %d slots de porta estao ocupados", p.Cfg.Ports.MaxSlots)
	return nil
}

func (p *Provisioner) fillMods(ctx context.Context, ins *omegaInspection, oc omegaCfgFile, warn func(string, ...any)) {
	pv := &ins.prev
	if len(oc.Mods) > omegaMaxMods {
		warn("mais de %d mods: apenas os primeiros serao considerados", omegaMaxMods)
		oc.Mods = oc.Mods[:omegaMaxMods]
	}
	seenID := map[string]bool{}
	seenSlug := map[string]bool{}
	var orderMod, orderServer int64
	for _, m := range oc.Mods {
		mod := OmegaMod{Directory: m.Directory, Type: "mod", Enabled: !m.Disabled, AutoUpdate: !m.DisableUpdates}
		if m.ServerSide {
			mod.Type = "servermod"
		}
		dir, err := safeJoin(ins.srv, m.Directory)
		if err != nil {
			mod.Kind, mod.Action, mod.Note = "local", "skip", "nome de pasta invalido"
			pv.Mods = append(pv.Mods, mod)
			continue
		}
		mod.DirFound = lstatDir(dir)
		if m.FileID > 0 {
			mod.Kind = "steam"
			mod.WorkshopID = strconv.FormatInt(m.FileID, 10)
			if seenID[mod.WorkshopID] {
				mod.Action, mod.Note = "skip", "ID duplicado no omega.cfg"
				pv.Mods = append(pv.Mods, mod)
				continue
			}
			seenID[mod.WorkshopID] = true
			if v, verr := p.Store.R.LatestReadyVersion(ctx, mod.WorkshopID); verr == nil {
				mod.InDepot, mod.Version, mod.Action = true, v, "link"
			} else {
				mod.Action = "download"
				mod.Note = "sera baixado pelo SteamCMD"
			}
		} else {
			mod.Kind = "local"
			slug := slugFrom(strings.TrimPrefix(m.Directory, "@"))
			for len(slug) < 2 {
				slug += "_x"
			}
			base, n := slug, 2
			for seenSlug[slug] {
				suffix := "_" + strconv.Itoa(n)
				b := base
				if len(b)+len(suffix) > 40 {
					b = b[:40-len(suffix)]
				}
				slug = b + suffix
				n++
			}
			seenSlug[slug] = true
			mod.WorkshopID = "local_" + slug
			mod.localSlug = slug
			mod.localPath = dir
			switch {
			case p.Cfg.DepotDir == "":
				mod.Action, mod.Note = "skip", "deposito indisponivel"
			case !mod.DirFound:
				mod.Action, mod.Note = "skip", "pasta do mod ausente na origem"
			default:
				mod.Action = "import_local"
				mod.Note = "copiado para o deposito como mod local"
				if v, verr := p.Store.R.LatestReadyVersion(ctx, mod.WorkshopID); verr == nil {
					mod.InDepot, mod.Version = true, v
				}
			}
		}
		if mod.Action != "skip" {
			if mod.Type == "servermod" {
				orderServer++
				mod.order = orderServer
			} else {
				orderMod++
				mod.order = orderMod
			}
		}
		pv.Mods = append(pv.Mods, mod)
	}
	if len(oc.Mods) > 0 && !slices.ContainsFunc(pv.Mods, func(m OmegaMod) bool { return m.Action != "skip" }) {
		warn("nenhum mod importavel foi detectado")
	}
}

// ---- importacao -----------------------------------------------------------------------------

func boolDef(b *bool, def bool) bool {
	if b == nil {
		return def
	}
	return *b
}

func validPorts(ps OmegaPortSet) error {
	if ps.Game < 1024 || ps.Game > 65535-config.EngineSpan {
		return usage("porta do jogo %d fora de 1024..%d", ps.Game, 65535-config.EngineSpan)
	}
	for name, v := range map[string]int{"query": ps.Query, "rcon": ps.RCon} {
		if v < 1024 || v > 65535 {
			return usage("porta %s %d fora de 1024..65535", name, v)
		}
	}
	if ps.Query == ps.RCon {
		return usage("as portas query e rcon precisam ser diferentes")
	}
	sp := config.SlotPorts{Game: ps.Game, Query: ps.Query, RCon: ps.RCon}
	all := sp.All()
	seen := map[int]bool{}
	for _, v := range all {
		if seen[v] {
			return usage("as portas se sobrepoem (jogo reserva %d..%d)", ps.Game, ps.Game+config.EngineSpan)
		}
		seen[v] = true
	}
	return nil
}

// ImportOmega cria a instancia a partir de uma pasta do Omega Manager. A origem e somente lida;
// a instancia nasce com auto_restart = 0 e o deploy do servidor e enfileirado (o DayZServer da
// origem nunca e tocado nem copiado).
func (p *Provisioner) ImportOmega(ctx context.Context, req OmegaImportRequest) (OmegaImported, error) {
	if err := p.checkSteamUser(); err != nil {
		return OmegaImported{}, err
	}
	p.importMu.Lock()
	defer p.importMu.Unlock()

	ins, err := p.inspectOmega(ctx, req.SourcePath, req.Slug)
	if err != nil {
		return OmegaImported{}, err
	}
	pv := ins.prev
	if pv.NeedsSelection {
		return OmegaImported{}, usage("a pasta informada e a raiz do Omega Manager: selecione o servidor (servers\\<n>)")
	}
	if !slugRe.MatchString(req.Slug) {
		return OmegaImported{}, usage("slug %q invalido (use ^[a-z0-9_]{3,40}$)", req.Slug)
	}
	if !pv.SlugOK {
		return OmegaImported{}, cli.Codef(cli.ExitConflict, "slug %s: %s", req.Slug, pv.SlugError)
	}
	if pv.MissionTemplate == "" || pv.Map == "" {
		return OmegaImported{}, cli.Codef(cli.ExitPrecondition, "missao do servidor nao detectada ou invalida; corrija o serverDZ.cfg de origem")
	}
	if !pv.MissionFound && !strings.HasPrefix(pv.MissionTemplate, "dayzOffline.") {
		return OmegaImported{}, cli.Codef(cli.ExitPrecondition, "a pasta da missao %s nao existe na origem (mpmissions)", pv.MissionTemplate)
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = pv.Name
	}
	if name == "" || len([]rune(name)) > 80 {
		return OmegaImported{}, usage("nome obrigatorio, ate 80 caracteres")
	}

	// Segredos: senha de admin/entrada reaproveitadas (cifradas); RCon sempre nova.
	adminPw := ins.adminPw
	var err2 error
	if adminPw == "" {
		if adminPw, err2 = secrets.RandomPassword(16); err2 != nil {
			return OmegaImported{}, err2
		}
	}
	rconPw, err := secrets.RandomPassword(24)
	if err != nil {
		return OmegaImported{}, err
	}
	rconEnc, err := p.Box.Encrypt(rconPw)
	if err != nil {
		return OmegaImported{}, err
	}
	adminEnc, err := p.Box.Encrypt(adminPw)
	if err != nil {
		return OmegaImported{}, err
	}
	var joinEnc *string
	var joinVer int64
	if ins.joinPw != "" {
		e, eerr := p.Box.Encrypt(ins.joinPw)
		if eerr != nil {
			return OmegaImported{}, eerr
		}
		joinEnc, joinVer = &e, 1
	}

	// Portas: informadas ou proximo slot livre (a checagem definitiva ocorre dentro da transacao).
	custom := req.Ports != nil
	if custom {
		if err := validPorts(*req.Ports); err != nil {
			return OmegaImported{}, err
		}
	}

	// Validacao previa do serverDZ.cfg que sera gerado (usa o mesmo gerador do boot).
	queryPort := pv.Ports.Suggested.Query
	if custom {
		queryPort = req.Ports.Query
	}
	if queryPort == 0 {
		queryPort = 27016
	}
	srvCfg := p.omegaServerValues(ins)
	if _, err := (gamecfg.ServerDZ{Hostname: name, Password: ins.joinPw, AdminPassword: adminPw, MaxPlayers: pv.MaxPlayers,
		InstanceID: ins.storageID, VerifySignatures: srvCfg.verify, Disable3rdPerson: srvCfg.d3p, DisableCrosshair: srvCfg.dch,
		ServerTime: srvCfg.serverTime, TimeAccel: srvCfg.accel, NightAccel: srvCfg.night, SteamQueryPort: queryPort,
		MissionFolder: pv.MissionFolder, ExtraJSON: ins.extraJSON}).Render(); err != nil {
		return OmegaImported{}, cli.WithCode(cli.ExitUsage, fmt.Errorf("configuracao importada invalida: %w", err))
	}

	root := filepath.Join(p.Cfg.InstancesDir, req.Slug)
	if p.rootExists(req.Slug) {
		return OmegaImported{}, cli.Codef(cli.ExitConflict, "a pasta %s ja existe e nao esta vazia", root)
	}
	out := OmegaImported{ID: req.Slug, DownloadJobs: []string{}, Warnings: slices.Clone(pv.Warnings)}

	// 1) Arquivos (so dentro de root, que ainda nao existe): se algo falhar, remove tudo.
	created := false
	cleanup := func() {
		if created {
			_ = os.RemoveAll(root)
		}
	}
	for _, d := range instanceDirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o750); err != nil {
			cleanup()
			return OmegaImported{}, fmt.Errorf("provision: criando %s: %w", d, err)
		}
		created = true
	}
	for _, d := range []string{"configs", "battleye"} {
		if err := acl.Restrict(filepath.Join(root, d)); err != nil {
			cleanup()
			return OmegaImported{}, err
		}
	}
	if err := p.copyOmegaFiles(ctx, ins, root, boolDef(req.IncludeStorage, true), boolDef(req.IncludeProfiles, true), &out); err != nil {
		cleanup()
		return OmegaImported{}, err
	}

	// 2) Mods locais -> deposito (somente leitura da origem).
	localIDs := map[string]string{} // workshop_id local -> versao ativa
	for _, m := range pv.Mods {
		if m.Action != "import_local" {
			continue
		}
		if p.Mods == nil {
			out.Warnings = append(out.Warnings, "gerenciador de mods indisponivel: mod local "+m.Directory+" ignorado")
			continue
		}
		st, serr := scanTree(ctx, m.localPath, nil)
		if serr != nil || st.Skipped > 0 {
			out.Warnings = append(out.Warnings, "mod local "+m.Directory+" ignorado (contem links/junctions ou e ilegivel)")
			continue
		}
		id, ver, ierr := p.Mods.ImportLocalFromRoot(ctx, ins.srv, m.localSlug, m.localPath, strings.TrimPrefix(m.Directory, "@"))
		if ierr != nil {
			cleanup()
			return OmegaImported{}, fmt.Errorf("provision: importando mod local %s: %w", m.Directory, ierr)
		}
		localIDs[id] = ver
		out.LocalImported++
	}

	// 3) Banco: tudo em uma transacao.
	now := p.now().UnixMilli()
	var ports OmegaPortSet
	var needDownload []string
	err = p.Store.InTx(ctx, func(q *dbq.Queries) error {
		list, err := q.ListInstances(ctx)
		if err != nil {
			return err
		}
		if _, err := q.GetInstance(ctx, req.Slug); err == nil {
			return cli.Codef(cli.ExitConflict, "instancia %s ja existe", req.Slug)
		}
		usedSlots := map[int]bool{}
		for _, in := range list {
			usedSlots[int(in.PortSlot)] = true
		}
		slot := -1
		for s := range p.Cfg.Ports.MaxSlots {
			if !usedSlots[s] {
				slot = s
				break
			}
		}
		if slot < 0 {
			return cli.Codef(cli.ExitConflict, "todos os %d slots de porta estao ocupados (ORD_PORT_MAX_SLOTS)", p.Cfg.Ports.MaxSlots)
		}
		sp := p.Cfg.Ports.ForSlot(slot)
		ports = OmegaPortSet{Game: sp.Game, Query: sp.Query, RCon: sp.RCon}
		if custom {
			ports = *req.Ports
			if cf := portConflicts(ports, usedPorts(list)); len(cf) > 0 {
				return cli.Codef(cli.ExitConflict, "porta %d (%s) ja usada pela instancia %s", cf[0].Port, cf[0].Role, cf[0].Instance)
			}
		}
		if err := q.InsertInstance(ctx, dbq.InsertInstanceParams{ID: req.Slug, Name: name, ServerAppID: AppStable, RootPath: root,
			MissionTemplate: pv.MissionTemplate, MissionFolder: pv.MissionFolder, PortSlot: int64(slot), GamePort: int64(ports.Game),
			QueryPort: int64(ports.Query), RconPort: int64(ports.RCon), RconPasswordEnc: rconEnc, CreatedAt: now, UpdatedAt: now}); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return cli.Codef(cli.ExitConflict, "instancia, pasta ou porta ja existe")
			}
			return err
		}
		if err := q.CreateServerCfg(ctx, dbq.CreateServerCfgParams{InstanceID: req.Slug, Hostname: name, PasswordEnc: joinEnc,
			PasswordVer: joinVer, AdminPasswordEnc: adminEnc, MaxPlayers: int64(pv.MaxPlayers)}); err != nil {
			return err
		}
		if err := q.UpdateServerSettings(ctx, dbq.UpdateServerSettingsParams{Hostname: name, MaxPlayers: int64(pv.MaxPlayers),
			InstanceIDCfg: int64(ins.storageID), VerifySignatures: int64(srvCfg.verify), Disable3rdPerson: b2i(srvCfg.d3p),
			DisableCrosshair: b2i(srvCfg.dch), ServerTime: srvCfg.serverTime, ServerTimeAccel: srvCfg.accel,
			ServerNightAccel: srvCfg.night, ExtraJson: ins.extraJSON, InstanceID: req.Slug}); err != nil {
			return err
		}
		inst, err := q.GetInstance(ctx, req.Slug)
		if err != nil {
			return err
		}
		flags := ins.launch
		if flags == nil {
			flags = []string{}
		}
		fb, err := json.Marshal(flags)
		if err != nil {
			return err
		}
		if err := q.UpdateInstanceSettings(ctx, dbq.UpdateInstanceSettingsParams{Name: name, CpuCount: inst.CpuCount, LimitFps: inst.LimitFps,
			CpuAffinityMask: inst.CpuAffinityMask, ExtraCliFlagsJson: string(fb),
			AutoRestart:      0, // migracao: sempre inicio manual
			AutoUpdateServer: inst.AutoUpdateServer, AutoUpdateMods: inst.AutoUpdateMods, UpdateMode: inst.UpdateMode,
			RestartCron: inst.RestartCron, ShutdownWarnMinsJson: inst.ShutdownWarnMinsJson, KickBeforeShutdown: inst.KickBeforeShutdown,
			BackupBeforeUpd: inst.BackupBeforeUpd, BackupRetention: inst.BackupRetention, BackupCron: inst.BackupCron,
			ReadyTimeoutSec: inst.ReadyTimeoutSec, RestartWhenEmpty: inst.RestartWhenEmpty, RestartMaxDeferMin: inst.RestartMaxDeferMin,
			MemRestartMb: inst.MemRestartMb, UpdatedAt: now, ID: req.Slug}); err != nil {
			return err
		}
		for _, m := range pv.Mods {
			switch m.Action {
			case "link", "download":
				if _, merr := q.GetMod(ctx, m.WorkshopID); merr != nil {
					if err := q.UpsertSteamMod(ctx, dbq.UpsertSteamModParams{WorkshopID: m.WorkshopID,
						Name: strings.TrimPrefix(m.Directory, "@"), RemoteStatus: "ok"}); err != nil {
						return err
					}
				}
			case "import_local":
				if _, ok := localIDs[m.WorkshopID]; !ok {
					continue
				}
			default:
				continue
			}
			var active *string
			if v, verr := q.LatestReadyVersion(ctx, m.WorkshopID); verr == nil {
				active = &v
			} else if m.Kind == "steam" {
				needDownload = append(needDownload, m.WorkshopID)
			}
			keys := int64(1)
			if m.Type == "servermod" {
				keys = 0
			}
			if err := q.RestoreInstanceMod(ctx, dbq.RestoreInstanceModParams{InstanceID: req.Slug, WorkshopID: m.WorkshopID,
				ModType: m.Type, LoadOrder: m.order, Enabled: b2i(m.Enabled), CopyKeys: keys, AutoUpdate: b2i(m.AutoUpdate),
				ActiveVersion: active}); err != nil {
				return err
			}
			out.ModsLinked++
		}
		cfgBytes, err := (gamecfg.ServerDZ{
			Hostname: name, Password: ins.joinPw, AdminPassword: adminPw, MaxPlayers: pv.MaxPlayers,
			InstanceID: ins.storageID, VerifySignatures: srvCfg.verify, Disable3rdPerson: srvCfg.d3p,
			DisableCrosshair: srvCfg.dch, ServerTime: srvCfg.serverTime, TimeAccel: srvCfg.accel,
			NightAccel: srvCfg.night, SteamQueryPort: ports.Query, MissionFolder: pv.MissionFolder,
			ExtraJSON: ins.extraJSON,
		}).Render()
		if err != nil {
			return fmt.Errorf("provision: gerando serverDZ.cfg: %w", err)
		}
		if err := writeFileAtomic(filepath.Join(root, "configs", "serverDZ.cfg"), cfgBytes); err != nil {
			return fmt.Errorf("provision: gravando serverDZ.cfg: %w", err)
		}
		return nil
	})
	if err != nil {
		cleanup()
		return OmegaImported{}, err
	}
	out.Ports = ports

	// 4) Fila: deploy do servidor + downloads pendentes (nada aqui encerra ou reinicia processos).
	jobID, err := p.Queue.Add(ctx, jobs.Enqueue{JobType: "deploy", InstanceID: req.Slug, Payload: deployPayload{AppID: AppStable}, RequestedBy: req.RequestedBy})
	if err != nil {
		_ = p.Store.W.SetInstanceStatus(context.WithoutCancel(ctx), dbq.SetInstanceStatusParams{Status: "stopped", UpdatedAt: p.now().UnixMilli(), ID: req.Slug})
		return out, fmt.Errorf("provision: instancia criada, mas o deploy nao foi enfileirado (use 'deploy' para reenfileirar): %w", err)
	}
	out.JobID = jobID
	if p.Mods != nil {
		for _, wid := range needDownload {
			id, derr := p.Mods.EnqueueDownload(ctx, wid, req.RequestedBy)
			if derr != nil {
				out.Warnings = append(out.Warnings, "download do mod "+wid+" nao enfileirado; use o botao de sincronizar mods")
				continue
			}
			out.DownloadJobs = append(out.DownloadJobs, id)
		}
	} else if len(needDownload) > 0 {
		out.Warnings = append(out.Warnings, "gerenciador de mods indisponivel: downloads pendentes nao enfileirados")
	}
	p.log().Info("instancia importada do Omega Manager; deploy enfileirado", "instance", req.Slug, "job", jobID, "root", root,
		"mods", out.ModsLinked, "downloads", len(out.DownloadJobs))
	return out, nil
}

type omegaServerValues struct {
	verify     int
	d3p, dch   bool
	serverTime string
	accel      float64
	night      float64
}

func (p *Provisioner) omegaServerValues(ins *omegaInspection) omegaServerValues {
	c := ins.cfg
	v := omegaServerValues{verify: 2, serverTime: "SystemTime", accel: 1, night: 1}
	if n := c.int("verifySignatures", 2); n >= 0 && n <= 2 {
		v.verify = n
	}
	v.d3p = c.int("disable3rdPerson", 0) == 1
	v.dch = c.int("disableCrosshair", 0) == 1
	if t, ok := c.get("serverTime"); ok && serverTimeRe.MatchString(t.Str) {
		v.serverTime = t.Str
	}
	if f := c.float("serverTimeAcceleration", 1); f > 0 && f <= 24 {
		v.accel = f
	}
	if f := c.float("serverNightTimeAcceleration", 1); f > 0 && f <= 64 {
		v.night = f
	}
	return v
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func writeFileAtomic(dst string, data []byte) error {
	dir := filepath.Dir(dst)
	f, err := os.CreateTemp(dir, ".serverDZ.cfg.*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := replaceFile(tmp, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// copyOmegaFiles grava missao, persistencia e profiles em root\server\mpmissions e root\profiles.
// A missao e montada numa pasta temporaria no mesmo diretorio e promovida por rename.
func (p *Provisioner) copyOmegaFiles(ctx context.Context, ins *omegaInspection, root string, withStorage, withProfiles bool, out *OmegaImported) error {
	pv := ins.prev
	if pv.MissionFound {
		srcMission, err := safeJoin(filepath.Join(ins.srv, "mpmissions"), pv.MissionTemplate)
		if err != nil {
			return usage("%v", err)
		}
		mpDst := filepath.Join(root, "server", "mpmissions")
		if err := os.MkdirAll(mpDst, 0o750); err != nil {
			return fmt.Errorf("provision: criando mpmissions: %w", err)
		}
		tmp := filepath.Join(mpDst, pv.MissionFolder+".importing")
		if err := copyTree(ctx, srcMission, tmp, func(rel string, d fs.DirEntry) bool {
			return !d.IsDir() || !strings.HasPrefix(strings.ToLower(d.Name()), "storage_") || strings.Contains(rel, string(filepath.Separator))
		}); err != nil {
			return fmt.Errorf("provision: copiando a missao: %w", err)
		}
		if withStorage && pv.Storage.Found {
			if err := copyTree(ctx, filepath.Join(srcMission, pv.Storage.Dir), filepath.Join(tmp, pv.Storage.Dir), nil); err != nil {
				return fmt.Errorf("provision: copiando a persistencia: %w", err)
			}
			out.StorageCopied = true
		}
		if err := os.Rename(tmp, filepath.Join(mpDst, pv.MissionFolder)); err != nil {
			return fmt.Errorf("provision: promovendo a missao: %w", err)
		}
	}
	if withProfiles && pv.Profiles.Found {
		dst := filepath.Join(root, "profiles")
		if err := copyTree(ctx, filepath.Join(ins.srv, "profiles"), dst, profileFilter); err != nil {
			return fmt.Errorf("provision: copiando profiles: %w", err)
		}
		out.ProfilesCopied = true
	}
	return nil
}
