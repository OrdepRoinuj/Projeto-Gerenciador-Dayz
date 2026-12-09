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
	// ErrUnsupported e devolvido nas plataformas sem implementacao (so Windows e Linux sao suportados).
	ErrUnsupported = errors.New("proc: plataforma nao suportada")
)

// Identity e a tupla persistida em instances (pid, pid_started_at, pid_executable_path).
type Identity struct {
	PID       int
	StartedAt int64 // epoch ms UTC da criacao do processo
	Exe       string
}

// Matches compara duas identidades: o caminho do executavel do jeito do sistema de arquivos
// (SameExe) e o inicio com tolerancia de 1 ms por arredondamento.
func (a Identity) Matches(b Identity) bool {
	d := a.StartedAt - b.StartedAt
	return a.PID == b.PID && d >= -1 && d <= 1 && SameExe(a.Exe, b.Exe)
}

// SpawnSpec descreve o processo a lancar.
type SpawnSpec struct {
	Exe         string   // caminho absoluto do executavel
	CommandLine string   // linha completa (gamecfg.Command.CommandLine), com o executavel entre aspas (Windows)
	Args        []string // argumentos sem o executavel (gamecfg.Command.Args), usados no Linux
	Dir         string   // working directory
	Env         []string // ambiente explicito; nil usa os.Environ(); todas as variaveis ORD_* sao sempre removidas
	Affinity    uint64   // mascara de CPU; 0 = nao altera
	Suspended   bool     // cria com CREATE_SUSPENDED no Windows; chame Process.Resume apos persistir o PID (C10)
}

// FilteredEnv devolve uma copia de environ removendo todas as variaveis cujo nome comece com
// "ORD_" (case-insensitive), preservando variaveis de sistema (PATH, SystemRoot, etc.) para
// evitar vazamento de segredos do daemon para processos filhos (ADR-05).
func FilteredEnv(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if len(name) >= 4 && strings.EqualFold(name[:4], "ORD_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// SpawnResult traz a identidade e se o processo saiu do Job Object do daemon.
type SpawnResult struct {
	Process *Process
	// BrokeAway e false quando o daemon esta num Job que nao permite breakaway (comum ao rodar
	// a partir de um terminal ou IDE). Nesse caso a instancia pode morrer junto com o Job:
	// aceitavel em desenvolvimento, nunca no servico.
	BrokeAway bool
}
