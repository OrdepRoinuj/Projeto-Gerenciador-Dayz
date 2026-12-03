package content

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
)

const (
	mapGroupProtoFile = "mapgroupproto.xml"
	mapGroupPosFile   = "mapgrouppos.xml"
)

// Status de saude de um item no relatorio de Saude da Economia (spec §13.8 / CR-002).
const (
	HealthStatusOK               = "ok"
	HealthStatusDead             = "dead"
	HealthStatusOverloaded       = "overloaded"
	HealthStatusDynamicEvent     = "dynamic_event"
	HealthStatusAttachmentPreset = "attachment_preset"
	HealthStatusCrafted          = "crafted"
	HealthStatusInactive         = "inactive"
)

// Fontes de cobertura de um item.
const (
	SourceMapSpawn         = "map_spawn"
	SourceDynamicEvent     = "dynamic_event"
	SourceAttachmentPreset = "attachment_preset"
	SourceCrafted          = "crafted"
	SourceInactive         = "inactive"
)

// Faixas de raridade efetiva.
const (
	RarityVeryRare = "muito_raro"
	RarityRare     = "raro"
	RarityUncommon = "incomum"
	RarityCommon   = "comum"
	RarityAbundant = "abundante"
	RarityNoSpawn  = "sem_spawn"
)

// EconomyHealthItem descreve o diagnostico de balanceamento de um <type> efetivo da missao.
type EconomyHealthItem struct {
	Name           string   `json:"name"`
	SourceFile     string   `json:"source_file"`
	Category       string   `json:"category,omitempty"`
	Nominal        int      `json:"nominal"`
	Min            int      `json:"min"`
	Lifetime       int      `json:"lifetime"`
	Restock        int      `json:"restock"`
	Cost           int      `json:"cost"`
	Crafted        bool     `json:"crafted"`
	Deloot         bool     `json:"deloot"`
	EligibleGroups int      `json:"eligible_groups"`
	EligiblePoints int      `json:"eligible_points"`
	LoadRatio      float64  `json:"load_ratio"`
	Deficit        int      `json:"deficit"`
	Status         string   `json:"status"`
	Sources        []string `json:"sources"`
	RarityScore    float64  `json:"rarity_score"`
	Rarity         string   `json:"rarity"`
	Usage          []string `json:"usage,omitempty"`
	Value          []string `json:"value,omitempty"`
	Tag            []string `json:"tag,omitempty"`
}

// EconomyHealthSummary agrega os totais do relatorio de Saude da Economia.
type EconomyHealthSummary struct {
	TotalTypes       int            `json:"total_types"`
	ActiveTypes      int            `json:"active_types"`
	DeadLoot         int            `json:"dead_loot"`
	OverloadedLoot   int            `json:"overloaded_loot"`
	DynamicEvents    int            `json:"dynamic_events"`
	AttachmentPreset int            `json:"attachment_preset"`
	Crafted          int            `json:"crafted"`
	Inactive         int            `json:"inactive"`
	MapGroupsProto   int            `json:"map_groups_proto"`
	MapGroupInsts    int            `json:"map_group_instances"`
	UniquePosGroups  int            `json:"unique_pos_groups"`
	BySource         map[string]int `json:"by_source"`
	ByRarity         map[string]int `json:"by_rarity"`
}

// EconomyHealthReport e o relatorio somente leitura de Saude da Economia (spec §13.8 / CR-002).
type EconomyHealthReport struct {
	InstanceID string               `json:"instance_id"`
	HasMapData bool                 `json:"has_map_data"`
	Warnings   []string             `json:"warnings"`
	Summary    EconomyHealthSummary `json:"summary"`
	Items      []EconomyHealthItem  `json:"items"`
}

// openStream abre o conteudo efetivo (rascunho ou disco) como io.ReadCloser sem carregar o arquivo
// inteiro do disco em memoria. Essencial para mapgrouppos.xml grande (> 10 MB, T-46).
func (fs *fileSet) openStream(rel string) (io.ReadCloser, bool, error) {
	k := fs.key(rel)
	if d, ok := fs.draft[k]; ok {
		if d.NewContent == nil {
			return nil, false, nil
		}
		return io.NopCloser(bytes.NewReader(d.NewContent)), true, nil
	}
	p, err := diskPath(fs.mission, rel)
	if err != nil {
		return nil, false, err
	}
	f, err := os.Open(p)
	if errors.Is(err, iofs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return f, true, nil
}

// openReaderAt abre o conteudo efetivo (rascunho ou disco) com acesso aleatorio (io.ReaderAt)
// sem carregar arquivos binarios grandes (ex.: areaflags.map de 75-84 MiB) em memoria.
func (fs *fileSet) openReaderAt(rel string) (io.ReaderAt, int64, io.Closer, bool, error) {
	k := fs.key(rel)
	if d, ok := fs.draft[k]; ok {
		if d.NewContent == nil {
			return nil, 0, nil, false, nil
		}
		return bytes.NewReader(d.NewContent), int64(len(d.NewContent)), nil, true, nil
	}
	p, err := diskPath(fs.mission, rel)
	if err != nil {
		return nil, 0, nil, false, err
	}
	f, err := os.Open(p)
	if errors.Is(err, iofs.ErrNotExist) {
		return nil, 0, nil, false, nil
	}
	if err != nil {
		return nil, 0, nil, false, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, nil, false, err
	}
	return f, fi.Size(), f, true, nil
}

type posBucketKey struct {
	name      string
	hasArea   bool
	usageMask uint32
	valueMask uint32
}

type posBucket struct {
	hasArea   bool
	usageMask uint32
	valueMask uint32
	instances int
}

// parsePosXZ extrai X e Z de um atributo pos="x y z" sem alocar slices intermediarios.
func parsePosXZ(raw string) (float64, float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, 0, false
	}
	i := strings.IndexAny(s, " \t\r\n")
	if i <= 0 {
		return 0, 0, false
	}
	xStr := s[:i]
	rest := strings.TrimLeft(s[i+1:], " \t\r\n")
	j := strings.IndexAny(rest, " \t\r\n")
	if j <= 0 {
		return 0, 0, false
	}
	zPart := strings.TrimLeft(rest[j+1:], " \t\r\n")
	if zPart == "" {
		return 0, 0, false
	}
	if k := strings.IndexAny(zPart, " \t\r\n"); k > 0 {
		zPart = zPart[:k]
	}
	x, err1 := strconv.ParseFloat(xStr, 64)
	z, err2 := strconv.ParseFloat(zPart, 64)
	if err1 != nil || err2 != nil || math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(z) || math.IsInf(z, 0) {
		return 0, 0, false
	}
	return x, z, true
}

// streamMapGroupPos le mapgrouppos.xml em streaming (xml.NewDecoder + RawToken), agregando
// instancias por bucket (groupName, usageMask, valueMask) sem manter DOM nem slice em RAM.
func streamMapGroupPos(ctx context.Context, r io.Reader, af *areaFlagsReader) (map[string][]posBucket, int, int, error) {
	buckets := map[posBucketKey]int{}
	total := 0
	dec := xml.NewDecoder(bufio.NewReaderSize(r, 64*1024))
	steps := 0
	for {
		steps++
		if steps&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, total, 0, err
			}
		}
		tok, err := dec.RawToken()
		if errors.Is(err, io.EOF) {
			byGroup := make(map[string][]posBucket, len(buckets))
			for k, count := range buckets {
				byGroup[k.name] = append(byGroup[k.name], posBucket{
					hasArea:   k.hasArea,
					usageMask: k.usageMask,
					valueMask: k.valueMask,
					instances: count,
				})
			}
			return byGroup, total, len(byGroup), nil
		}
		if err != nil {
			return nil, total, 0, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok || !strings.EqualFold(se.Name.Local, "group") {
			continue
		}
		var name, posRaw string
		for _, a := range se.Attr {
			switch {
			case strings.EqualFold(a.Name.Local, "name"):
				name = lower(strings.TrimSpace(a.Value))
			case strings.EqualFold(a.Name.Local, "pos"):
				posRaw = a.Value
			}
		}
		if name == "" {
			continue
		}
		key := posBucketKey{name: name}
		if af != nil {
			if x, z, ok := parsePosXZ(posRaw); ok {
				if uMask, vMask, lerr := af.Lookup(x, z); lerr == nil {
					key.hasArea = true
					key.usageMask = uMask
					key.valueMask = vMask
				}
			}
		}
		buckets[key]++
		total++
	}
}

type userLimitMap struct {
	usage map[string][]string
	value map[string][]string
}

func (fs *fileSet) loadUserLimits() userLimitMap {
	out := userLimitMap{usage: map[string][]string{}, value: map[string][]string{}}
	u := fs.doc(limitsUserFile)
	if u == nil || u.Root == nil {
		return out
	}
	collect := func(listName, childName string, into map[string][]string) {
		parent := u.Root.Child(listName)
		if parent == nil {
			return
		}
		for _, grp := range parent.ChildrenNamed("user") {
			gn, _ := grp.Attr("name")
			if gn = lower(strings.TrimSpace(gn)); gn == "" {
				continue
			}
			for _, ch := range grp.ChildrenNamed(childName) {
				if v, ok := ch.Attr("name"); ok {
					if v = lower(strings.TrimSpace(v)); v != "" {
						into[gn] = append(into[gn], v)
					}
				}
			}
		}
	}
	collect("usageflags", "usage", out.usage)
	collect("valueflags", "value", out.value)
	return out
}

func expandFlags(list []string, groups map[string][]string) map[string]bool {
	if len(list) == 0 {
		return nil
	}
	out := make(map[string]bool, len(list))
	for _, raw := range list {
		if u, ok := strings.CutPrefix(raw, "user:"); ok {
			uk := lower(strings.TrimSpace(u))
			if expanded, found := groups[uk]; found && len(expanded) > 0 {
				for _, v := range expanded {
					out[v] = true
				}
				continue
			}
			out["user:"+uk] = true
			continue
		}
		if v := lower(strings.TrimSpace(raw)); v != "" {
			out[v] = true
		}
	}
	return out
}

type protoContainer struct {
	categories map[string]bool
	usages     map[string]bool
	values     map[string]bool
	tags       map[string]bool
	points     int
	lootmax    int
	cap        int
}

type protoGroup struct {
	name       string
	lootmax    int
	categories map[string]bool
	usages     map[string]bool
	values     map[string]bool
	tags       map[string]bool
	containers []protoContainer
}

func addFlagAttr(dst *map[string]bool, attrs []xml.Attr, userGroups map[string][]string) {
	if *dst == nil {
		*dst = map[string]bool{}
	}
	for _, a := range attrs {
		switch lower(a.Name.Local) {
		case "name":
			if v := lower(strings.TrimSpace(a.Value)); v != "" {
				(*dst)[v] = true
			}
		case "user":
			if u := lower(strings.TrimSpace(a.Value)); u != "" {
				if exp, ok := userGroups[u]; ok && len(exp) > 0 {
					for _, v := range exp {
						(*dst)[v] = true
					}
				} else {
					(*dst)["user:"+u] = true
				}
			}
		}
	}
}

func attrInt(attrs []xml.Attr, name string) int {
	for _, a := range attrs {
		if strings.EqualFold(a.Name.Local, name) {
			v, err := strconv.Atoi(strings.TrimSpace(a.Value))
			if err == nil {
				return v
			}
		}
	}
	return 0
}

func attrStr(attrs []xml.Attr, name string) string {
	for _, a := range attrs {
		if strings.EqualFold(a.Name.Local, name) {
			return strings.TrimSpace(a.Value)
		}
	}
	return ""
}

func mergeSets(a, b map[string]bool) map[string]bool {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := make(map[string]bool, len(a)+len(b))
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

// streamMapGroupProto le mapgroupproto.xml em streaming, extraindo grupos, containers, flags e
// pontos de spawn com capacidade efetiva por container.
func streamMapGroupProto(ctx context.Context, r io.Reader, ul userLimitMap) ([]protoGroup, error) {
	dec := xml.NewDecoder(bufio.NewReaderSize(r, 64*1024))
	var groups []protoGroup
	var curGroup *protoGroup
	var curCont *protoContainer
	var directPoints int
	steps := 0

	finalizeGroup := func() {
		if curGroup == nil {
			return
		}
		if directPoints > 0 {
			curGroup.containers = append(curGroup.containers, protoContainer{points: directPoints, lootmax: curGroup.lootmax})
		}
		// Herda flags do grupo para cada container e calcula capacidade efetiva do container.
		filtered := curGroup.containers[:0]
		for i := range curGroup.containers {
			c := curGroup.containers[i]
			if c.points <= 0 {
				continue
			}
			c.categories = mergeSets(curGroup.categories, c.categories)
			c.usages = mergeSets(curGroup.usages, c.usages)
			c.values = mergeSets(curGroup.values, c.values)
			c.tags = mergeSets(curGroup.tags, c.tags)
			c.cap = c.points
			if c.lootmax > 0 && c.lootmax < c.cap {
				c.cap = c.lootmax
			}
			filtered = append(filtered, c)
		}
		curGroup.containers = filtered
		if curGroup.name != "" {
			groups = append(groups, *curGroup)
		}
		curGroup = nil
		curCont = nil
		directPoints = 0
	}

	for {
		steps++
		if steps&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return groups, err
			}
		}
		tok, err := dec.RawToken()
		if errors.Is(err, io.EOF) {
			finalizeGroup()
			return groups, nil
		}
		if err != nil {
			return groups, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			el := lower(t.Name.Local)
			switch {
			case el == "group":
				finalizeGroup()
				curGroup = &protoGroup{
					name:    lower(attrStr(t.Attr, "name")),
					lootmax: attrInt(t.Attr, "lootmax"),
				}
			case curGroup != nil && el == "container":
				curCont = &protoContainer{lootmax: attrInt(t.Attr, "lootmax")}
			case curGroup != nil && el == "point":
				if curCont != nil {
					curCont.points++
				} else {
					directPoints++
				}
			case curGroup != nil && el == "category":
				if curCont != nil {
					addFlagAttr(&curCont.categories, t.Attr, nil)
				} else {
					addFlagAttr(&curGroup.categories, t.Attr, nil)
				}
			case curGroup != nil && el == "usage":
				if curCont != nil {
					addFlagAttr(&curCont.usages, t.Attr, ul.usage)
				} else {
					addFlagAttr(&curGroup.usages, t.Attr, ul.usage)
				}
			case curGroup != nil && el == "value":
				if curCont != nil {
					addFlagAttr(&curCont.values, t.Attr, ul.value)
				} else {
					addFlagAttr(&curGroup.values, t.Attr, ul.value)
				}
			case curGroup != nil && el == "tag":
				if curCont != nil {
					addFlagAttr(&curCont.tags, t.Attr, nil)
				} else {
					addFlagAttr(&curGroup.tags, t.Attr, nil)
				}
			}
		case xml.EndElement:
			el := lower(t.Name.Local)
			switch {
			case el == "container" && curGroup != nil && curCont != nil:
				curGroup.containers = append(curGroup.containers, *curCont)
				curCont = nil
			case el == "group" && curGroup != nil:
				finalizeGroup()
			}
		}
	}
}

func hasOverlap(need, have map[string]bool) bool {
	for k := range need {
		if have[k] {
			return true
		}
	}
	return false
}

// containerEligible verifica se um <type> pode spawnar num container de mapgroupproto.xml,
// combinando por uniao (proto | areaflags) as flags de usage e value quando areaflags.map esta ativo.
func containerEligible(cat string, usages map[string]bool, usageMask uint32, values map[string]bool, valueMask uint32, tags map[string]bool, c protoContainer, b posBucket) bool {
	if cat != "" {
		if len(c.categories) == 0 || !c.categories[cat] {
			return false
		}
	}
	if len(usages) > 0 {
		protoMatch := len(c.usages) > 0 && hasOverlap(usages, c.usages)
		areaMatch := b.hasArea && (b.usageMask&usageMask) != 0
		if !protoMatch && !areaMatch {
			return false
		}
	}
	if len(values) > 0 {
		if b.hasArea {
			protoMatch := len(c.values) > 0 && hasOverlap(values, c.values)
			areaMatch := (b.valueMask & valueMask) != 0
			if !protoMatch && !areaMatch {
				return false
			}
		} else if len(c.values) > 0 && !hasOverlap(values, c.values) {
			// Fallback sem areaflags.map: so restringimos por tier quando o container/grupo declara <value>.
			return false
		}
	}
	if len(tags) > 0 {
		if len(c.tags) == 0 || !hasOverlap(tags, c.tags) {
			return false
		}
	}
	return true
}

type eventCoverage struct {
	hasEvents      bool
	directClasses  map[string]bool
	delootCapacity int
	hasDeloot      bool
}

func (fs *fileSet) loadEventCoverage() eventCoverage {
	cov := eventCoverage{directClasses: map[string]bool{}}
	for _, ef := range fs.ceFiles("events") {
		d := fs.doc(ef)
		if d == nil || d.Root == nil {
			continue
		}
		cov.hasEvents = true
		for _, ev := range d.Root.ChildrenNamed("event") {
			if act := ev.Child("active"); act != nil && strings.TrimSpace(act.Text()) == "0" {
				continue
			}
			evNom := 1
			if nom := ev.Child("nominal"); nom != nil {
				if v, err := strconv.Atoi(strings.TrimSpace(nom.Text())); err == nil {
					if v <= 0 {
						continue
					}
					evNom = v
				}
			}
			maxChildLoot := 0
			if ch := ev.Child("children"); ch != nil {
				for _, c := range ch.ChildrenNamed("child") {
					if typ, ok := c.Attr("type"); ok {
						if k := lower(strings.TrimSpace(typ)); k != "" {
							cov.directClasses[k] = true
						}
					}
					if lm, ok := c.Attr("lootmax"); ok {
						if v, err := strconv.Atoi(strings.TrimSpace(lm)); err == nil && v > maxChildLoot {
							maxChildLoot = v
						}
					}
				}
			}
			if maxChildLoot > 0 {
				cov.hasDeloot = true
				cov.delootCapacity += evNom * maxChildLoot
			} else if fl := ev.Child("flags"); fl != nil {
				if dl, ok := fl.Attr("deloot"); ok && dl == "1" {
					cov.hasDeloot = true
					cov.delootCapacity += evNom
				}
			}
		}
	}
	return cov
}

func (fs *fileSet) loadAttachmentPresetCoverage() (map[string]bool, bool, bool) {
	refs := map[string]bool{}
	hasSpawnable := false
	for _, sf := range fs.ceFiles("spawnabletypes") {
		d := fs.doc(sf)
		if d == nil || d.Root == nil {
			continue
		}
		hasSpawnable = true
		for _, t := range d.Root.ChildrenNamed("type") {
			for _, sec := range append(t.ChildrenNamed("attachments"), t.ChildrenNamed("cargo")...) {
				for _, it := range sec.ChildrenNamed("item") {
					if n, ok := it.Attr("name"); ok {
						if k := lower(strings.TrimSpace(n)); k != "" {
							refs[k] = true
						}
					}
				}
			}
		}
	}
	hasPresets := false
	if rp := fs.doc(randomPresetsFile); rp != nil && rp.Root != nil {
		hasPresets = true
		for _, sec := range append(rp.Root.ChildrenNamed("cargo"), rp.Root.ChildrenNamed("attachments")...) {
			for _, it := range sec.ChildrenNamed("item") {
				if n, ok := it.Attr("name"); ok {
					if k := lower(strings.TrimSpace(n)); k != "" {
						refs[k] = true
					}
				}
			}
		}
	}
	return refs, hasSpawnable, hasPresets
}

func computeRarity(nominal, capacity, lifetime, restock, cost int, hasCapacityData bool) (float64, string) {
	if nominal <= 0 {
		return 0, RarityNoSpawn
	}
	// Escassez por nominal (0..45): nominal=1 -> ~38.2, nominal=10 -> ~21.6, nominal>=100 -> 0
	nomScore := 45.0 * (1.0 - math.Min(1.0, math.Log10(float64(nominal)+1.0)/2.0))

	// Escassez por capacidade de pontos (0..25)
	var ptsScore float64
	switch {
	case capacity > 0:
		ptsScore = 25.0 * (1.0 - math.Min(1.0, math.Log10(float64(capacity)+1.0)/4.0))
	case !hasCapacityData:
		ptsScore = 12.5
	default:
		ptsScore = 25.0
	}

	// Atraso de reposicao (restock, 0..15)
	var restockScore float64
	if restock > 0 {
		restockScore = 15.0 * math.Min(1.0, float64(restock)/3600.0)
	}

	// Fator de lifetime (0..10)
	var lifeScore float64
	if lifetime > 0 {
		lifeScore = 10.0 * math.Min(1.0, math.Log10(float64(lifetime)/600.0+1.0)/2.0)
	}

	// Peso de cost (0..5; cost menor que 100 reduz prioridade de spawn)
	var costScore float64
	if cost > 0 && cost < 100 {
		costScore = 5.0 * (1.0 - float64(cost)/100.0)
	}

	score := nomScore + ptsScore + restockScore + lifeScore + costScore
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	score = math.Round(score*10) / 10

	switch {
	case score >= 70:
		return score, RarityVeryRare
	case score >= 52:
		return score, RarityRare
	case score >= 35:
		return score, RarityUncommon
	case score >= 18:
		return score, RarityCommon
	default:
		return score, RarityAbundant
	}
}

func rowInt(row TypeRow, key string, fallback int) int {
	if v, ok := row.Numbers[key]; ok && v != nil {
		return *v
	}
	return fallback
}

func statusRank(st string) int {
	switch st {
	case HealthStatusDead:
		return 0
	case HealthStatusOverloaded:
		return 1
	case HealthStatusDynamicEvent:
		return 2
	case HealthStatusOK:
		return 3
	case HealthStatusAttachmentPreset:
		return 4
	case HealthStatusCrafted:
		return 5
	default:
		return 6
	}
}

// EconomyHealth gera o relatorio somente leitura de Saude da Economia / Balanceamento de Loot
// (spec §13.8 / CR-002) cruzando types efetivos (ResolveCE), mapgroupproto.xml, mapgrouppos.xml
// (em streaming), events.xml, cfgspawnabletypes.xml e cfgrandompresets.xml.
func (s *Service) EconomyHealth(ctx context.Context, id string) (EconomyHealthReport, error) {
	inst, err := s.instance(ctx, id)
	if err != nil {
		return EconomyHealthReport{}, err
	}
	fs, err := s.newFileSet(ctx, inst)
	if err != nil {
		return EconomyHealthReport{}, err
	}

	rep := EconomyHealthReport{
		InstanceID: id,
		Warnings:   []string{},
		Summary: EconomyHealthSummary{
			BySource: map[string]int{
				SourceMapSpawn:         0,
				SourceDynamicEvent:     0,
				SourceAttachmentPreset: 0,
				SourceCrafted:          0,
				SourceInactive:         0,
			},
			ByRarity: map[string]int{
				RarityVeryRare: 0,
				RarityRare:     0,
				RarityUncommon: 0,
				RarityCommon:   0,
				RarityAbundant: 0,
				RarityNoSpawn:  0,
			},
		},
		Items: []EconomyHealthItem{},
	}

	chain := fs.resolveCE()
	userLimits := fs.loadUserLimits()

	// 0. Leitor sob demanda de areaflags.map (io.ReaderAt, sem carregar 75-84 MiB em RAM - Spike S-9)
	var areaFlags *areaFlagsReader
	if ra, afSize, afCloser, existsAF, err := fs.openReaderAt(areaFlagsFile); err != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("erro ao abrir %s: %v", areaFlagsFile, err))
	} else if !existsAF {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s nao encontrado: tiers e usos espaciais do mapa indisponiveis", areaFlagsFile))
	} else {
		if afCloser != nil {
			defer func() { _ = afCloser.Close() }()
		}
		lim, hasLim, badLim := fs.loadOrderedLimits()
		switch {
		case badLim:
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s malformado: %s ignorado", limitsFile, areaFlagsFile))
		case !hasLim:
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s nao encontrado: %s ignorado", limitsFile, areaFlagsFile))
		case len(lim.usages) == 0 || len(lim.values) == 0:
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s sem usageflags/valueflags: %s ignorado", limitsFile, areaFlagsFile))
		default:
			af, err := newAreaFlagsReader(ra, afSize, lim)
			if err != nil {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s invalido ou incompativel: %v", areaFlagsFile, err))
			} else {
				areaFlags = af
			}
		}
	}

	// 1. Streaming de mapgrouppos.xml (sem DOM em RAM, meta < 40 MB - T-46)
	var posBuckets map[string][]posBucket
	var posTotal int
	var uniquePosGroups int
	hasPos := false
	rcPos, existsPos, err := fs.openStream(mapGroupPosFile)
	if err != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("erro ao abrir %s: %v", mapGroupPosFile, err))
	} else if !existsPos {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s nao encontrado: contagem real de instancias de predios indisponivel", mapGroupPosFile))
	} else {
		posBuckets, posTotal, uniquePosGroups, err = streamMapGroupPos(ctx, rcPos, areaFlags)
		_ = rcPos.Close()
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return EconomyHealthReport{}, err
			}
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s malformado ou incompleto: %v", mapGroupPosFile, err))
		} else {
			hasPos = true
		}
	}

	// 2. Streaming de mapgroupproto.xml
	var protoGroups []protoGroup
	hasProto := false
	rcProto, existsProto, err := fs.openStream(mapGroupProtoFile)
	if err != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("erro ao abrir %s: %v", mapGroupProtoFile, err))
	} else if !existsProto {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s nao encontrado: pontos de spawn por predio indisponiveis", mapGroupProtoFile))
	} else {
		protoGroups, err = streamMapGroupProto(ctx, rcProto, userLimits)
		_ = rcProto.Close()
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return EconomyHealthReport{}, err
			}
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s malformado ou incompleto: %v", mapGroupProtoFile, err))
		} else {
			hasProto = true
		}
	}

	// Filtra apenas grupos do proto que realmente possuem instancias no mapgrouppos.xml
	type activeGroup struct {
		group   protoGroup
		buckets []posBucket
	}
	var activeGroups []activeGroup
	if hasProto && hasPos {
		rep.HasMapData = true
		for _, g := range protoGroups {
			if bs := posBuckets[g.name]; len(bs) > 0 && len(g.containers) > 0 {
				activeGroups = append(activeGroups, activeGroup{group: g, buckets: bs})
			}
		}
	}

	// 3. Cobertura por eventos dinamicos, anexos e presets
	evCov := fs.loadEventCoverage()
	if !evCov.hasEvents {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s nao encontrado: cobertura por eventos dinamicos indisponivel", eventsFile))
	}
	attachRefs, hasSpawnable, hasPresets := fs.loadAttachmentPresetCoverage()
	if !hasSpawnable {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s nao encontrado: cobertura por anexos/cargas indisponivel", spawnableFile))
	}
	if !hasPresets {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s nao encontrado: cobertura por presets aleatorios indisponivel", randomPresetsFile))
	}

	rep.Summary.MapGroupsProto = len(protoGroups)
	rep.Summary.MapGroupInsts = posTotal
	rep.Summary.UniquePosGroups = uniquePosGroups

	// 4. Cruzamento por item efetivo (ResolveCE)
	rep.Items = make([]EconomyHealthItem, 0, len(chain.Types))
	for _, rt := range chain.Types {
		row := rt.Row
		lk := lower(rt.Name)
		nom := rowInt(row, "nominal", 0)
		minVal := rowInt(row, "min", 0)
		lifetime := rowInt(row, "lifetime", 0)
		restock := rowInt(row, "restock", 0)
		cost := rowInt(row, "cost", 100)
		crafted := row.Flags["crafted"] == "1"
		deloot := row.Flags["deloot"] == "1"

		cat := lower(strings.TrimSpace(row.Category))
		usages := expandFlags(row.Usage, userLimits.usage)
		values := expandFlags(row.Value, userLimits.value)
		tags := expandFlags(row.Tag, nil)
		usageMask := areaFlags.UsageMaskFor(usages)
		valueMask := areaFlags.ValueMaskFor(values)

		eligibleGroups := 0
		eligiblePoints := 0
		// Itens com deloot="1" spawnam em eventos dinamicos (events.xml), nao nos predios regulares do mapa.
		if rep.HasMapData && !crafted && !deloot {
			for _, ag := range activeGroups {
				groupMatched := false
				for _, b := range ag.buckets {
					perBuilding := 0
					for _, c := range ag.group.containers {
						if containerEligible(cat, usages, usageMask, values, valueMask, tags, c, b) {
							perBuilding += c.cap
						}
					}
					if perBuilding <= 0 {
						continue
					}
					if ag.group.lootmax > 0 && perBuilding > ag.group.lootmax {
						perBuilding = ag.group.lootmax
					}
					groupMatched = true
					eligiblePoints += perBuilding * b.instances
				}
				if groupMatched {
					eligibleGroups++
				}
			}
		}

		inEventDirect := evCov.directClasses[lk]
		hasDynamic := inEventDirect || (deloot && evCov.hasDeloot && nom > 0)
		inAttach := attachRefs[lk]

		sources := make([]string, 0, 3)
		if crafted {
			sources = append(sources, SourceCrafted)
		}
		if !crafted && nom > 0 && eligiblePoints > 0 {
			sources = append(sources, SourceMapSpawn)
		}
		if hasDynamic {
			sources = append(sources, SourceDynamicEvent)
		}
		if inAttach {
			sources = append(sources, SourceAttachmentPreset)
		}
		if len(sources) == 0 && nom <= 0 {
			sources = append(sources, SourceInactive)
		}

		var status string
		var loadRatio float64
		var deficit int
		switch {
		case crafted:
			status = HealthStatusCrafted
		case nom <= 0:
			switch {
			case inEventDirect:
				status = HealthStatusDynamicEvent
			case inAttach:
				status = HealthStatusAttachmentPreset
			default:
				status = HealthStatusInactive
			}
		case rep.HasMapData:
			switch {
			case eligiblePoints == 0:
				if hasDynamic {
					status = HealthStatusDynamicEvent
				} else {
					status = HealthStatusDead
				}
			case nom > eligiblePoints:
				status = HealthStatusOverloaded
				deficit = nom - eligiblePoints
				loadRatio = math.Round((float64(nom)/float64(eligiblePoints))*100) / 100
			default:
				status = HealthStatusOK
				loadRatio = math.Round((float64(nom)/float64(eligiblePoints))*100) / 100
			}
		default:
			switch {
			case hasDynamic:
				status = HealthStatusDynamicEvent
			case inAttach:
				status = HealthStatusAttachmentPreset
			default:
				status = HealthStatusOK
			}
		}

		var rarityScore float64
		rarity := RarityNoSpawn
		if nom > 0 && !crafted && status != HealthStatusDead {
			capForRarity := eligiblePoints
			hasCap := rep.HasMapData
			if deloot && capForRarity == 0 && evCov.delootCapacity > 0 {
				capForRarity = evCov.delootCapacity
				hasCap = true
			}
			rarityScore, rarity = computeRarity(nom, capForRarity, lifetime, restock, cost, hasCap)
		}

		item := EconomyHealthItem{
			Name:           rt.Name,
			SourceFile:     rt.File,
			Category:       row.Category,
			Nominal:        nom,
			Min:            minVal,
			Lifetime:       lifetime,
			Restock:        restock,
			Cost:           cost,
			Crafted:        crafted,
			Deloot:         deloot,
			EligibleGroups: eligibleGroups,
			EligiblePoints: eligiblePoints,
			LoadRatio:      loadRatio,
			Deficit:        deficit,
			Status:         status,
			Sources:        sources,
			RarityScore:    rarityScore,
			Rarity:         rarity,
			Usage:          row.Usage,
			Value:          row.Value,
			Tag:            row.Tag,
		}
		rep.Items = append(rep.Items, item)

		// Atualiza resumo
		rep.Summary.TotalTypes++
		if nom > 0 && !crafted {
			rep.Summary.ActiveTypes++
		}
		switch status {
		case HealthStatusDead:
			rep.Summary.DeadLoot++
		case HealthStatusOverloaded:
			rep.Summary.OverloadedLoot++
		case HealthStatusDynamicEvent:
			rep.Summary.DynamicEvents++
		case HealthStatusAttachmentPreset:
			rep.Summary.AttachmentPreset++
		case HealthStatusCrafted:
			rep.Summary.Crafted++
		case HealthStatusInactive:
			rep.Summary.Inactive++
		}
		for _, src := range sources {
			rep.Summary.BySource[src]++
		}
		rep.Summary.ByRarity[rarity]++
	}

	sort.SliceStable(rep.Items, func(i, j int) bool {
		ri, rj := statusRank(rep.Items[i].Status), statusRank(rep.Items[j].Status)
		if ri != rj {
			return ri < rj
		}
		return lower(rep.Items[i].Name) < lower(rep.Items[j].Name)
	})

	return rep, nil
}
