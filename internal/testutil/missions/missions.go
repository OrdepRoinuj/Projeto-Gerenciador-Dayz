// Package missions entrega aos testes os arquivos de missoes reais (vanilla e mods) de pastas
// locais listadas em ORD_TEST_MISSIONS (separadas por ";"). Esses arquivos tem direitos de
// terceiros e nao entram no repositorio; sem a variavel os testes que dependem deles sao pulados.
package missions

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Env e a variavel com as pastas.
const Env = "ORD_TEST_MISSIONS"

// Files devolve os arquivos com a extensao (ex.: ".xml") sob as pastas de ORD_TEST_MISSIONS,
// ignorando arquivos acima de 16 MB.
func Files(t *testing.T, ext string) []string {
	t.Helper()
	roots := os.Getenv(Env)
	if roots == "" {
		t.Skipf("%s nao definida: sem missoes locais para o teste byte a byte", Env)
	}
	var out []string
	for _, root := range strings.Split(roots, ";") {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(p), ext) {
				return nil
			}
			if info, err := d.Info(); err == nil && info.Size() <= 16<<20 {
				out = append(out, p)
			}
			return nil
		})
	}
	if len(out) == 0 {
		t.Skipf("nenhum arquivo %s em %s", ext, roots)
	}
	return out
}
