// Package depot cuida do deposito versionado de mods e das junctions das instancias (spec §4.3).
// Nesta fatia: links. Download, publicacao de versoes e GC entram com a fila do SteamCMD.
package depot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrNotJunction indica que o caminho existe mas nao e um link gerenciado.
var ErrNotJunction = errors.New("depot: o caminho nao e uma junction")

// ModLink e um mod habilitado de uma instancia com a versao ativa.
type ModLink struct {
	WorkshopID    string
	Name          string // nome de exibicao do mod (vazio = fallback para WorkshopID)
	ActiveVersion string // vazio = ainda nao baixado
}

const maxModFolderLen = 64

// SanitizeModFolderName sanitiza o nome de exibicao de um mod para um nome de pasta seguro
// no Windows NTFS e compativel com -mod=/-serverMod= do DayZ (Opcao A: espacos -> '_',
// conjunto final ^[A-Za-z0-9_.\-]+$). Devolve o nome sem o prefixo "@".
func SanitizeModFolderName(name, fallbackID string) string {
	s := strings.TrimSpace(name)
	s = strings.TrimLeft(s, "@")
	s = transliterateAndClean(s)
	s = collapseUnderscores(s)
	s = strings.Trim(s, "._- ")
	if len(s) > maxModFolderLen {
		s = strings.TrimRight(s[:maxModFolderLen], "._- ")
	}
	if s == "" || s == "." || s == ".." || strings.Contains(s, "..") {
		s = fallbackID
	}
	if isReservedWindowsName(s) {
		s = appendIDSuffix(s, fallbackID)
	}
	return s
}

// ResolveLinkNames mapeia cada WorkshopID para o nome fisico da junction ("@<NomeSanitizado>")
// em server\. Resolve colisoes case-insensitive (NTFS) de forma deterministica aplicando o sufixo
// "_<workshop_id>" a todos os mods colidentes, considerando toda a lista (inclusive pendentes).
func ResolveLinkNames(mods []ModLink) map[string]string {
	out := make(map[string]string, len(mods))
	baseByID := make(map[string]string, len(mods))
	counts := make(map[string]int, len(mods))
	uniqueIDs := make([]string, 0, len(mods))

	for _, m := range mods {
		if _, seen := baseByID[m.WorkshopID]; seen {
			continue
		}
		base := SanitizeModFolderName(m.Name, m.WorkshopID)
		baseByID[m.WorkshopID] = base
		counts[strings.ToLower(base)]++
		uniqueIDs = append(uniqueIDs, m.WorkshopID)
	}
	for _, id := range uniqueIDs {
		base := baseByID[id]
		if counts[strings.ToLower(base)] > 1 {
			base = appendIDSuffix(base, id)
		}
		out[id] = "@" + base
	}
	return out
}

func appendIDSuffix(base, id string) string {
	suffix := "_" + id
	if len(base)+len(suffix) > maxModFolderLen {
		keep := max(maxModFolderLen-len(suffix), 1)
		if keep < len(base) {
			base = strings.TrimRight(base[:keep], "._- ")
		}
	}
	if base == "" {
		return id
	}
	return base + suffix
}

func transliterateAndClean(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7F {
			b.WriteByte('_')
			continue
		}
		if rep, ok := latinFold(r); ok {
			b.WriteString(rep)
			continue
		}
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			// Espacos, caracteres proibidos no Windows (<>:"/\|?*) e metacaracteres CLI (;=,%&^!).
			b.WriteByte('_')
		}
	}
	res := b.String()
	for strings.Contains(res, "..") {
		res = strings.ReplaceAll(res, "..", "_")
	}
	return res
}

func collapseUnderscores(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prev := false
	for i := 0; i < len(s); i++ {
		if s[i] == '_' {
			if !prev {
				b.WriteByte('_')
				prev = true
			}
			continue
		}
		b.WriteByte(s[i])
		prev = false
	}
	return b.String()
}

func isReservedWindowsName(name string) bool {
	base := strings.TrimRight(name, ". ")
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func latinFold(r rune) (string, bool) {
	switch r {
	case 'á', 'à', 'â', 'ã', 'ä', 'å', 'ā', 'ă', 'ą':
		return "a", true
	case 'Á', 'À', 'Â', 'Ã', 'Ä', 'Å', 'Ā', 'Ă', 'Ą':
		return "A", true
	case 'é', 'è', 'ê', 'ë', 'ē', 'ĕ', 'ė', 'ę', 'ě':
		return "e", true
	case 'É', 'È', 'Ê', 'Ë', 'Ē', 'Ĕ', 'Ė', 'Ę', 'Ě':
		return "E", true
	case 'í', 'ì', 'î', 'ï', 'ĩ', 'ī', 'ĭ', 'į':
		return "i", true
	case 'Í', 'Ì', 'Î', 'Ï', 'Ĩ', 'Ī', 'Ĭ', 'Į':
		return "I", true
	case 'ó', 'ò', 'ô', 'õ', 'ö', 'ø', 'ō', 'ŏ', 'ő':
		return "o", true
	case 'Ó', 'Ò', 'Ô', 'Õ', 'Ö', 'Ø', 'Ō', 'Ŏ', 'Ő':
		return "O", true
	case 'ú', 'ù', 'û', 'ü', 'ũ', 'ū', 'ŭ', 'ů', 'ű', 'ų':
		return "u", true
	case 'Ú', 'Ù', 'Û', 'Ü', 'Ũ', 'Ū', 'Ŭ', 'Ů', 'Ű', 'Ų':
		return "U", true
	case 'ç', 'ć', 'ĉ', 'ċ', 'č':
		return "c", true
	case 'Ç', 'Ć', 'Ĉ', 'Ċ', 'Č':
		return "C", true
	case 'ñ', 'ń', 'ņ', 'ň':
		return "n", true
	case 'Ñ', 'Ń', 'Ņ', 'Ň':
		return "N", true
	case 'ý', 'ÿ', 'ŷ':
		return "y", true
	case 'Ý', 'Ÿ', 'Ŷ':
		return "Y", true
	case 'ž', 'ź', 'ż':
		return "z", true
	case 'Ž', 'Ź', 'Ż':
		return "Z", true
	case 'š', 'ś', 'ŝ', 'ş':
		return "s", true
	case 'Š', 'Ś', 'Ŝ', 'Ş':
		return "S", true
	case 'ß':
		return "ss", true
	case 'ł':
		return "l", true
	case 'Ł':
		return "L", true
	case 'ř':
		return "r", true
	case 'Ř':
		return "R", true
	case 'ď':
		return "d", true
	case 'Ď':
		return "D", true
	case 'ť':
		return "t", true
	case 'Ť':
		return "T", true
	default:
		return "", false
	}
}

// IsManagedTarget informa se o alvo de uma junction pertence ao deposito gerenciado (<depot>/mods)
// ou esta quebrado (dangling). Links manuais apontando para diretorios existentes fora do deposito
// retornam false e sao preservados pelo Relink.
func IsManagedTarget(target, depotDir string) bool {
	absDepot, err := filepath.Abs(depotDir)
	if err != nil {
		return false
	}
	modsRoot := filepath.Join(absDepot, "mods")
	realModsRoot := evalOrClean(modsRoot)
	cleanTarget := filepath.Clean(target)
	if withinDir(modsRoot, cleanTarget) || withinDir(realModsRoot, evalOrClean(cleanTarget)) {
		return true
	}
	if _, statErr := os.Stat(cleanTarget); os.IsNotExist(statErr) {
		return true
	}
	return false
}

// VersionDir e a pasta imutavel de uma versao: <depot>/mods/<id>/<versao>.
func VersionDir(depotDir, workshopID, version string) string {
	return filepath.Join(depotDir, "mods", workshopID, version)
}

// Change descreve o que Relink fez num link.
type Change struct {
	Link   string `json:"link"`
	Action string `json:"action"` // created, retargeted, removed, kept
	Target string `json:"target"`
}

// PendingMod descreve um mod habilitado que ainda nao pode receber junction.
type PendingMod struct {
	WorkshopID string `json:"workshop_id"`
	Version    string `json:"version,omitempty"`
	Reason     string `json:"reason"` // not_downloaded, missing_in_depot
}

// RelinkSummary agrega as contagens de um relink.
type RelinkSummary struct {
	Created    int `json:"created"`
	Retargeted int `json:"retargeted"`
	Removed    int `json:"removed"`
	Kept       int `json:"kept"`
	Pending    int `json:"pending"`
}

// RelinkResult e o resultado estruturado de RelinkPartial.
type RelinkResult struct {
	Changes []Change      `json:"changes"`
	Pending []PendingMod  `json:"pending"`
	Summary RelinkSummary `json:"summary"`
}

// Relink alinha as junctions server/@<id> com o banco: cria as que faltam, corrige as que apontam
// para outra versao e remove as de mods que sairam da instancia. So mexe em junctions; uma pasta
// comum chamada @<id> que colida com um mod gerenciado e erro (alguem copiou o mod a mao).
// Deve rodar com a instancia parada (spec §4.3: troca de versao so com o processo parado).
// Modo estrito (usado no boot): falha se qualquer mod habilitado estiver sem versao no deposito.
func Relink(serverDir, depotDir string, mods []ModLink) ([]Change, error) {
	res, err := relink(serverDir, depotDir, mods, false)
	if err != nil {
		return nil, err
	}
	return res.Changes, nil
}

// RelinkPartial alinha todas as junctions validas da instancia e reporta mods pendentes no deposito
// sem abortar os demais links. Mantem todas as validacoes de seguranca de caminho e colisao.
func RelinkPartial(serverDir, depotDir string, mods []ModLink) (RelinkResult, error) {
	return relink(serverDir, depotDir, mods, true)
}

func validateSegment(name string) bool {
	if name == "" || name == "." || name == ".." || strings.Contains(name, "..") || strings.ContainsAny(name, `\/:`) {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7F {
			return false
		}
	}
	return true
}

func withinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func withinDirFold(base, target string) bool {
	return withinDir(strings.ToLower(filepath.Clean(base)), strings.ToLower(filepath.Clean(target)))
}

func sameOrWithinDirFold(base, target string) bool {
	b := strings.ToLower(filepath.Clean(base))
	t := strings.ToLower(filepath.Clean(target))
	return b == t || withinDir(b, t)
}

func isSymlinkOrJunction(path string) bool {
	if IsJunction(path) {
		return true
	}
	st, err := os.Lstat(path)
	return err == nil && st.Mode()&os.ModeSymlink != 0
}

// FindModJunctions lista todas as junctions gerenciadas (@*) em serverDir que apontam para
// o diretorio do mod no deposito (<depot>/mods/<workshopID>) ou qualquer versao dentro dele.
func FindModJunctions(serverDir, depotDir, workshopID string) ([]string, error) {
	if !validateSegment(workshopID) {
		return nil, fmt.Errorf("depot: identificador invalido %q", workshopID)
	}
	absServer, err := filepath.Abs(serverDir)
	if err != nil {
		return nil, fmt.Errorf("depot: caminho server invalido: %w", err)
	}
	absDepot, err := filepath.Abs(depotDir)
	if err != nil {
		return nil, fmt.Errorf("depot: caminho depot invalido: %w", err)
	}
	modDir := filepath.Join(absDepot, "mods", workshopID)
	realModDir := evalOrClean(modDir)

	entries, err := os.ReadDir(absServer)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("depot: lendo %s: %w", absServer, err)
	}
	found := []string{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "@") {
			continue
		}
		link := filepath.Join(absServer, name)
		if !IsJunction(link) {
			continue
		}
		target, err := ReadJunction(link)
		if err != nil {
			if errors.Is(err, ErrNotJunction) {
				continue
			}
			return nil, err
		}
		cleanTarget := filepath.Clean(target)
		if sameOrWithinDirFold(modDir, cleanTarget) || sameOrWithinDirFold(realModDir, evalOrClean(cleanTarget)) {
			found = append(found, name)
		}
	}
	return found, nil
}

// FindModJunction verifica se serverDir possui alguma junction gerenciada (@*) apontando para
// o diretorio do mod no deposito (<depot>/mods/<workshopID>) ou qualquer versao dentro dele.
// Devolve o nome da pasta (@...) e true quando ha junction em uso.
func FindModJunction(serverDir, depotDir, workshopID string) (string, bool, error) {
	found, err := FindModJunctions(serverDir, depotDir, workshopID)
	if err != nil {
		return "", false, err
	}
	if len(found) == 0 {
		return "", false, nil
	}
	return found[0], true, nil
}

// FindVersionJunction verifica se serverDir possui alguma junction gerenciada (@*) apontando
// especificamente para a pasta da versao <depot>/mods/<workshopID>/<version>.
func FindVersionJunction(serverDir, depotDir, workshopID, version string) (string, bool, error) {
	if !validateSegment(workshopID) || !validateSegment(version) {
		return "", false, fmt.Errorf("depot: identificador invalido %s/%s", workshopID, version)
	}
	absServer, err := filepath.Abs(serverDir)
	if err != nil {
		return "", false, fmt.Errorf("depot: caminho server invalido: %w", err)
	}
	absDepot, err := filepath.Abs(depotDir)
	if err != nil {
		return "", false, fmt.Errorf("depot: caminho depot invalido: %w", err)
	}
	verDir := VersionDir(absDepot, workshopID, version)
	realVerDir := evalOrClean(verDir)

	entries, err := os.ReadDir(absServer)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("depot: lendo %s: %w", absServer, err)
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "@") {
			continue
		}
		link := filepath.Join(absServer, name)
		if !IsJunction(link) {
			continue
		}
		target, err := ReadJunction(link)
		if err != nil {
			if errors.Is(err, ErrNotJunction) {
				continue
			}
			return "", false, err
		}
		cleanTarget := filepath.Clean(target)
		if sameOrWithinDirFold(verDir, cleanTarget) || sameOrWithinDirFold(realVerDir, evalOrClean(cleanTarget)) {
			return name, true, nil
		}
	}
	return "", false, nil
}

// RemoveModJunctions remove com seguranca todas as junctions NTFS gerenciadas (@*) em serverDir
// pertencentes a workshopID, combinando o nome resolvido via ResolveLinkNames(knownLinks) e
// qualquer junction residual/legada que aponte para <depot>/mods/<workshopID>.
// Preserva pastas comuns, junctions externas fora do deposito e nunca toca em mpmissions/.
func RemoveModJunctions(serverDir, depotDir, workshopID string, knownLinks []ModLink) ([]string, error) {
	if !validateSegment(workshopID) {
		return nil, fmt.Errorf("depot: identificador invalido %q", workshopID)
	}
	absServer, err := filepath.Abs(serverDir)
	if err != nil {
		return nil, fmt.Errorf("depot: caminho server invalido: %w", err)
	}
	absDepot, err := filepath.Abs(depotDir)
	if err != nil {
		return nil, fmt.Errorf("depot: caminho depot invalido: %w", err)
	}
	modDir := filepath.Join(absDepot, "mods", workshopID)
	realModDir := evalOrClean(modDir)

	candidates := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	addCandidate := func(name string) {
		if !strings.HasPrefix(name, "@") || !validateSegment(strings.TrimPrefix(name, "@")) {
			return
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		candidates = append(candidates, name)
	}

	if len(knownLinks) > 0 {
		linkNames := ResolveLinkNames(knownLinks)
		if resolved, ok := linkNames[workshopID]; ok {
			addCandidate(resolved)
		}
	}
	residual, err := FindModJunctions(absServer, absDepot, workshopID)
	if err != nil {
		return nil, err
	}
	for _, name := range residual {
		addCandidate(name)
	}

	removed := []string{}
	for _, name := range candidates {
		link := filepath.Join(absServer, name)
		if !withinDir(absServer, link) {
			return removed, fmt.Errorf("depot: caminho de link fora da instancia: %s", name)
		}
		if !IsJunction(link) {
			continue
		}
		target, err := ReadJunction(link)
		if err != nil {
			if errors.Is(err, ErrNotJunction) || os.IsNotExist(err) {
				continue
			}
			return removed, err
		}
		cleanTarget := filepath.Clean(target)
		if !sameOrWithinDirFold(modDir, cleanTarget) && !sameOrWithinDirFold(realModDir, evalOrClean(cleanTarget)) {
			continue
		}
		if err := RemoveJunction(link); err != nil {
			return removed, err
		}
		removed = append(removed, name)
	}
	return removed, nil
}

// RemoveModDir remove com seguranca os diretorios de versoes e a pasta do mod dentro de
// <depot>/mods/<workshopID>. Recusa qualquer caminho fora do deposito ou que seja junction/symlink.
func RemoveModDir(depotDir, workshopID string, versionPaths []string) error {
	if !validateSegment(workshopID) {
		return fmt.Errorf("depot: identificador invalido %q", workshopID)
	}
	absDepot, err := filepath.Abs(depotDir)
	if err != nil {
		return fmt.Errorf("depot: caminho depot invalido: %w", err)
	}
	modsRoot := filepath.Join(absDepot, "mods")
	modDir := filepath.Join(modsRoot, workshopID)
	if !withinDirFold(modsRoot, modDir) {
		return fmt.Errorf("depot: pasta do mod %s esta fora de %s; nada removido", workshopID, modsRoot)
	}
	if isSymlinkOrJunction(modDir) {
		return fmt.Errorf("depot: pasta do mod %s e um link/junction e nao sera removida", modDir)
	}
	for _, vp := range versionPaths {
		if strings.TrimSpace(vp) == "" {
			continue
		}
		abs, err := filepath.Abs(vp)
		if err != nil || !withinDirFold(modsRoot, abs) {
			return fmt.Errorf("depot: versao %s esta fora de %s; nada removido", vp, modsRoot)
		}
		if isSymlinkOrJunction(abs) {
			return fmt.Errorf("depot: versao %s e um link/junction e nao sera removida", abs)
		}
		if err := os.RemoveAll(abs); err != nil {
			return fmt.Errorf("depot: removendo versao %s: %w", abs, err)
		}
	}
	if _, err := os.Lstat(modDir); err == nil {
		if isSymlinkOrJunction(modDir) {
			return fmt.Errorf("depot: pasta do mod %s e um link/junction e nao sera removida", modDir)
		}
		if err := os.RemoveAll(modDir); err != nil {
			return fmt.Errorf("depot: removendo pasta do mod %s: %w", modDir, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("depot: inspecionando %s: %w", modDir, err)
	}
	return nil
}

func evalOrClean(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(r)
	}
	return filepath.Clean(p)
}

func relink(serverDir, depotDir string, mods []ModLink, allowPending bool) (RelinkResult, error) {
	absServer, err := filepath.Abs(serverDir)
	if err != nil {
		return RelinkResult{}, fmt.Errorf("depot: caminho server invalido: %w", err)
	}
	absDepot, err := filepath.Abs(depotDir)
	if err != nil {
		return RelinkResult{}, fmt.Errorf("depot: caminho depot invalido: %w", err)
	}
	modsRoot := filepath.Join(absDepot, "mods")
	realModsRoot := evalOrClean(modsRoot)

	linkNames := ResolveLinkNames(mods)
	want := map[string]string{}
	type wantedLink struct {
		linkName string
		target   string
	}
	orderedWanted := make([]wantedLink, 0, len(mods))
	pending := make([]PendingMod, 0)

	for _, m := range mods {
		if !validateSegment(m.WorkshopID) {
			return RelinkResult{}, fmt.Errorf("depot: identificador invalido %q", m.WorkshopID)
		}
		linkName := linkNames[m.WorkshopID]
		if !strings.HasPrefix(linkName, "@") || !validateSegment(strings.TrimPrefix(linkName, "@")) {
			return RelinkResult{}, fmt.Errorf("depot: nome de link invalido %q para %s", linkName, m.WorkshopID)
		}
		linkCandidate := filepath.Join(absServer, linkName)
		if !withinDir(absServer, linkCandidate) {
			return RelinkResult{}, fmt.Errorf("depot: caminho de link fora da instancia: %s", m.WorkshopID)
		}
		if m.ActiveVersion == "" {
			if !allowPending {
				return RelinkResult{}, fmt.Errorf("depot: mod %s ainda nao tem versao baixada", m.WorkshopID)
			}
			pending = append(pending, PendingMod{WorkshopID: m.WorkshopID, Reason: "not_downloaded"})
			continue
		}
		if !validateSegment(m.ActiveVersion) {
			return RelinkResult{}, fmt.Errorf("depot: identificador invalido %s/%s", m.WorkshopID, m.ActiveVersion)
		}
		target := VersionDir(absDepot, m.WorkshopID, m.ActiveVersion)
		if !withinDir(modsRoot, target) {
			return RelinkResult{}, fmt.Errorf("depot: alvo fora do deposito: %s/%s", m.WorkshopID, m.ActiveVersion)
		}
		st, err := os.Stat(target)
		if err != nil || !st.IsDir() {
			if !allowPending {
				return RelinkResult{}, fmt.Errorf("depot: versao %s de %s ausente no deposito (%s)", m.ActiveVersion, m.WorkshopID, target)
			}
			pending = append(pending, PendingMod{WorkshopID: m.WorkshopID, Version: m.ActiveVersion, Reason: "missing_in_depot"})
			continue
		}
		if IsJunction(target) || IsJunction(filepath.Dir(target)) {
			return RelinkResult{}, fmt.Errorf("depot: alvo %s escapa do deposito %s", m.WorkshopID, modsRoot)
		}
		realTarget, err := filepath.EvalSymlinks(target)
		if err != nil {
			return RelinkResult{}, fmt.Errorf("depot: resolvendo %s: %w", target, err)
		}
		if !withinDir(realModsRoot, filepath.Clean(realTarget)) {
			return RelinkResult{}, fmt.Errorf("depot: alvo %s escapa do deposito %s", m.WorkshopID, modsRoot)
		}
		key := strings.ToLower(linkName)
		want[key] = target
		orderedWanted = append(orderedWanted, wantedLink{linkName: linkName, target: target})
	}

	changes := make([]Change, 0)
	entries, err := os.ReadDir(absServer)
	if err != nil {
		return RelinkResult{}, fmt.Errorf("depot: lendo %s: %w", absServer, err)
	}
	have := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "@") {
			continue
		}
		link := filepath.Join(absServer, name)
		key := strings.ToLower(name)
		target, wanted := want[key]
		if !IsJunction(link) {
			if wanted {
				return RelinkResult{}, fmt.Errorf("depot: %s e uma pasta comum, nao uma junction; remova-a para o ToxicLoopZ gerenciar o mod", link)
			}
			continue // pasta manual que nao pertence ao ToxicLoopZ
		}
		cur, err := ReadJunction(link)
		if err != nil {
			if errors.Is(err, ErrNotJunction) && !wanted {
				continue // symlink nao gerenciado de outro mod
			}
			return RelinkResult{}, err
		}
		switch {
		case !wanted:
			if !IsManagedTarget(cur, absDepot) {
				continue // junction manual externa fora do deposito: preservar
			}
			if err := RemoveJunction(link); err != nil {
				return RelinkResult{}, err
			}
			changes = append(changes, Change{Link: link, Action: "removed", Target: cur})
		case !strings.EqualFold(filepath.Clean(cur), filepath.Clean(target)):
			if err := RemoveJunction(link); err != nil {
				return RelinkResult{}, err
			}
			if err := CreateJunction(link, target); err != nil {
				return RelinkResult{}, err
			}
			changes = append(changes, Change{Link: link, Action: "retargeted", Target: target})
			have[key] = true
		default:
			changes = append(changes, Change{Link: link, Action: "kept", Target: target})
			have[key] = true
		}
	}
	for _, w := range orderedWanted {
		key := strings.ToLower(w.linkName)
		if have[key] {
			continue
		}
		link := filepath.Join(absServer, w.linkName)
		if err := CreateJunction(link, w.target); err != nil {
			return RelinkResult{}, err
		}
		changes = append(changes, Change{Link: link, Action: "created", Target: w.target})
		have[key] = true
	}

	summary := RelinkSummary{Pending: len(pending)}
	for _, c := range changes {
		switch c.Action {
		case "created":
			summary.Created++
		case "retargeted":
			summary.Retargeted++
		case "removed":
			summary.Removed++
		case "kept":
			summary.Kept++
		}
	}
	return RelinkResult{Changes: changes, Pending: pending, Summary: summary}, nil
}
