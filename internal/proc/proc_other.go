//go:build !windows

package proc

import (
	"context"
	"strings"
	"time"
)

// Process existe fora do Windows so para o pacote compilar; no Linux (F4) as instancias
// rodam em unidades systemd e o PID vem de MainPID.
type Process struct{ id Identity }

func (p *Process) Identity() Identity                   { return p.id }
func Spawn(SpawnSpec) (*SpawnResult, error)             { return nil, ErrUnsupported }
func Open(Identity) (*Process, error)                   { return nil, ErrUnsupported }
func ExePath(int) (string, error)                       { return "", ErrUnsupported }
func (p *Process) Alive() bool                          { return false }
func (p *Process) Wait(context.Context) (uint32, error) { return 0, ErrUnsupported }
func (p *Process) Kill() error                          { return ErrUnsupported }
func (p *Process) PrivateBytes() (uint64, error)        { return 0, ErrUnsupported }
func (p *Process) CPUTime() (time.Duration, error)      { return 0, ErrUnsupported }
func (p *Process) Affinity() (uint64, error)            { return 0, ErrUnsupported }
func (p *Process) Close()                               {}
func SameExe(a, b string) bool                          { return strings.EqualFold(a, b) }
