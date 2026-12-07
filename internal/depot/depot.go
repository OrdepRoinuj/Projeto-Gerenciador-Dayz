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
	ActiveVersion string // vazio = ainda nao baixado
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

	want := map[string]string{}
	orderedWanted := make([]ModLink, 0, len(mods))
	pending := make([]PendingMod, 0)

	for _, m := range mods {
		if !validateSegment(m.WorkshopID) {
			return RelinkResult{}, fmt.Errorf("depot: identificador invalido %q", m.WorkshopID)
		}
		linkCandidate := filepath.Join(absServer, "@"+m.WorkshopID)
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
		want[strings.ToLower("@"+m.WorkshopID)] = target
		orderedWanted = append(orderedWanted, m)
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
	for _, m := range orderedWanted {
		key := strings.ToLower("@" + m.WorkshopID)
		if have[key] {
			continue
		}
		link := filepath.Join(absServer, "@"+m.WorkshopID)
		if err := CreateJunction(link, want[key]); err != nil {
			return RelinkResult{}, err
		}
		changes = append(changes, Change{Link: link, Action: "created", Target: want[key]})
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
