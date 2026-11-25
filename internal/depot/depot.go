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
	Link   string
	Action string // created, retargeted, removed, kept
	Target string
}

// Relink alinha as junctions server/@<id> com o banco: cria as que faltam, corrige as que apontam
// para outra versao e remove as de mods que sairam da instancia. So mexe em junctions; uma pasta
// comum chamada @<id> que colida com um mod gerenciado e erro (alguem copiou o mod a mao).
// Deve rodar com a instancia parada (spec §4.3: troca de versao so com o processo parado).
func Relink(serverDir, depotDir string, mods []ModLink) ([]Change, error) {
	want := map[string]string{}
	for _, m := range mods {
		if m.ActiveVersion == "" {
			return nil, fmt.Errorf("depot: mod %s ainda nao tem versao baixada", m.WorkshopID)
		}
		if strings.ContainsAny(m.WorkshopID, `\/:`) || strings.ContainsAny(m.ActiveVersion, `\/:`) {
			return nil, fmt.Errorf("depot: identificador invalido %s/%s", m.WorkshopID, m.ActiveVersion)
		}
		target := VersionDir(depotDir, m.WorkshopID, m.ActiveVersion)
		if st, err := os.Stat(target); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("depot: versao %s de %s ausente no deposito (%s)", m.ActiveVersion, m.WorkshopID, target)
		}
		want[strings.ToLower("@"+m.WorkshopID)] = target
	}

	var changes []Change
	entries, err := os.ReadDir(serverDir)
	if err != nil {
		return nil, fmt.Errorf("depot: lendo %s: %w", serverDir, err)
	}
	have := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "@") {
			continue
		}
		link := filepath.Join(serverDir, name)
		key := strings.ToLower(name)
		target, wanted := want[key]
		if !IsJunction(link) {
			if wanted {
				return nil, fmt.Errorf("depot: %s e uma pasta comum, nao uma junction; remova-a para o ToxicLoopZ gerenciar o mod", link)
			}
			continue // pasta manual que nao pertence ao ToxicLoopZ
		}
		cur, err := ReadJunction(link)
		if err != nil {
			return nil, err
		}
		switch {
		case !wanted:
			if err := RemoveJunction(link); err != nil {
				return nil, err
			}
			changes = append(changes, Change{Link: link, Action: "removed", Target: cur})
		case !strings.EqualFold(filepath.Clean(cur), filepath.Clean(target)):
			if err := RemoveJunction(link); err != nil {
				return nil, err
			}
			if err := CreateJunction(link, target); err != nil {
				return nil, err
			}
			changes = append(changes, Change{Link: link, Action: "retargeted", Target: target})
			have[key] = true
		default:
			changes = append(changes, Change{Link: link, Action: "kept", Target: target})
			have[key] = true
		}
	}
	for _, m := range mods {
		key := strings.ToLower("@" + m.WorkshopID)
		if have[key] {
			continue
		}
		link := filepath.Join(serverDir, "@"+m.WorkshopID)
		if err := CreateJunction(link, want[key]); err != nil {
			return nil, err
		}
		changes = append(changes, Change{Link: link, Action: "created", Target: want[key]})
		have[key] = true
	}
	return changes, nil
}
