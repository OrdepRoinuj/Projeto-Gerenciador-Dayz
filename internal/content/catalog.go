package content

import (
	"context"
	"fmt"
	iofs "io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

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

// modTypesFile e um arquivo XML plano de tipos dentro da versao ativa de um mod.
type modTypesFile struct {
	ModID, ModName, Rel, Abs string
	Doc                      *xmlpatch.Doc
}

// modTypesFiles procura *types*.xml (raiz <types>) nas versoes ativas dos mods da instancia. Nao
// desempacota .pbo nem desbinariza config.bin (spec §13.6).
func (s *Service) modTypesFiles(ctx context.Context, inst dbq.Instance) ([]modTypesFile, error) {
	mods, err := s.Store.R.ListInstanceMods(ctx, inst.ID)
	if err != nil {
		return nil, err
	}
	var out []modTypesFile
	for _, m := range mods {
		if m.Enabled != 1 || m.ActiveVersion == nil {
			continue
		}
		mv, err := s.Store.R.GetModVersion(ctx, dbq.GetModVersionParams{WorkshopID: m.WorkshopID, Version: *m.ActiveVersion})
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
			b, err := iofs.ReadFile(root.FS(), p)
			if err != nil {
				return nil
			}
			doc, err := xmlpatch.Parse(b)
			if err != nil || doc.Root == nil || doc.Root.Name != "types" {
				return nil
			}
			out = append(out, modTypesFile{ModID: m.WorkshopID, ModName: m.Name, Rel: p, Abs: filepath.Join(mv.Path, filepath.FromSlash(p)), Doc: doc})
			return nil
		})
		_ = root.Close()
	}
	return out, nil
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
func (s *Service) Catalog(ctx context.Context, id, q string) ([]Item, error) {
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
		for _, t := range mf.Doc.Root.ChildrenNamed("type") {
			it := itemOf(t)
			if it.Name == "" {
				continue
			}
			it.Source, it.File, it.ModID, it.ModName = "mod", mf.Rel, mf.ModID, mf.ModName
			it.InMission = inMission[strings.ToLower(it.Name)]
			out = append(out, it)
		}
	}
	if q = strings.ToLower(strings.TrimSpace(q)); q != "" {
		filtered := out[:0]
		for _, it := range out {
			hay := strings.ToLower(strings.Join(append([]string{it.Name, it.Category, it.ModName}, append(append(it.Usage, it.Value...), it.Tag...)...), " "))
			if strings.Contains(hay, q) {
				filtered = append(filtered, it)
			}
		}
		out = filtered
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// checkModItems: itens de mods ativos sem nenhuma entrada na economia (spec §13.5).
// Quando o XML alvo do mod ja esta declarado na configuracao da economia/missao, propoe inserir
// cada <type name="..."> ausente com valores seguros padrao diretamente nesse XML via xmlpatch.
// Quando o arquivo ainda nao esta declarado, mantem a sugestao de importar e registrar em cfgeconomycore.xml.
func (s *Service) checkModItems(ctx context.Context, fs *fileSet, inMission map[string]bool, addFix fixAdder) error {
	mfs, err := s.modTypesFiles(ctx, fs.inst)
	if err != nil {
		return err
	}
	if len(mfs) == 0 {
		return nil
	}

	type ceCandidate struct {
		path  string
		doc   *xmlpatch.Doc
		types map[string]bool
	}
	baseKey := fs.key(baseTypes)
	baseNames := map[string]bool{}
	if bd := fs.doc(baseTypes); bd != nil && bd.Root != nil {
		for _, t := range bd.Root.ChildrenNamed("type") {
			if n, _ := t.Attr("name"); n != "" {
				baseNames[strings.ToLower(n)] = true
			}
		}
	}
	var ceTargets []ceCandidate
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
		ceTargets = append(ceTargets, ceCandidate{path: k, doc: d, types: tset})
	}

	findRegisteredTarget := func(mf modTypesFile) *ceCandidate {
		if len(ceTargets) == 0 {
			return nil
		}
		impName := importName(mf)
		impPath := fs.key(path.Join("custom", impName))
		relPath := fs.key(mf.Rel)
		modBase := strings.ToLower(path.Base(mf.Rel))

		for i := range ceTargets {
			if ceTargets[i].path == impPath {
				return &ceTargets[i]
			}
		}
		for i := range ceTargets {
			if strings.ToLower(path.Base(ceTargets[i].path)) == impName {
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
		} else if mf.ModID != "" {
			mid := strings.ToLower(mf.ModID)
			for i := range ceTargets {
				if strings.Contains(strings.ToLower(ceTargets[i].path), mid) {
					return &ceTargets[i]
				}
			}
		}
		var best *ceCandidate
		bestOverlap := 0
		for i := range ceTargets {
			overlap := 0
			for _, t := range mf.Doc.Root.ChildrenNamed("type") {
				n, _ := t.Attr("name")
				if n == "" {
					continue
				}
				ln := strings.ToLower(n)
				if baseNames[ln] {
					continue
				}
				if ceTargets[i].types[ln] {
					overlap++
				}
			}
			if overlap > bestOverlap {
				bestOverlap = overlap
				best = &ceTargets[i]
			}
		}
		return best
	}

	emittedInsert := map[string]bool{}
	for _, mf := range mfs {
		var missing []string
		seenMissing := map[string]bool{}
		for _, t := range mf.Doc.Root.ChildrenNamed("type") {
			n, _ := t.Attr("name")
			if n == "" {
				continue
			}
			ln := strings.ToLower(n)
			if inMission[ln] || seenMissing[ln] {
				continue
			}
			seenMissing[ln] = true
			missing = append(missing, n)
		}
		if len(missing) == 0 {
			continue
		}
		label := mf.ModName
		if label == "" {
			label = "@" + mf.ModID
		}
		if reg := findRegisteredTarget(mf); reg != nil {
			targetFile := reg.path
			targetDoc := reg.doc
			for _, itemName := range missing {
				ik := targetFile + "|" + strings.ToLower(itemName)
				if emittedInsert[ik] {
					continue
				}
				emittedInsert[ik] = true
				p := Problem{
					Rule:     RuleModNoEconomy,
					Path:     targetFile,
					Severity: "warning",
					ItemKey:  itemName,
					Message:  fmt.Sprintf("item %q do mod %s ausente em %s", itemName, label, targetFile),
					Target:   typeTarget(targetFile, itemName, 0),
				}
				nameCopy := itemName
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

		sample := missing
		if len(sample) > 5 {
			sample = sample[:5]
		}
		p := Problem{
			Rule:     RuleModNoEconomy,
			Path:     "@" + mf.ModID + "/" + mf.Rel,
			Severity: "warning",
			ItemKey:  mf.ModID + ":" + strings.ToLower(mf.Rel),
			Message:  fmt.Sprintf("%d item(ns) do mod %s sem entrada na economia (ex.: %s)", len(missing), label, strings.Join(sample, ", ")),
			Target:   &ProblemTarget{Screen: "economy-core", Label: "Economy Core", Params: map[string]string{"section": "ce"}},
		}
		target := path.Join("custom", importName(mf))
		src := mf.Doc.Src
		addFix(&p, Fix{
			ID:          RuleModNoEconomy + ":" + mf.ModID + ":" + strings.ToLower(mf.Rel),
			Description: "importar " + mf.Rel + " do mod como " + target + " e registrar",
			FixGroup:    RuleModNoEconomy + ":import",
		}, func(b *fixBatch) error {
			if b.fs.exists(target) {
				return cli.Codef(cli.ExitConflict, "content: %s ja existe na missao", target)
			}
			b.created[b.fs.key(target)] = src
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
