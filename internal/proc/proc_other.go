//go:build !windows && !linux

package proc

import (
	"context"
	"time"
)

// Process existe nas plataformas sem suporte (ex.: macOS de desenvolvimento) so para o pacote compilar.
type Process struct{ id Identity }

func (p *Process) Identity() Identity                   { return p.id }
func Spawn(SpawnSpec) (*SpawnResult, error)             { return nil, ErrUnsupported }
func (p *Process) Resume() error                        { return nil }
func Open(Identity) (*Process, error)                   { return nil, ErrUnsupported }
func FindByExe(string) (*Process, error)                { return nil, ErrUnsupported }
func ExePath(int) (string, error)                       { return "", ErrUnsupported }
func (p *Process) Alive() bool                          { return false }
func (p *Process) Wait(context.Context) (uint32, error) { return 0, ErrUnsupported }
func (p *Process) Kill() error                          { return ErrUnsupported }
func (p *Process) PrivateBytes() (uint64, error)        { return 0, ErrUnsupported }
func SelfPrivateBytes() (uint64, error)                 { return 0, ErrUnsupported }
func (p *Process) CPUTime() (time.Duration, error)      { return 0, ErrUnsupported }
func (p *Process) Affinity() (uint64, error)            { return 0, ErrUnsupported }
func (p *Process) Close()                               {}
func SameExe(a, b string) bool                          { return a == b }
