//go:build windows

package api

import (
	"context"
	"net"

	"github.com/Microsoft/go-winio"
)

// DefaultPipe e o endpoint local do daemon (spec §3.4).
const DefaultPipe = `\\.\pipe\ordd`

// pipeSDDL restringe o pipe a Administrators (BA), SYSTEM (SY) e ao dono do processo do daemon (OW),
// que no servico e a conta virtual NT SERVICE\ToxicLoopZDaemon. Sem acesso para outros usuarios.
const pipeSDDL = "D:P(A;;GA;;;BA)(A;;GA;;;SY)(A;;GA;;;OW)"

// Listen abre o Named Pipe com a ACL restrita.
func Listen(name string) (net.Listener, error) {
	return winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: pipeSDDL, InputBufferSize: 64 * 1024, OutputBufferSize: 64 * 1024})
}

func dialPipe(ctx context.Context, name string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, name)
}
