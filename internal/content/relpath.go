// Package content e o Editor de Conteudo [F3] (spec §13): rascunho, validacao de caminhos e,
// nas fatias seguintes, publicacao com diario, validador e catalogo.
package content

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
)

var (
	reserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\..*)?$`)
	shortNm  = regexp.MustCompile(`~[0-9]`)
)

// ErrBadPath e devolvido para caminhos recusados (exit 2).
var ErrBadPath = errors.New("content: caminho invalido")

func bad(format string, a ...any) error {
	return cli.WithCode(cli.ExitUsage, fmt.Errorf("%w: %s", ErrBadPath, fmt.Sprintf(format, a...)))
}

// CleanRelPath valida um caminho relativo a pasta da missao (spec §13.3) e devolve a chave usada
// no rascunho: separador "/", sem "..", "\", absolutos, drive, ADS (":"), nomes reservados do
// Windows, segmentos terminados em ponto ou espaco, nomes curtos 8.3 (~digito) e caracteres de
// controle ou <>"|?*. Em hosts Windows a chave fica em minusculas (o NTFS nao diferencia).
func CleanRelPath(p string) (string, error) {
	return cleanRelPath(p, runtime.GOOS == "windows")
}

func cleanRelPath(p string, windows bool) (string, error) {
	if p == "" {
		return "", bad("vazio")
	}
	if strings.ContainsRune(p, '\\') {
		return "", bad("use '/' como separador: %q", p)
	}
	if strings.HasPrefix(p, "/") {
		return "", bad("caminho absoluto: %q", p)
	}
	if strings.ContainsRune(p, ':') {
		return "", bad("':' (drive ou alternate data stream): %q", p)
	}
	segs := strings.Split(p, "/")
	first := strings.ToLower(segs[0])
	if first == "profiles" || strings.HasPrefix(first, "storage_") {
		return "", bad("pasta protegida nao permitida: %q", segs[0])
	}
	for _, seg := range segs {
		switch {
		case seg == "" || seg == ".":
			return "", bad("segmento vazio: %q", p)
		case seg == "..":
			return "", bad("'..' nao e permitido: %q", p)
		case strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " "):
			return "", bad("segmento terminado em ponto ou espaco: %q", seg)
		case reserved.MatchString(seg):
			return "", bad("nome reservado do Windows: %q", seg)
		case shortNm.MatchString(seg):
			return "", bad("nome curto 8.3 (~digito): %q", seg)
		}
		for _, r := range seg {
			if r < 0x20 || r == 0x7f || strings.ContainsRune(`<>"|?*`, r) {
				return "", bad("caractere proibido em %q", seg)
			}
		}
	}
	if windows {
		return strings.ToLower(p), nil
	}
	return p, nil
}

// Resolve devolve o caminho de rel dentro de missionDir e confere que ele continua estritamente
// dentro da pasta da missao. Nenhum segmento existente do caminho pode ser junction ou symlink:
// no Windows o filepath.EvalSymlinks nao segue junctions (pontos de montagem), entao uma junction
// para fora da missao passaria despercebida; missoes legitimas nao tem links. O arquivo pode nao
// existir (arquivo novo em pasta nova).
func Resolve(missionDir, rel string) (string, error) {
	if _, err := CleanRelPath(rel); err != nil {
		return "", err
	}
	base, err := filepath.EvalSymlinks(missionDir)
	if err != nil {
		return "", fmt.Errorf("content: pasta da missao %s: %w", missionDir, err)
	}
	base, err = filepath.Abs(base)
	if err != nil {
		return "", err
	}
	target := filepath.Join(base, filepath.FromSlash(rel))
	if !within(base, target) {
		return "", bad("%q sai da pasta da missao", rel)
	}
	cur := base
	for _, seg := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			break // daqui para frente nada existe: arquivo ou pasta nova
		}
		if err != nil {
			return "", err
		}
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || depot.IsJunction(cur) {
			return "", bad("%q passa por um link (junction ou symlink) na pasta da missao", rel)
		}
	}
	return target, nil
}

func within(base, p string) bool {
	rel, err := filepath.Rel(base, p)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
