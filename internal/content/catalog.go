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

// checkModItems: itens de mods ativos sem nenhuma entrada na economia (spec §13.5). A correcao
// importa o arquivo de tipos do mod para custom/ e o registra em cfgeconomycore.xml (rascunho).
func (s *Service) checkModItems(ctx context.Context, fs *fileSet, inMission map[string]bool, addFix func(*Problem, string, string, fixer)) error {
	mfs, err := s.modTypesFiles(ctx, fs.inst)
	if err != nil {
		return err
	}
	for _, mf := range mfs {
		var missing []string
		for _, t := range mf.Doc.Root.ChildrenNamed("type") {
			if n, _ := t.Attr("name"); n != "" && !inMission[strings.ToLower(n)] {
				missing = append(missing, n)
			}
		}
		if len(missing) == 0 {
			continue
		}
		sample := missing
		if len(sample) > 5 {
			sample = sample[:5]
		}
		label := mf.ModName
		if label == "" {
			label = "@" + mf.ModID
		}
		p := Problem{
			Rule: RuleModNoEconomy, Path: "@" + mf.ModID + "/" + mf.Rel, Severity: "warning",
			Message: fmt.Sprintf("%d item(ns) do mod %s sem entrada na economia (ex.: %s)", len(missing), label, strings.Join(sample, ", ")),
			Target:  &ProblemTarget{Screen: "economy-core", Label: "Economy Core", Params: map[string]string{"section": "ce"}},
		}
		target := path.Join("custom", importName(mf))
		src := mf.Doc.Src
		addFix(&p, RuleModNoEconomy+":"+mf.ModID+":"+strings.ToLower(mf.Rel), "importar "+mf.Rel+" do mod como "+target+" e registrar", func(b *fixBatch) error {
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

// importName gera o nome do arquivo importado: <id do mod>_<nome do arquivo>.
func importName(mf modTypesFile) string {
	base := strings.ToLower(path.Base(mf.Rel))
	return mf.ModID + "_" + base
}
