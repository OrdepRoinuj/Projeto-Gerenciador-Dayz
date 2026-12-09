package content

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/xmlpatch"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// Item e uma entrada do catalogo (spec §13.6).
type Item struct {
	Name      string   `json:"name"`
	Source    string   `json:"source"` // mission ou mod
	File      string   `json:"file"`   // caminho na missao ou no mod
	ModID     string   `json:"mod_id,omitempty"`
	ModName   string   `json:"mod_name,omitempty"`
	Category  string   `json:"category,omitempty"`
	Usage     []string `json:"usage,omitempty"`
	Value     []string `json:"value,omitempty"`
	Tag       []string `json:"tag,omitempty"`
	Nominal   *int     `json:"nominal,omitempty"`
	Min       *int     `json:"min,omitempty"`
	InMission bool     `json:"in_mission"` // o item ja tem entrada na economia da missao
}

const defaultModTypesCacheMaxEntries = 256

// modTypeSummary guarda apenas os campos leves extraidos em streaming de cada <type> de mod.
type modTypeSummary struct {
	Name     string
	Category string
	Usage    []string
	Value    []string
	Tag      []string
	Nominal  *int
	Min      *int
}

type modTypesCacheEntry struct {
	isTypes bool
	types   []modTypeSummary
}

// modTypesCache armazena o resultado do parse em streaming indexado pelo SHA-256 do XML,
// com teto fixo de entradas (evicao FIFO) para evitar crescimento ilimitado em RAM.
type modTypesCache struct {
	mu      sync.RWMutex
	maxSize int
	entries map[string]modTypesCacheEntry
	order   []string
}

func (c *modTypesCache) limit() int {
	if c.maxSize > 0 {
		return c.maxSize
	}
	return defaultModTypesCacheMaxEntries
}

func (c *modTypesCache) get(sum string) (modTypesCacheEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e, ok := c.entries[sum]
	return e, ok
}

func (c *modTypesCache) set(sum string, entry modTypesCacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]modTypesCacheEntry{}
	}
	if _, exists := c.entries[sum]; exists {
		c.entries[sum] = entry
		return
	}
	lim := c.limit()
	for len(c.entries) >= lim && len(c.order) > 0 {
		evict := c.order[0]
		c.order[0] = ""
		c.order = c.order[1:]
		delete(c.entries, evict)
	}
	if cap(c.order) > 2*lim && len(c.order) <= lim {
		c.order = append(make([]string, 0, lim), c.order...)
	}
	c.entries[sum] = entry
	c.order = append(c.order, sum)
}

type flightCall[T any] struct {
	wg  sync.WaitGroup
	val T
	err error
}

// flightGroup deduplica chamadas concorrentes pela mesma chave (equivalente a singleflight).
type flightGroup[T any] struct {
	mu    sync.Mutex
	calls map[string]*flightCall[T]
}

func (g *flightGroup[T]) Do(ctx context.Context, key string, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	g.mu.Lock()
	if g.calls == nil {
		g.calls = map[string]*flightCall[T]{}
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		return c.val, c.err
	}
	c := &flightCall[T]{}
	c.wg.Add(1)
	g.calls[key] = c
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		c.wg.Done()
	}()

	c.val, c.err = fn(context.WithoutCancel(ctx))
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	return c.val, c.err
}

// modTypesFile e um arquivo XML plano de tipos dentro da versao ativa de um mod.
type modTypesFile struct {
	ModID, ModName, ModRoot, Rel, Abs, SHA256 string
	Types                                     []modTypeSummary
}

func attrNameOrUser(attrs []xml.Attr) (string, bool) {
	var userVal string
	hasUser := false
	for _, a := range attrs {
		switch a.Name.Local {
		case "name":
			return a.Value, true
		case "user":
			if !hasUser {
				userVal = a.Value
				hasUser = true
			}
		}
	}
	if hasUser {
		return userVal + " (grupo)", true
	}
	return "", false
}

// parseModTypesStream faz parse em streaming (xml.Decoder) de um *types*.xml de mod sem
// construir DOM em memoria, extraindo apenas os campos necessarios para catalogo e validacao.
func parseModTypesStream(r io.Reader) ([]modTypeSummary, bool, error) {
	dec := xml.NewDecoder(r)
	var (
		out          []modTypeSummary
		depth        int
		sawRoot      bool
		inType       bool
		cur          modTypeSummary
		seenNominal  bool
		seenMin      bool
		captureField string
		textBuf      strings.Builder
	)
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch depth {
			case 0:
				if t.Name.Local != "types" {
					return nil, false, nil
				}
				sawRoot = true
			case 1:
				if t.Name.Local == "type" {
					inType = true
					cur = modTypeSummary{}
					seenNominal, seenMin = false, false
					for _, a := range t.Attr {
						if a.Name.Local == "name" {
							cur.Name = a.Value
							break
						}
					}
				}
			case 2:
				if inType {
					switch t.Name.Local {
					case "category":
						if cur.Category == "" {
							for _, a := range t.Attr {
								if a.Name.Local == "name" {
									cur.Category = a.Value
									break
								}
							}
						}
					case "usage":
						if v, ok := attrNameOrUser(t.Attr); ok {
							cur.Usage = append(cur.Usage, v)
						}
					case "value":
						if v, ok := attrNameOrUser(t.Attr); ok {
							cur.Value = append(cur.Value, v)
						}
					case "tag":
						if v, ok := attrNameOrUser(t.Attr); ok {
							cur.Tag = append(cur.Tag, v)
						}
					case "nominal":
						if !seenNominal {
							captureField = "nominal"
							textBuf.Reset()
						}
					case "min":
						if !seenMin {
							captureField = "min"
							textBuf.Reset()
						}
					}
				}
			}
			depth++
		case xml.CharData:
			if depth == 3 && captureField != "" {
				textBuf.Write(t)
			}
		case xml.EndElement:
			if depth == 3 && captureField != "" {
				raw := strings.TrimSpace(textBuf.String())
				switch captureField {
				case "nominal":
					seenNominal = true
					if v, convErr := strconv.Atoi(raw); convErr == nil {
						cur.Nominal = &v
					}
				case "min":
					seenMin = true
					if v, convErr := strconv.Atoi(raw); convErr == nil {
						cur.Min = &v
					}
				}
				captureField = ""
				textBuf.Reset()
			}
			if depth == 2 && inType {
				if cur.Name != "" {
					out = append(out, cur)
				}
				inType = false
			}
			depth--
		}
	}
	if !sawRoot {
		return nil, false, nil
	}
	return out, true, nil
}

func (s *Service) readModTypesFile(root *os.Root, rel string) (modTypesCacheEntry, string, error) {
	f, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return modTypesCacheEntry{}, "", err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return modTypesCacheEntry{}, "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if cached, ok := s.modTypesCache.get(sum); ok {
		return cached, sum, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return modTypesCacheEntry{}, "", err
	}
	if s.onModXMLParse != nil {
		s.onModXMLParse(rel)
	}
	h2 := sha256.New()
	br := bufio.NewReaderSize(io.TeeReader(f, h2), 32*1024)
	if bom, err := br.Peek(3); err == nil && len(bom) == 3 && bom[0] == 0xEF && bom[1] == 0xBB && bom[2] == 0xBF {
		_, _ = br.Discard(3)
	}
	types, isTypes, err := parseModTypesStream(br)
	if err != nil {
		return modTypesCacheEntry{}, "", err
	}
	entry := modTypesCacheEntry{isTypes: isTypes, types: types}
	cacheKey := sum
	if isTypes {
		cacheKey = hex.EncodeToString(h2.Sum(nil))
	}
	s.modTypesCache.set(cacheKey, entry)
	return entry, cacheKey, nil
}

// modTypesFiles procura *types*.xml (raiz <types>) nas versoes ativas dos mods da instancia
// usando parser em streaming, cache SHA-256 e singleflight por instancia. Nao desempacota .pbo
// nem desbinariza config.bin (spec §13.6).
func (s *Service) modTypesFiles(ctx context.Context, inst dbq.Instance) ([]modTypesFile, error) {
	return s.modFilesFlight.Do(ctx, inst.ID, func(fctx context.Context) ([]modTypesFile, error) {
		mods, err := s.Store.R.ListInstanceMods(fctx, inst.ID)
		if err != nil {
			return nil, err
		}
		var out []modTypesFile
		for _, m := range mods {
			if m.Enabled != 1 || m.ActiveVersion == nil {
				continue
			}
			mv, err := s.Store.R.GetModVersion(fctx, dbq.GetModVersionParams{WorkshopID: m.WorkshopID, Version: *m.ActiveVersion})
			if err != nil {
				continue
			}
			// os.Root: a leitura fica presa a pasta da versao do mod, sem seguir links para fora
			root, err := os.OpenRoot(mv.Path)
			if err != nil {
				continue
			}
			_ = iofs.WalkDir(root.FS(), ".", func(p string, d iofs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				name := strings.ToLower(d.Name())
				if !strings.HasSuffix(name, ".xml") || !strings.Contains(name, "type") || strings.Contains(name, "spawnable") {
					return nil
				}
				if info, err := d.Info(); err != nil || info.Size() > int64(s.Cfg.ContentMaxFileMB)<<20 {
					return nil
				}
				entry, sum, err := s.readModTypesFile(root, p)
				if err != nil || !entry.isTypes {
					return nil
				}
				out = append(out, modTypesFile{
					ModID:   m.WorkshopID,
					ModName: m.Name,
					ModRoot: mv.Path,
					Rel:     p,
					Abs:     filepath.Join(mv.Path, filepath.FromSlash(p)),
					SHA256:  sum,
					Types:   entry.types,
				})
				return nil
			})
			_ = root.Close()
		}
		return out, nil
	})
}

func itemOfSummary(t modTypeSummary) Item {
	it := Item{
		Name:     t.Name,
		Category: t.Category,
	}
	if len(t.Usage) > 0 {
		it.Usage = append([]string(nil), t.Usage...)
	}
	if len(t.Value) > 0 {
		it.Value = append([]string(nil), t.Value...)
	}
	if len(t.Tag) > 0 {
		it.Tag = append([]string(nil), t.Tag...)
	}
	if t.Nominal != nil {
		v := *t.Nominal
		it.Nominal = &v
	}
	if t.Min != nil {
		v := *t.Min
		it.Min = &v
	}
	return it
}

func itemOf(t *xmlpatch.Node) Item {
	name, _ := t.Attr("name")
	it := Item{Name: name}
	if c := t.Child("category"); c != nil {
		it.Category, _ = c.Attr("name")
	}
	for _, spec := range []struct {
		elem string
		into *[]string
	}{{"usage", &it.Usage}, {"value", &it.Value}, {"tag", &it.Tag}} {
		for _, n := range t.ChildrenNamed(spec.elem) {
			if v, ok := n.Attr("name"); ok {
				*spec.into = append(*spec.into, v)
			} else if v, ok := n.Attr("user"); ok {
				*spec.into = append(*spec.into, v+" (grupo)")
			}
		}
	}
	num := func(n string) *int {
		if c := t.Child(n); c != nil {
			if v, err := strconv.Atoi(c.Text()); err == nil {
				return &v
			}
		}
		return nil
	}
	it.Nominal, it.Min = num("nominal"), num("min")
	return it
}

// Catalog lista os itens dos arquivos de tipos da missao (com o rascunho) e dos mods ativos.
// A construcao base por instancia e deduplicada via singleflight para evitar picos concorrentes.
func (s *Service) Catalog(ctx context.Context, id, q string) ([]Item, error) {
	base, err := s.catalogFlight.Do(ctx, id, func(fctx context.Context) ([]Item, error) {
		return s.buildCatalogBase(fctx, id)
	})
	if err != nil {
		return nil, err
	}
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		out := make([]Item, len(base))
		copy(out, base)
		return out, nil
	}
	filtered := make([]Item, 0)
	for _, it := range base {
		hay := strings.ToLower(strings.Join(append([]string{it.Name, it.Category, it.ModName}, append(append(append([]string(nil), it.Usage...), it.Value...), it.Tag...)...), " "))
		if strings.Contains(hay, q) {
			filtered = append(filtered, it)
		}
	}
	return filtered, nil
}

func (s *Service) buildCatalogBase(ctx context.Context, id string) ([]Item, error) {
	if s.onCatalogBuild != nil {
		s.onCatalogBuild(id)
	}
	inst, err := s.instance(ctx, id)
	if err != nil {
		return nil, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return nil, err
	}
	var out []Item
	inMission := map[string]bool{}
	chain := fs.resolveCE()
	for _, rt := range chain.Types {
		if rt.node == nil {
			continue
		}
		it := itemOf(rt.node)
		if it.Name == "" {
			continue
		}
		inMission[strings.ToLower(it.Name)] = true
		it.Source, it.File, it.InMission = "mission", rt.File, true
		out = append(out, it)
	}
	mfs, err := s.modTypesFiles(ctx, inst)
	if err != nil {
		return nil, err
	}
	for _, mf := range mfs {
		for _, t := range mf.Types {
			it := itemOfSummary(t)
			if it.Name == "" {
				continue
			}
			it.Source, it.File, it.ModID, it.ModName = "mod", mf.Rel, mf.ModID, mf.ModName
			it.InMission = inMission[strings.ToLower(it.Name)]
			out = append(out, it)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// modTypesGroup agrupa todos os arquivos *types*.xml de um mesmo mod ativo para consolidacao em 1 XML.
type modTypesGroup struct {
	ModID   string
	ModName string
	Files   []modTypesFile
}

// groupModTypesFiles agrupa arquivos de tipos por mod mantendo ordem deterministica.
func groupModTypesFiles(mfs []modTypesFile) []modTypesGroup {
	byMod := map[string]*modTypesGroup{}
	var order []string
	for _, mf := range mfs {
		g, ok := byMod[mf.ModID]
		if !ok {
			g = &modTypesGroup{ModID: mf.ModID, ModName: mf.ModName}
			byMod[mf.ModID] = g
			order = append(order, mf.ModID)
		} else if g.ModName == "" && mf.ModName != "" {
			g.ModName = mf.ModName
		}
		g.Files = append(g.Files, mf)
	}
	out := make([]modTypesGroup, 0, len(order))
	for _, mid := range order {
		out = append(out, *byMod[mid])
	}
	return out
}

// sanitizeModStem gera um nome de arquivo limpo para Windows a partir do nome original do mod,
// sem prefixo de Workshop ID e sem sufixo "_types".
func sanitizeModStem(modName, fallbackID string) string {
	raw := strings.TrimSpace(modName)
	raw = strings.TrimLeft(raw, "@")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = strings.TrimSpace(fallbackID)
	}
	lowerRaw := strings.ToLower(raw)
	lowerRaw = strings.TrimSuffix(lowerRaw, ".xml")
	for _, suf := range []string{"_types", "-types", " types"} {
		if strings.HasSuffix(lowerRaw, suf) && len(lowerRaw) > len(suf) {
			lowerRaw = strings.TrimSpace(lowerRaw[:len(lowerRaw)-len(suf)])
			break
		}
	}
	var b strings.Builder
	prevUnder := false
	for _, r := range lowerRaw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevUnder = false
		case r == '-' || r == '_':
			if !prevUnder && b.Len() > 0 {
				b.WriteRune('_')
				prevUnder = true
			}
		default:
			if !prevUnder && b.Len() > 0 {
				b.WriteRune('_')
				prevUnder = true
			}
		}
	}
	stem := strings.Trim(b.String(), "_.- ")
	if stem == "" {
		stem = "mod"
	}
	if reserved.MatchString(stem) {
		stem += "_mod"
	}
	return stem
}

// resolveModFileName escolhe um nome .xml limpo e unico na pasta CE (resolvendo colisoes
// case-insensitive de forma deterministica com sufixo _2, _3, ...).
func resolveModFileName(folder, modName, modID string, used map[string]bool) string {
	stem := sanitizeModStem(modName, modID)
	for n := 1; ; n++ {
		cand := stem + ".xml"
		if n > 1 {
			cand = fmt.Sprintf("%s_%d.xml", stem, n)
		}
		k := strings.ToLower(ceJoinPath(folder, cand))
		if !used[k] {
			used[k] = true
			return cand
		}
	}
}

type ceModCandidate struct {
	path  string
	doc   *xmlpatch.Doc
	types map[string]bool
}

func (fs *fileSet) registeredCETypeTargets() (baseNames map[string]bool, targets []ceModCandidate) {
	baseKey := fs.key(baseTypes)
	baseNames = map[string]bool{}
	if bd := fs.doc(baseTypes); bd != nil && bd.Root != nil {
		for _, t := range bd.Root.ChildrenNamed("type") {
			if n, _ := t.Attr("name"); n != "" {
				baseNames[strings.ToLower(n)] = true
			}
		}
	}
	seenCE := map[string]bool{}
	for _, r := range fs.registered() {
		if lower(strings.TrimSpace(fileType(r.Node))) != "types" {
			continue
		}
		k := fs.key(r.Path)
		if k == baseKey || seenCE[k] {
			continue
		}
		seenCE[k] = true
		d := fs.doc(k)
		if d == nil || d.Root == nil || d.Root.Name != "types" {
			continue
		}
		tset := map[string]bool{}
		for _, t := range d.Root.ChildrenNamed("type") {
			if n, _ := t.Attr("name"); n != "" {
				tset[strings.ToLower(n)] = true
			}
		}
		targets = append(targets, ceModCandidate{path: k, doc: d, types: tset})
	}
	return baseNames, targets
}

// findRegisteredModGroupTarget procura um arquivo <file type="types"> ja declarado em
// cfgeconomycore.xml que corresponda ao mod (por nome limpo, nome legado, caminho ou sobreposicao de itens).
func findRegisteredModGroupTarget(fs *fileSet, mg modTypesGroup, baseNames map[string]bool, ceTargets []ceModCandidate) *ceModCandidate {
	if len(ceTargets) == 0 {
		return nil
	}
	cleanName := sanitizeModStem(mg.ModName, mg.ModID) + ".xml"
	cleanPath := fs.key(path.Join("custom", cleanName))
	for i := range ceTargets {
		if ceTargets[i].path == cleanPath || strings.ToLower(path.Base(ceTargets[i].path)) == cleanName {
			return &ceTargets[i]
		}
	}
	for _, mf := range mg.Files {
		impName := importName(mf)
		impPath := fs.key(path.Join("custom", impName))
		relPath := fs.key(mf.Rel)
		modBase := strings.ToLower(path.Base(mf.Rel))
		for i := range ceTargets {
			if ceTargets[i].path == impPath || strings.ToLower(path.Base(ceTargets[i].path)) == impName {
				return &ceTargets[i]
			}
		}
		for i := range ceTargets {
			if ceTargets[i].path == relPath {
				return &ceTargets[i]
			}
		}
		if modBase != "types.xml" {
			for i := range ceTargets {
				if strings.ToLower(path.Base(ceTargets[i].path)) == modBase {
					return &ceTargets[i]
				}
			}
		} else if mg.ModID != "" {
			mid := strings.ToLower(mg.ModID)
			for i := range ceTargets {
				if strings.Contains(strings.ToLower(ceTargets[i].path), mid) {
					return &ceTargets[i]
				}
			}
		}
	}
	var best *ceModCandidate
	bestOverlap := 0
	for i := range ceTargets {
		overlap := 0
		seen := map[string]bool{}
		for _, mf := range mg.Files {
			for _, t := range mf.Types {
				n := t.Name
				if n == "" {
					continue
				}
				ln := strings.ToLower(n)
				if seen[ln] || baseNames[ln] {
					continue
				}
				seen[ln] = true
				if ceTargets[i].types[ln] {
					overlap++
				}
			}
		}
		if overlap > bestOverlap {
			bestOverlap = overlap
			best = &ceTargets[i]
		}
	}
	return best
}

func (fs *fileSet) usedCEPaths(folder string) map[string]bool {
	used := map[string]bool{}
	for _, r := range fs.registered() {
		used[strings.ToLower(fs.key(r.Path))] = true
	}
	for k, d := range fs.draft {
		if d.NewContent != nil {
			used[strings.ToLower(k)] = true
		}
	}
	if dir, err := Resolve(fs.mission, folder); err == nil {
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if !e.IsDir() {
					used[strings.ToLower(ceJoinPath(folder, e.Name()))] = true
				}
			}
		}
	}
	return used
}

// buildConsolidatedTypesXML monta um unico documento <types> limpo a partir dos fragmentos de <type>.
func buildConsolidatedTypesXML(frags []string) []byte {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n")
	b.WriteString("<types>\n")
	for _, frag := range frags {
		b.WriteString(indentFragment(frag, "    ", "\n"))
		b.WriteString("\n")
	}
	b.WriteString("</types>\n")
	return []byte(b.String())
}

type modMissingItem struct {
	name string
}

func modGroupPath(mg modTypesGroup) string {
	if len(mg.Files) == 1 {
		return "@" + mg.ModID + "/" + mg.Files[0].Rel
	}
	return "@" + mg.ModID
}

// collectModGroupItems percorre os *types*.xml de um mod mantendo ordem deterministica,
// devolvendo o total de classnames unicos e os itens ausentes na economia da missao.
func collectModGroupItems(mg modTypesGroup, inMission map[string]bool) (total int, missing []modMissingItem) {
	seenAll := map[string]bool{}
	for _, mf := range mg.Files {
		for _, t := range mf.Types {
			n := strings.TrimSpace(t.Name)
			if n == "" {
				continue
			}
			ln := strings.ToLower(n)
			if seenAll[ln] {
				continue
			}
			seenAll[ln] = true
			if !inMission[ln] {
				missing = append(missing, modMissingItem{name: n})
			}
		}
	}
	return len(seenAll), missing
}

// extractModTypeFragments le sob demanda os blocos <type> brutos (via xmlpatch) apenas quando o
// usuario aciona importacao ou autofix de consolidacao de mod, evitando manter DOMs em memoria.
func extractModTypeFragments(files []modTypesFile, wantedNames []string) ([]string, error) {
	want := make(map[string]bool, len(wantedNames))
	for _, n := range wantedNames {
		if ln := strings.ToLower(strings.TrimSpace(n)); ln != "" {
			want[ln] = true
		}
	}
	if len(want) == 0 {
		return nil, nil
	}
	fragsByKey := make(map[string]string, len(want))
	for _, mf := range files {
		needed := false
		for _, t := range mf.Types {
			ln := strings.ToLower(strings.TrimSpace(t.Name))
			if want[ln] && fragsByKey[ln] == "" {
				needed = true
				break
			}
		}
		if !needed {
			continue
		}
		root, err := os.OpenRoot(mf.ModRoot)
		if err != nil {
			return nil, fmt.Errorf("content: abrindo mod %s: %w", mf.ModID, err)
		}
		b, readErr := iofs.ReadFile(root.FS(), mf.Rel)
		_ = root.Close()
		if readErr != nil {
			return nil, fmt.Errorf("content: lendo %s do mod %s: %w", mf.Rel, mf.ModID, readErr)
		}
		doc, parseErr := xmlpatch.Parse(b)
		if parseErr != nil || doc.Root == nil || doc.Root.Name != "types" {
			continue
		}
		for _, t := range doc.Root.ChildrenNamed("type") {
			n, _ := t.Attr("name")
			ln := strings.ToLower(strings.TrimSpace(n))
			if !want[ln] || fragsByKey[ln] != "" {
				continue
			}
			fragsByKey[ln] = dedentTypeBlock(doc, t)
		}
	}
	out := make([]string, 0, len(wantedNames))
	seen := make(map[string]bool, len(wantedNames))
	for _, n := range wantedNames {
		ln := strings.ToLower(strings.TrimSpace(n))
		if ln == "" || seen[ln] {
			continue
		}
		seen[ln] = true
		if frag, ok := fragsByKey[ln]; ok {
			out = append(out, frag)
		}
	}
	return out, nil
}

// checkModItems: itens de mods ativos sem nenhuma entrada na economia (spec §13.5).
// Consolida todos os arquivos *types*.xml de um mesmo mod em 1 unico arquivo XML:
//   - Quando o XML alvo do mod ja esta declarado em cfgeconomycore.xml, propoe inserir cada <type>
//     ausente com valores padrao seguros diretamente nesse XML via xmlpatch.
//   - Quando ainda nao esta declarado, propoe importar todos os itens ausentes do mod em um unico
//     arquivo com nome limpo (sem Workshop ID nem "_types") e registrar em cfgeconomycore.xml.
func (s *Service) checkModItems(ctx context.Context, fs *fileSet, inMission map[string]bool, addFix fixAdder) error {
	mfs, err := s.modTypesFiles(ctx, fs.inst)
	if err != nil {
		return err
	}
	if len(mfs) == 0 {
		return nil
	}

	baseNames, ceTargets := fs.registeredCETypeTargets()
	usedPaths := fs.usedCEPaths("custom")
	emittedInsert := map[string]bool{}

	for _, mg := range groupModTypesFiles(mfs) {
		_, missing := collectModGroupItems(mg, inMission)
		if len(missing) == 0 {
			continue
		}
		label := mg.ModName
		if label == "" {
			label = "@" + mg.ModID
		}
		if reg := findRegisteredModGroupTarget(fs, mg, baseNames, ceTargets); reg != nil {
			targetFile := reg.path
			targetDoc := reg.doc
			for _, item := range missing {
				ik := targetFile + "|" + strings.ToLower(item.name)
				if emittedInsert[ik] {
					continue
				}
				emittedInsert[ik] = true
				p := Problem{
					Rule:     RuleModNoEconomy,
					Path:     targetFile,
					Severity: "warning",
					ItemKey:  item.name,
					Message:  fmt.Sprintf("item %q do mod %s ausente em %s", item.name, label, targetFile),
					Target:   typeTarget(targetFile, item.name, 0),
				}
				nameCopy := item.name
				addFix(&p, Fix{
					ID:          fmt.Sprintf("%s:insert:%s:%s", RuleModNoEconomy, targetFile, strings.ToLower(nameCopy)),
					Description: fmt.Sprintf("inserir <type name=%q> com valores padrao seguros em %s", nameCopy, targetFile),
					FixGroup:    fmt.Sprintf("%s:insert:%s", RuleModNoEconomy, targetFile),
				}, func(b *fixBatch) error {
					return b.appendChild(targetFile, targetDoc.Root, safeModTypeXML(nameCopy))
				})
				fs.add(p)
			}
			continue
		}

		names := make([]string, 0, len(missing))
		for _, it := range missing {
			names = append(names, it.name)
		}
		sample := names
		if len(sample) > 5 {
			sample = sample[:5]
		}
		fileName := resolveModFileName("custom", mg.ModName, mg.ModID, usedPaths)
		target := path.Join("custom", fileName)
		modPath := modGroupPath(mg)
		mgFiles := append([]modTypesFile(nil), mg.Files...)
		p := Problem{
			Rule:     RuleModNoEconomy,
			Path:     modPath,
			Severity: "warning",
			ItemKey:  mg.ModID,
			Message:  fmt.Sprintf("%d item(ns) do mod %s sem entrada na economia (ex.: %s)", len(missing), label, strings.Join(sample, ", ")),
			Target:   &ProblemTarget{Screen: "economy-core", Label: "Economy Core", Params: map[string]string{"section": "ce"}},
		}
		addFix(&p, Fix{
			ID:          RuleModNoEconomy + ":" + mg.ModID,
			Description: fmt.Sprintf("consolidar %d item(ns) do mod %s em %s e registrar", len(missing), label, target),
			FixGroup:    RuleModNoEconomy + ":import",
		}, func(b *fixBatch) error {
			if b.fs.exists(target) {
				return cli.Codef(cli.ExitConflict, "content: %s ja existe na missao", target)
			}
			frags, err := extractModTypeFragments(mgFiles, names)
			if err != nil {
				return err
			}
			b.created[b.fs.key(target)] = buildConsolidatedTypesXML(frags)
			return b.register(target, "types")
		})
		fs.add(p)
	}
	return nil
}

func safeModTypeXML(name string) string {
	return fmt.Sprintf(`<type name="%s">
    <nominal>0</nominal>
    <lifetime>%s</lifetime>
    <restock>0</restock>
    <min>0</min>
    <quantmin>-1</quantmin>
    <quantmax>-1</quantmax>
    <cost>100</cost>
    <flags count_in_cargo="0" count_in_hoarder="0" count_in_map="1" count_in_player="0" crafted="0" deloot="0"/>
</type>`, xmlpatch.EscapeAttr(name, '"'), defaultSafeLifetime)
}

// importName gera o nome do arquivo importado: <id do mod>_<nome do arquivo>.
func importName(mf modTypesFile) string {
	base := strings.ToLower(path.Base(mf.Rel))
	return mf.ModID + "_" + base
}
