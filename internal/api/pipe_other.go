//go:build !windows

package api

import (
	"context"
	"net"
	"os"
	"path/filepath"
)

// DefaultPipe no Linux (F4) e o Unix Socket do daemon.
const DefaultPipe = "/run/ord/ordd.sock"

// Listen abre o Unix Socket com permissao 0660 (grupo ord).
func Listen(name string) (net.Listener, error) {
	_ = os.MkdirAll(filepath.Dir(name), 0o750)
	_ = os.Remove(name)
	ln, err := net.Listen("unix", name)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(name, 0o660) //nolint:gosec // socket: o grupo ord precisa de escrita para conectar
	return ln, nil
}

func dialPipe(ctx context.Context, name string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", name)
}
