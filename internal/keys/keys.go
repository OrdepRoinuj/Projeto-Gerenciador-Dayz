// Package keys sincroniza server/keys/ a cada boot (spec §4.7).
package keys

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
)

// Source e uma .bikey a instalar e de onde ela veio (para nomear o conflito).
type Source struct {
	Origin string // ex.: "mod 1559212036" ou "keys_extra"
	Path   string // arquivo de origem
	File   string // nome final em server/keys
	SHA256 string // vazio = calcular
}

// ConflictError lista as origens de duas chaves com o mesmo nome e conteudos diferentes.
type ConflictError struct {
	File    string
	Origins []string
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("bikey_conflict: %s tem conteudos diferentes em %s", e.File, strings.Join(e.Origins, " e "))
}

// Sync deixa em keysDir exatamente dayz.bikey + as chaves pedidas + o conteudo de extraDir.
// Em conflito nao altera nada e devolve exit 6 com *ConflictError na cadeia.
func Sync(keysDir string, mods []Source, extraDir string) ([]string, error) {
	all := slices.Clone(mods)
	if entries, err := os.ReadDir(extraDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".bikey") {
				all = append(all, Source{Origin: "keys_extra", Path: filepath.Join(extraDir, e.Name()), File: e.Name()})
			}
		}
	}

	type pick struct {
		src  Source
		hash string
	}
	plan := map[string]pick{}
	for _, s := range all {
		if strings.EqualFold(s.File, "dayz.bikey") {
			continue // a chave oficial fica como esta
		}
		// O nome vem do conteudo do mod: nada de separadores ou "..", senao a copia sairia de server/keys.
		if s.File != filepath.Base(s.File) || strings.Contains(s.File, "..") || strings.ContainsAny(s.File, `/\:`) {
			return nil, fmt.Errorf("keys: nome de chave invalido %q (%s)", s.File, s.Origin)
		}
		h := s.SHA256
		if h == "" {
			var err error
			if h, err = hashFile(s.Path); err != nil {
				return nil, fmt.Errorf("keys: lendo %s: %w", s.Path, err)
			}
		}
		key := strings.ToLower(s.File)
		if prev, ok := plan[key]; ok {
			if prev.hash != h {
				return nil, cli.WithCode(cli.ExitConflict, &ConflictError{File: s.File, Origins: []string{prev.src.Origin, s.Origin}})
			}
			continue
		}
		plan[key] = pick{src: s, hash: h}
	}

	if err := os.MkdirAll(keysDir, 0o750); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(keysDir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || strings.EqualFold(e.Name(), "dayz.bikey") {
			continue
		}
		if err := os.Remove(filepath.Join(keysDir, e.Name())); err != nil {
			return nil, fmt.Errorf("keys: limpando %s: %w", e.Name(), err)
		}
	}
	var installed []string
	for _, p := range plan {
		if err := copyFile(p.src.Path, filepath.Join(keysDir, p.src.File)); err != nil {
			return nil, fmt.Errorf("keys: copiando %s: %w", p.src.File, err)
		}
		installed = append(installed, p.src.File)
	}
	slices.Sort(installed)
	return installed, nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o600) //nolint:gosec // dst = server/keys/<nome validado em Sync>
}
