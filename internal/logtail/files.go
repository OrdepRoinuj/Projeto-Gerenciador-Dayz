package logtail

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrInvalidLogFile indica nome/extensao recusado ou tentativa de sair de profiles/.
var ErrInvalidLogFile = errors.New("logtail: arquivo de log invalido")

// FileInfo descreve um arquivo historico de log em profiles/ (somente leitura).
type FileInfo struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"` // rpt | script | crash | adm | log
	Size       int64  `json:"size"`
	ModifiedAt int64  `json:"modified_at"`
}

// allowedExt restringe estritamente a extensoes de log; nunca expoe JSONs de mods em profiles/.
func allowedExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".rpt", ".log", ".adm":
		return true
	default:
		return false
	}
}

func kindOfName(name string) string {
	low := strings.ToLower(name)
	switch {
	case strings.HasSuffix(low, ".rpt"):
		return "rpt"
	case strings.HasSuffix(low, ".adm"):
		return "adm"
	case strings.HasPrefix(low, "script_") && strings.HasSuffix(low, ".log"):
		return "script"
	case strings.HasPrefix(low, "crash_") && strings.HasSuffix(low, ".log"):
		return "crash"
	default:
		return "log"
	}
}

// SafeFilePath valida o nome do arquivo dentro de dir (profiles/), exigindo extensao .rpt/.log/.adm,
// proibindo "..", separadores de caminho, ADS (:) e recusando symlinks/junctions.
func SafeFilePath(dir, name string) (string, error) {
	if name == "" || name == "." || name == ".." {
		return "", ErrInvalidLogFile
	}
	if strings.ContainsAny(name, `/\:`) || strings.Contains(name, "..") {
		return "", ErrInvalidLogFile
	}
	if !allowedExt(name) {
		return "", fmt.Errorf("%w: extensao nao permitida (%s)", ErrInvalidLogFile, filepath.Ext(name))
	}
	full := filepath.Join(dir, name)
	fi, err := os.Lstat(full)
	if err != nil {
		return "", err
	}
	// Recusa diretorios, symlinks e reparse points (junctions no Windows aparecem como ModeSymlink ou ModeIrregular).
	if fi.IsDir() || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: arquivo nao regular ou link", ErrInvalidLogFile)
	}
	return full, nil
}

// ListFiles lista arquivos regulares permitidos (.rpt, .log, .adm) diretamente em profiles/,
// ordenados do mais recente para o mais antigo. Ignora JSONs, subpastas e symlinks/junctions.
func ListFiles(dir string) ([]FileInfo, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []FileInfo{}, nil
		}
		return nil, err
	}
	out := make([]FileInfo, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if !allowedExt(name) {
			continue
		}
		fi, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || fi.IsDir() || !fi.Mode().IsRegular() {
			continue
		}
		out = append(out, FileInfo{
			Name:       name,
			Kind:       kindOfName(name),
			Size:       fi.Size(),
			ModifiedAt: fi.ModTime().UnixMilli(),
		})
	}
	slices.SortFunc(out, func(a, b FileInfo) int {
		if a.ModifiedAt != b.ModifiedAt {
			if a.ModifiedAt > b.ModifiedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(b.Name, a.Name)
	})
	return out, nil
}

// TailLimit devolve no maximo maxLines linhas e maxBytes bytes do final do arquivo, alem do offset atual.
func TailLimit(path string, maxLines, maxBytes int) ([]byte, int64, error) {
	if maxLines <= 0 {
		maxLines = 300
	}
	if maxBytes <= 0 {
		maxBytes = 64 * 1024
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	size := st.Size()
	start := max(size-int64(maxBytes), 0)
	buf := make([]byte, size-start)
	if len(buf) > 0 {
		if _, err := f.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
			return nil, 0, err
		}
	}
	if start > 0 {
		// Descarta a primeira linha potencialmente cortada no meio do corte por maxBytes.
		if idx := bytes.IndexByte(buf, '\n'); idx >= 0 {
			buf = buf[idx+1:]
		}
	}
	lines := bytes.Split(bytes.TrimRight(buf, "\r\n"), []byte("\n"))
	if len(lines) == 1 && len(lines[0]) == 0 {
		return nil, size, nil
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	out := bytes.Join(lines, []byte("\n"))
	if len(out) > 0 {
		out = append(out, '\n')
	}
	return out, size, nil
}
