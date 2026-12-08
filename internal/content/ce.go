package content

import (
	"context"
	"path"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/xmlpatch"
)

const (
	globalsFile  = "db/globals.xml"
	economyFile  = "db/economy.xml"
	messagesFile = "db/messages.xml"
)

// ceBaseFiles define os arquivos base da missao por tipo CE, carregados antes dos <ce>.
var ceBaseFiles = []struct {
	typ  string
	path string
}{
	{"types", baseTypes},
	{"spawnabletypes", spawnableFile},
	{"events", eventsFile},
	{"globals", globalsFile},
	{"economy", economyFile},
	{"messages", messagesFile},
}

// CEFile descreve um arquivo da cadeia de Central Economy (base em db/ ou declarado em <ce>).
type CEFile struct {
	Path   string `json:"path"`
	Type   string `json:"type"`             // types, spawnabletypes, events, globals, economy, messages, ...
	Source string `json:"source"`           // "base" ou "ce"
	Folder string `json:"folder,omitempty"` // atributo folder do <ce> (vazio para base)
	Exists bool   `json:"exists"`           // existe em disco ou no rascunho
}

// ResolvedType e a definicao efetiva de um <type> apos resolver toda a cadeia CE (last-wins).
type ResolvedType struct {
	Name   string  `json:"name"`
	File   string  `json:"file"`   // origem efetiva (arquivo fonte)
	Source string  `json:"source"` // "base" ou "ce"
	Line   int     `json:"line"`
	Row    TypeRow `json:"row"`
	node   *xmlpatch.Node
}

// TypeDuplicate registra uma duplicata de classname dentro do mesmo arquivo de tipos.
type TypeDuplicate struct {
	Name      string `json:"name"`
	File      string `json:"file"`
	FirstLine int    `json:"first_line"`
	Line      int    `json:"line"`
}

// TypeOverride registra uma sobrescrita (last-wins) de um mesmo classname entre arquivos da cadeia CE.
type TypeOverride struct {
	Name         string `json:"name"`
	PreviousFile string `json:"previous_file"`
	PreviousLine int    `json:"previous_line"`
	File         string `json:"file"`
	Line         int    `json:"line"`
}

// CEChain representa a resolucao completa da cadeia de Central Economy (disco + rascunho).
type CEChain struct {
	HasEconomyCore bool                    `json:"has_economy_core"`
	Files          []CEFile                `json:"files"`
	ByType         map[string][]CEFile     `json:"by_type"`
	Types          []ResolvedType          `json:"types"`
	TypesByName    map[string]ResolvedType `json:"-"`
	Duplicates     []TypeDuplicate         `json:"duplicates"`
	Overrides      []TypeOverride          `json:"overrides"`
}

// LookupType busca a definicao efetiva de um classname (case-insensitive).
func (c CEChain) LookupType(name string) (ResolvedType, bool) {
	rt, ok := c.TypesByName[lower(strings.TrimSpace(name))]
	return rt, ok
}

// FilesOfType devolve os arquivos da cadeia CE para um tipo (ex.: "types", "events").
func (c CEChain) FilesOfType(typ string) []CEFile {
	return c.ByType[lower(strings.TrimSpace(typ))]
}

func ceJoinPath(folder, name string) string {
	f := strings.Trim(strings.ReplaceAll(strings.TrimSpace(folder), `\`, "/"), "/")
	if f == "." {
		f = ""
	}
	n := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(name), `\`, "/"), "/")
	if f == "" {
		return path.Clean(n)
	}
	return path.Join(f, n)
}

// resolveCE monta a cadeia completa de Central Economy sobre a visao efetiva (disco + rascunho):
// primeiro os arquivos base em db/ (e cfgspawnabletypes.xml), depois os <ce folder="..."> na
// ordem declarada em cfgeconomycore.xml. Para types, aplica regra last-wins rastreando origem
// efetiva, duplicatas no mesmo arquivo e overrides entre arquivos.
func (fs *fileSet) resolveCE() CEChain {
	chain := CEChain{
		Files:       []CEFile{},
		ByType:      map[string][]CEFile{},
		Types:       []ResolvedType{},
		TypesByName: map[string]ResolvedType{},
		Duplicates:  []TypeDuplicate{},
		Overrides:   []TypeOverride{},
	}
	seenFile := map[string]bool{}
	addFile := func(cf CEFile) {
		dk := cf.Type + "|" + cf.Path
		if seenFile[dk] {
			return
		}
		seenFile[dk] = true
		chain.Files = append(chain.Files, cf)
		chain.ByType[cf.Type] = append(chain.ByType[cf.Type], cf)
	}

	// 1. Arquivos base da missao (carregados antes dos <ce>)
	for _, b := range ceBaseFiles {
		k := fs.key(b.path)
		if !fs.exists(k) {
			continue
		}
		addFile(CEFile{Path: k, Type: b.typ, Source: "base", Exists: true})
	}

	// 2. Arquivos declarados em cfgeconomycore.xml na ordem de declaracao
	if d := fs.doc(economyCore); d != nil && d.Root != nil {
		chain.HasEconomyCore = true
		for _, ce := range d.Root.ChildrenNamed("ce") {
			folder, _ := ce.Attr("folder")
			for _, f := range ce.ChildrenNamed("file") {
				name, _ := f.Attr("name")
				if strings.TrimSpace(name) == "" {
					continue
				}
				typ := lower(strings.TrimSpace(fileType(f)))
				k := fs.key(ceJoinPath(folder, name))
				addFile(CEFile{
					Path:   k,
					Type:   typ,
					Source: "ce",
					Folder: folder,
					Exists: fs.exists(k),
				})
			}
		}
	}

	// 3. Resolucao efetiva de <type> (last-wins), duplicatas no mesmo arquivo e overrides entre arquivos
	var order []string
	for _, cf := range chain.ByType["types"] {
		d := fs.doc(cf.Path)
		if d == nil || d.Root == nil {
			continue
		}
		seenInFile := map[string]int{}
		for _, t := range d.Root.ChildrenNamed("type") {
			name, _ := t.Attr("name")
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			lk := lower(name)
			line := t.Line()
			if firstLine, dup := seenInFile[lk]; dup {
				chain.Duplicates = append(chain.Duplicates, TypeDuplicate{
					Name:      name,
					File:      cf.Path,
					FirstLine: firstLine,
					Line:      line,
				})
				continue
			}
			seenInFile[lk] = line
			if prev, existed := chain.TypesByName[lk]; existed {
				chain.Overrides = append(chain.Overrides, TypeOverride{
					Name:         name,
					PreviousFile: prev.File,
					PreviousLine: prev.Line,
					File:         cf.Path,
					Line:         line,
				})
			} else {
				order = append(order, lk)
			}
			chain.TypesByName[lk] = ResolvedType{
				Name:   name,
				File:   cf.Path,
				Source: cf.Source,
				Line:   line,
				Row:    rowOf(cf.Path, t),
				node:   t,
			}
		}
	}

	chain.Types = make([]ResolvedType, 0, len(order))
	for _, lk := range order {
		chain.Types = append(chain.Types, chain.TypesByName[lk])
	}
	return chain
}

// ceFiles devolve os caminhos (base + <ce>) de um tipo CE na ordem efetiva, sem duplicar caminhos.
func (fs *fileSet) ceFiles(typ string) []string {
	typ = lower(strings.TrimSpace(typ))
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		k := fs.key(p)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, k)
	}
	for _, b := range ceBaseFiles {
		if b.typ == typ {
			if typ == "types" || fs.exists(b.path) {
				add(b.path)
			}
		}
	}
	for _, r := range fs.registered() {
		if lower(strings.TrimSpace(fileType(r.Node))) == typ {
			add(r.Path)
		}
	}
	return out
}

// ResolveCE resolve a cadeia completa de Central Economy da instancia (disco com rascunho por cima).
func (s *Service) ResolveCE(ctx context.Context, id string) (CEChain, error) {
	inst, err := s.instance(ctx, id)
	if err != nil {
		return CEChain{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return CEChain{}, err
	}
	return fs.resolveCE(), nil
}
