// Package logtail le e acompanha os logs da instancia em profiles/ (spec §3.1: a unica fonte de
// console, ja que o stdout do processo vai para NUL). Nesta fase o acompanhamento e por polling;
// fsnotify entra como otimizacao.
package logtail

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Patterns mapeia o tipo de log ao padrao de arquivo.
var Patterns = map[string]string{
	"rpt":    "*.RPT",
	"script": "script_*.log",
	"crash":  "crash_*.log",
	"adm":    "*.ADM",
}

// Newest devolve o arquivo mais recente do tipo.
func Newest(dir, kind string) (string, error) {
	pat, ok := Patterns[strings.ToLower(kind)]
	if !ok {
		return "", fmt.Errorf("tipo de log %q (use rpt, script, crash ou adm)", kind)
	}
	files, _ := filepath.Glob(filepath.Join(dir, pat))
	if len(files) == 0 {
		return "", os.ErrNotExist
	}
	slices.SortFunc(files, func(a, b string) int {
		ia, ea := os.Stat(a)
		ib, eb := os.Stat(b)
		if ea != nil || eb != nil {
			return strings.Compare(a, b)
		}
		return ia.ModTime().Compare(ib.ModTime())
	})
	return files[len(files)-1], nil
}

// Tail devolve as ultimas n linhas do arquivo e o tamanho lido (offset para Follow).
func Tail(path string, n int) ([]byte, int64, error) {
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
	chunk := int64(64 * 1024)
	var buf []byte
	for off := size; ; {
		start := max(off-chunk, 0)
		part := make([]byte, off-start)
		if _, err := f.ReadAt(part, start); err != nil && err != io.EOF {
			return nil, 0, err
		}
		buf = append(part, buf...)
		if bytes.Count(buf, []byte("\n")) > n || start == 0 {
			break
		}
		off = start
	}
	lines := bytes.Split(bytes.TrimRight(buf, "\r\n"), []byte("\n"))
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	out := bytes.Join(lines, []byte("\n"))
	if len(out) > 0 {
		out = append(out, '\n')
	}
	return out, size, nil
}

// Follow escreve em w o que for acrescentado ao arquivo a partir de offset; quando um arquivo mais
// novo do mesmo tipo aparece (o servidor reiniciou), passa para ele. Termina com ctx.
func Follow(ctx context.Context, dir, kind, path string, offset int64, w io.Writer, flush func(), poll time.Duration) error {
	if poll <= 0 {
		poll = 500 * time.Millisecond
	}
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		if newest, err := Newest(dir, kind); err == nil && newest != path {
			path, offset = newest, 0
			fmt.Fprintf(w, "==> %s <==\n", filepath.Base(path))
		}
		st, err := os.Stat(path)
		if err != nil {
			continue
		}
		if st.Size() < offset {
			offset = 0 // truncado
		}
		if st.Size() == offset {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		_, err = f.Seek(offset, io.SeekStart)
		if err == nil {
			var n int64
			n, err = io.Copy(w, io.LimitReader(f, st.Size()-offset))
			offset += n
		}
		_ = f.Close()
		if err != nil {
			return err
		}
		if flush != nil {
			flush()
		}
	}
}
