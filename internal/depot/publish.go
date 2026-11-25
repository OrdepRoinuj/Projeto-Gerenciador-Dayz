package depot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// BiKey e uma chave indexada de uma versao (mod_versions.bikeys_json).
type BiKey struct {
	File   string `json:"file"`   // nome do arquivo, ex.: cf.bikey
	Rel    string `json:"rel"`    // caminho relativo dentro da versao
	SHA256 string `json:"sha256"` // hash do conteudo
}

// Published descreve uma versao publicada no deposito.
type Published struct {
	Path        string
	SizeBytes   int64
	ContentHash string
	BiKeys      []BiKey
	Existed     bool // a versao ja estava publicada (idempotente)
}

// Publish copia src para <depot>/mods/<id>/<versao>/ por copia + rename atomico (spec §4.3).
// Hardlinks sao proibidos (S-5): o SteamCMD pode reescrever arquivos do cache no lugar.
// Versoes publicadas sao imutaveis: se o destino ja existe, nada e copiado.
func Publish(depotDir, workshopID, version, src string) (Published, error) {
	if strings.ContainsAny(workshopID, `\/:`) || strings.ContainsAny(version, `\/:`) || version == "" {
		return Published{}, fmt.Errorf("depot: identificador invalido %s/%s", workshopID, version)
	}
	dst := VersionDir(depotDir, workshopID, version)
	if st, err := os.Stat(dst); err == nil && st.IsDir() {
		p, err := Inspect(dst)
		p.Existed = true
		return p, err
	}
	if st, err := os.Stat(src); err != nil || !st.IsDir() {
		return Published{}, fmt.Errorf("depot: origem %s inexistente", src)
	}
	tmp := dst + ".tmp"
	_ = os.RemoveAll(tmp) // sobra de uma publicacao interrompida
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return Published{}, err
	}
	if err := copyTree(src, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return Published{}, fmt.Errorf("depot: copiando %s: %w", src, err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.RemoveAll(tmp)
		return Published{}, fmt.Errorf("depot: publicando %s: %w", dst, err)
	}
	return Inspect(dst)
}

// Inspect calcula tamanho, hash de conteudo e as .bikey de uma versao publicada.
func Inspect(dir string) (Published, error) {
	hash, size, err := treeHash(dir)
	if err != nil {
		return Published{}, err
	}
	keys, err := indexBiKeys(dir)
	if err != nil {
		return Published{}, err
	}
	return Published{Path: dir, SizeBytes: size, ContentHash: hash, BiKeys: keys}, nil
}

// TreeHash resume o conteudo de uma pasta: SHA-256 de (caminho relativo em minusculas, SHA-256 do arquivo).
func TreeHash(dir string) (string, error) {
	h, _, err := treeHash(dir)
	return h, err
}

func treeHash(dir string) (string, int64, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(dir, path)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return "", 0, err
	}
	slices.SortFunc(files, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	h := sha256.New()
	var size int64
	for _, rel := range files {
		sum, n, err := fileHash(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return "", 0, err
		}
		size += n
		fmt.Fprintf(h, "%s\x00%s\n", strings.ToLower(rel), sum)
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

func fileHash(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// indexBiKeys acha as .bikey dentro de pastas "keys" ou "key" (sem diferenciar maiusculas, spec §4.7).
func indexBiKeys(dir string) ([]BiKey, error) {
	var out []BiKey
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(d.Name()), ".bikey") {
			return nil
		}
		parent := strings.ToLower(filepath.Base(filepath.Dir(path)))
		if parent != "keys" && parent != "key" {
			return nil
		}
		sum, _, err := fileHash(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		out = append(out, BiKey{File: d.Name(), Rel: filepath.ToSlash(rel), SHA256: sum})
		return nil
	})
	if out == nil {
		out = []BiKey{}
	}
	return out, err
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return errors.New("links simbolicos nao sao aceitos em mods: " + rel)
		}
		return copyFile(path, target)
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// LocalVersion devolve a versao de um mod local: "sha256-<hash do conteudo>" (spec §4.3).
func LocalVersion(dir string) (string, error) {
	h, err := TreeHash(dir)
	if err != nil {
		return "", err
	}
	return "sha256-" + h[:16], nil
}
