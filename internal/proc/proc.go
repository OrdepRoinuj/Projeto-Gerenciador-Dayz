// Package proc lanca e reidentifica processos de instancias sem vincula-los ao daemon (spec §3.1).
//
// Um processo e identificado pela tupla (PID, inicio, executavel). O PID sozinho nao basta:
// o Windows recicla PIDs, e sinalizar um PID reciclado mataria um processo alheio (T-2).
package proc

import (
	"errors"
	"strings"
)

var (
	// ErrNotRunning indica que nao ha processo vivo com aquele PID.
	ErrNotRunning = errors.New("proc: processo nao esta rodando")
	// ErrMismatch indica PID vivo, mas com inicio ou executavel diferentes: PID reciclado.
	ErrMismatch = errors.New("proc: PID pertence a outro processo (inicio ou executavel divergem)")
	// ErrUnsupported e devolvido fora do Windows nesta fase (Linux usa systemd na F4).
	ErrUnsupported = errors.New("proc: plataforma nao suportada")
)

// Identity e a tupla persistida em instances (pid, pid_started_at, pid_executable_path).
type Identity struct {
	PID       int
	StartedAt int64 // epoch ms UTC da criacao do processo
	Exe       string
}

// Matches compara duas identidades; o caminho do executavel e comparado sem diferenciar maiusculas
// (NTFS) e o inicio com tolerancia de 1 ms por arredondamento.
func (a Identity) Matches(b Identity) bool {
	d := a.StartedAt - b.StartedAt
	return a.PID == b.PID && d >= -1 && d <= 1 && strings.EqualFold(a.Exe, b.Exe)
}

// SpawnSpec descreve o processo a lancar.
type SpawnSpec struct {
	Exe         string // caminho absoluto do executavel
	CommandLine string // linha completa (gamecfg.Command.CommandLine), com o executavel entre aspas
	Dir         string // working directory
	Affinity    uint64 // mascara de CPU; 0 = nao altera
}

// SpawnResult traz a identidade e se o processo saiu do Job Object do daemon.
type SpawnResult struct {
	Process *Process
	// BrokeAway e false quando o daemon esta num Job que nao permite breakaway (comum ao rodar
	// a partir de um terminal ou IDE). Nesse caso a instancia pode morrer junto com o Job:
	// aceitavel em desenvolvimento, nunca no servico.
	BrokeAway bool
}
