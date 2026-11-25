// Package cli guarda o que e comum aos comandos do ord e do ordd: codigos de saida (spec §6.4)
// e a traducao de erros para eles.
package cli

import (
	"errors"
	"fmt"
)

// Codigos de saida da spec §6.4.
const (
	ExitOK                = 0
	ExitError             = 1
	ExitUsage             = 2
	ExitConfig            = 3
	ExitDaemonUnreachable = 4
	ExitAuth              = 5
	ExitConflict          = 6
	ExitSteamCMD          = 7
	ExitShutdownTimeout   = 8
	ExitPrecondition      = 9
)

// CodedError associa um codigo de saida a um erro.
type CodedError struct {
	Code int
	Err  error
}

func (e *CodedError) Error() string { return e.Err.Error() }
func (e *CodedError) Unwrap() error { return e.Err }

// WithCode embrulha err com o codigo de saida informado.
func WithCode(code int, err error) error {
	if err == nil {
		return nil
	}
	return &CodedError{Code: code, Err: err}
}

// Codef cria um erro novo ja com codigo de saida.
func Codef(code int, format string, a ...any) error {
	return &CodedError{Code: code, Err: fmt.Errorf(format, a...)}
}

// Code devolve o codigo de saida de err: o de um *CodedError na cadeia, senao ExitError (1).
func Code(err error) int {
	if err == nil {
		return ExitOK
	}
	var e *CodedError
	if errors.As(err, &e) {
		return e.Code
	}
	return ExitError
}
