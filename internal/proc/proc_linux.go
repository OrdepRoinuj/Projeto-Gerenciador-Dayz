//go:build linux

package proc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Process no Linux e lido pelo /proc (spec 14.1). O processo lancado pelo proprio daemon tem
// done/code (o daemon e o pai e colhe o zumbi); um processo reaberto depois de um restart do
// daemon e acompanhado por polling do /proc.
type Process struct {
	id   Identity
	done chan struct{}
	code uint32
}

// Identity devolve a tupla do processo.
func (p *Process) Identity() Identity { return p.id }

func procPath(pid int, name string) string { return "/proc/" + strconv.Itoa(pid) + "/" + name }

// readIdentity le a tupla de um PID; zumbi conta como processo que nao roda.
func readIdentity(pid int) (Identity, error) {
	data, err := os.ReadFile(procPath(pid, "stat"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Identity{}, ErrNotRunning
		}
		return Identity{}, fmt.Errorf("proc: lendo /proc/%d/stat: %w", pid, err)
	}
	st, err := parseStat(data)
	if err != nil {
		return Identity{}, err
	}
	if st.State == 'Z' || st.State == 'X' {
		return Identity{}, ErrNotRunning
	}
	boot, err := bootTime()
	if err != nil {
		return Identity{}, err
	}
	exe, err := ExePath(pid)
	if err != nil {
		return Identity{}, err
	}
	return Identity{PID: pid, StartedAt: startedAtMs(boot, st.StartTime), Exe: exe}, nil
}

func bootTime() (int64, error) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, fmt.Errorf("proc: lendo /proc/stat: %w", err)
	}
	return parseBootTime(data)
}

// Spawn lanca o processo destacado do daemon: sessao nova (setsid) e stdin/stdout/stderr em
// /dev/null, nunca pipes do daemon (spec §3.1). Serve para desenvolvimento e testes; o servico
// Linux lanca as instancias por unidades systemd (F4, fatia 2).
func Spawn(spec SpawnSpec) (*SpawnResult, error) {
	if spec.Exe == "" {
		return nil, errors.New("proc: executavel e obrigatorio")
	}
	envSrc := spec.Env
	if envSrc == nil {
		envSrc = os.Environ()
	}
	cmd := &exec.Cmd{
		Path:        spec.Exe,
		Args:        append([]string{spec.Exe}, spec.Args...),
		Dir:         spec.Dir,
		Env:         FilteredEnv(envSrc),
		SysProcAttr: &syscall.SysProcAttr{Setsid: true},
		// Stdin/Stdout/Stderr nil: o os/exec liga os tres a /dev/null
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("proc: iniciando %s: %w", spec.Exe, err)
	}
	pid := cmd.Process.Pid
	p := &Process{done: make(chan struct{})}
	go func() {
		// o daemon e o pai: colher o zumbi e guardar o codigo de saida
		_ = cmd.Wait()
		if cmd.ProcessState != nil {
			p.code = uint32(cmd.ProcessState.ExitCode()) // -1 (morto por sinal) vira 0xFFFFFFFF, como no Windows
		}
		close(p.done)
	}()
	if spec.Affinity != 0 {
		if err := setAffinity(pid, spec.Affinity); err != nil {
			_ = cmd.Process.Kill()
			return nil, err
		}
	}
	id, err := readIdentity(pid)
	if err != nil {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("proc: identidade do processo %d: %w", pid, err)
	}
	p.id = id
	return &SpawnResult{Process: p, BrokeAway: true}, nil
}

func setAffinity(pid int, mask uint64) error {
	var set unix.CPUSet
	for i := range 64 {
		if mask&(1<<i) != 0 {
			set.Set(i)
		}
	}
	if err := unix.SchedSetaffinity(pid, &set); err != nil {
		return fmt.Errorf("proc: sched_setaffinity(%d): %w", pid, err)
	}
	return nil
}

// Resume e no-op no Linux.
func (p *Process) Resume() error { return nil }

// FindByExe procura um processo vivo cujo executavel corresponda a exePath.
func FindByExe(exePath string) (*Process, error) {
	if exePath == "" {
		return nil, ErrNotRunning
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		cur, err := readIdentity(pid)
		if err == nil && SameExe(cur.Exe, exePath) {
			return &Process{id: cur}, nil
		}
	}
	return nil, ErrNotRunning
}

// Open reabre um processo pela tupla persistida. ErrNotRunning se o PID nao existe (ou e zumbi);
// ErrMismatch se o PID existe mas e outro processo.
func Open(id Identity) (*Process, error) {
	cur, err := readIdentity(id.PID)
	if err != nil {
		return nil, err
	}
	if !cur.Matches(id) {
		return nil, ErrMismatch
	}
	return &Process{id: cur}, nil
}

// ExePath devolve o executavel do PID (readlink /proc/<pid>/exe, sem " (deleted)").
func ExePath(pid int) (string, error) {
	link, err := os.Readlink(procPath(pid, "exe"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrNotRunning
		}
		return "", fmt.Errorf("proc: lendo /proc/%d/exe: %w", pid, err)
	}
	return cleanExe(link), nil
}

// Alive informa se o processo ainda roda (e ainda e o mesmo).
func (p *Process) Alive() bool {
	if p.done != nil {
		select {
		case <-p.done:
			return false
		default:
			return true
		}
	}
	cur, err := readIdentity(p.id.PID)
	return err == nil && cur.Matches(p.id)
}

// Wait espera o processo terminar ou ctx acabar. O codigo de saida so e conhecido quando o
// processo e filho do daemon; reaberto, devolve 0 (spec §5.5: nao classifique pelo codigo).
func (p *Process) Wait(ctx context.Context) (uint32, error) {
	if p.done != nil {
		select {
		case <-p.done:
			return p.code, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		if !p.Alive() {
			return 0, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-t.C:
		}
	}
}

// Kill encerra o processo a forca (SIGKILL), so se o PID ainda for o mesmo processo.
func (p *Process) Kill() error {
	if !p.Alive() {
		return nil
	}
	if err := unix.Kill(p.id.PID, unix.SIGKILL); err != nil && !errors.Is(err, unix.ESRCH) {
		return fmt.Errorf("proc: kill(%d): %w", p.id.PID, err)
	}
	return nil
}

// PrivateBytes devolve o RssAnon (spec §5.5.2).
func (p *Process) PrivateBytes() (uint64, error) {
	return privateBytesPID(p.id.PID)
}

// SelfPrivateBytes devolve o RssAnon do proprio processo atual (ex.: ordd).
func SelfPrivateBytes() (uint64, error) {
	return privateBytesPID(os.Getpid())
}

func privateBytesPID(pid int) (uint64, error) {
	data, err := os.ReadFile(procPath(pid, "status"))
	if err != nil {
		return 0, fmt.Errorf("proc: lendo /proc/%d/status: %w", pid, err)
	}
	return parseRssAnon(data)
}

// CPUTime devolve o tempo de CPU acumulado (utime + stime).
func (p *Process) CPUTime() (time.Duration, error) {
	data, err := os.ReadFile(procPath(p.id.PID, "stat"))
	if err != nil {
		return 0, fmt.Errorf("proc: lendo /proc/%d/stat: %w", p.id.PID, err)
	}
	st, err := parseStat(data)
	if err != nil {
		return 0, err
	}
	return time.Duration(st.UTime+st.STime) * (time.Second / clkTck), nil
}

// Affinity devolve a mascara de CPU atual (CPUs 0..63).
func (p *Process) Affinity() (uint64, error) {
	var set unix.CPUSet
	if err := unix.SchedGetaffinity(p.id.PID, &set); err != nil {
		return 0, fmt.Errorf("proc: sched_getaffinity(%d): %w", p.id.PID, err)
	}
	var mask uint64
	for i := range 64 {
		if set.IsSet(i) {
			mask |= 1 << i
		}
	}
	return mask, nil
}

// Close nao tem o que liberar no Linux. O processo continua rodando.
func (p *Process) Close() {}

// SameExe compara caminhos de executavel; no Linux maiusculas importam.
func SameExe(a, b string) bool { return a == b }
