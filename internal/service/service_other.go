//go:build !windows

// Package service: no Linux (F4) o daemon roda como unidade systemd, sem integracao propria aqui.
package service

import (
	"context"
	"errors"
	"os"
	"time"
)

const (
	Name               = "ToxicLoopZDaemon"
	DefaultStopTimeout = 20 * time.Second
	RestartSelfTimeout = 120 * time.Second
)

var errUnsupported = errors.New("service: so no Windows nesta fase")

// ErrAlreadyInstalled indica que o servico ja existe.
var ErrAlreadyInstalled = errors.New("service: ja esta instalado")

type Body func(ctx context.Context) error
type PreShutdown func(ctx context.Context)

type RunOptions struct {
	Body          Body
	Drain         func()
	PreShutdown   PreShutdown
	Timeout       time.Duration
	StopTimeout   time.Duration
	OnStopTimeout func()
}

type Status struct {
	Installed   bool
	State       string
	StartType   string
	Account     string
	Binary      string
	Preshutdown time.Duration
}

func IsService() (bool, error)                              { return false, nil }
func Run(Body, PreShutdown, time.Duration, ...func()) error { return errUnsupported }
func RunWithOptions(RunOptions) error                       { return errUnsupported }
func Install(string, []string, time.Duration) error         { return errUnsupported }
func Uninstall() error                                      { return errUnsupported }
func Stop() error                                           { return errUnsupported }
func RestartSelf(int) error                                 { return errUnsupported }
func Query() (Status, error)                                { return Status{}, errUnsupported }
func Executable() (string, error)                           { return os.Executable() }
