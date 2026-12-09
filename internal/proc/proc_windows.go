//go:build windows

package proc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const stillActive = 259 // STILL_ACTIVE

var (
	kernel32                    = windows.NewLazySystemDLL("kernel32.dll")
	procSetProcessAffinityMask  = kernel32.NewProc("SetProcessAffinityMask")
	procGetProcessAffinityMask  = kernel32.NewProc("GetProcessAffinityMask")
	procK32GetProcessMemoryInfo = kernel32.NewProc("K32GetProcessMemoryInfo")

	openProcessFn = windows.OpenProcess // substituivel em testes (C9)
)

// Process e um handle aberto para um processo identificado.
type Process struct {
	h  windows.Handle
	th windows.Handle // handle da thread principal quando criado com CREATE_SUSPENDED (C10)
	id Identity
}

// Identity devolve a tupla do processo.
func (p *Process) Identity() Identity { return p.id }

// Spawn lanca o processo destacado do daemon: DETACHED_PROCESS, novo grupo, fora do Job do daemon,
// sem janela de console e com stdin/stdout/stderr em NUL (nunca pipes do daemon, spec §3.1).
// So o handle do NUL e herdado (PROC_THREAD_ATTRIBUTE_HANDLE_LIST).
func Spawn(spec SpawnSpec) (*SpawnResult, error) {
	if spec.Exe == "" || spec.CommandLine == "" {
		return nil, errors.New("proc: executavel e linha de comando sao obrigatorios")
	}
	sa := &windows.SecurityAttributes{InheritHandle: 1}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	nul, err := windows.CreateFile(windows.StringToUTF16Ptr("NUL"),
		windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		sa, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("proc: abrindo NUL: %w", err)
	}
	defer func() { _ = windows.CloseHandle(nul) }()

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, fmt.Errorf("proc: lista de atributos: %w", err)
	}
	defer attrs.Delete()
	inherit := []windows.Handle{nul}
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&inherit[0]), uintptr(len(inherit))*unsafe.Sizeof(inherit[0])); err != nil {
		return nil, fmt.Errorf("proc: lista de handles herdados: %w", err)
	}

	si := &windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Flags:     windows.STARTF_USESTDHANDLES,
			StdInput:  nul,
			StdOutput: nul,
			StdErr:    nul,
		},
		ProcThreadAttributeList: attrs.List(),
	}
	si.Cb = uint32(unsafe.Sizeof(*si))

	exe, err := windows.UTF16PtrFromString(spec.Exe)
	if err != nil {
		return nil, fmt.Errorf("proc: executavel: %w", err)
	}
	cmdline, err := windows.UTF16PtrFromString(spec.CommandLine)
	if err != nil {
		return nil, fmt.Errorf("proc: linha de comando: %w", err)
	}
	var dir *uint16
	if spec.Dir != "" {
		if dir, err = windows.UTF16PtrFromString(spec.Dir); err != nil {
			return nil, fmt.Errorf("proc: diretorio: %w", err)
		}
	}

	envSrc := spec.Env
	if envSrc == nil {
		envSrc = os.Environ()
	}
	envBlock, err := createEnvBlock(FilteredEnv(envSrc))
	if err != nil {
		return nil, err
	}

	base := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW |
		windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	if spec.Suspended {
		base |= windows.CREATE_SUSPENDED
	}
	var pi windows.ProcessInformation
	brokeAway := true
	err = windows.CreateProcess(exe, cmdline, nil, nil, true, base|windows.CREATE_BREAKAWAY_FROM_JOB, envBlock, dir, &si.StartupInfo, &pi)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		// O Job do daemon nao permite breakaway. Tenta sem; o chamador decide se aceita.
		brokeAway = false
		err = windows.CreateProcess(exe, cmdline, nil, nil, true, base, envBlock, dir, &si.StartupInfo, &pi)
	}
	if err != nil {
		return nil, fmt.Errorf("proc: CreateProcess %s: %w", spec.Exe, err)
	}
	var th windows.Handle
	if spec.Suspended {
		th = pi.Thread
	} else {
		_ = windows.CloseHandle(pi.Thread)
	}

	p := &Process{h: pi.Process, th: th}
	if spec.Affinity != 0 {
		if r, _, e := procSetProcessAffinityMask.Call(uintptr(pi.Process), uintptr(spec.Affinity)); r == 0 {
			_ = windows.TerminateProcess(pi.Process, 1)
			p.Close()
			return nil, fmt.Errorf("proc: SetProcessAffinityMask 0x%X: %w", spec.Affinity, e)
		}
	}
	id, err := identityOf(pi.Process, int(pi.ProcessId))
	if err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		p.Close()
		return nil, err
	}
	p.id = id
	return &SpawnResult{Process: p, BrokeAway: brokeAway}, nil
}

func identityOf(h windows.Handle, pid int) (Identity, error) {
	var created, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exit, &kernel, &user); err != nil {
		return Identity{}, fmt.Errorf("proc: GetProcessTimes(%d): %w", pid, err)
	}
	exe, err := imagePath(h)
	if err != nil {
		return Identity{}, fmt.Errorf("proc: caminho do executavel de %d: %w", pid, err)
	}
	return Identity{PID: pid, StartedAt: created.Nanoseconds() / int64(time.Millisecond), Exe: exe}, nil
}

func imagePath(h windows.Handle) (string, error) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}

const openAccess = windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE | windows.PROCESS_TERMINATE

// Resume libera a thread principal de um processo criado com SpawnSpec.Suspended (C10).
func (p *Process) Resume() error {
	if p.th == 0 {
		return nil
	}
	_, err := windows.ResumeThread(p.th)
	_ = windows.CloseHandle(p.th)
	p.th = 0
	if err != nil {
		return fmt.Errorf("proc: ResumeThread(%d): %w", p.id.PID, err)
	}
	return nil
}

// Open reabre um processo pela tupla e so devolve o handle se os tres campos coincidirem.
func Open(id Identity) (*Process, error) {
	if id.PID <= 0 {
		return nil, ErrNotRunning
	}
	h, err := openProcessFn(openAccess, false, uint32(id.PID))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil, ErrNotRunning
		}
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			// C9: PID reciclado para processo privilegiado do Windows devolve ERROR_ACCESS_DENIED.
			// Tenta consulta minima para confirmar identidade; se nao bater ou continuar negado,
			// devolve ErrMismatch para reconciliacao/Stop limpos sem "running fantasma".
			lh, lerr := openProcessFn(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(id.PID))
			if lerr != nil {
				if errors.Is(lerr, windows.ERROR_INVALID_PARAMETER) {
					return nil, ErrNotRunning
				}
				if errors.Is(lerr, windows.ERROR_ACCESS_DENIED) {
					return nil, fmt.Errorf("%w: acesso negado ao PID %d (%w)", ErrMismatch, id.PID, lerr)
				}
				return nil, fmt.Errorf("proc: OpenProcess(%d): %w", id.PID, lerr)
			}
			defer func() { _ = windows.CloseHandle(lh) }()
			lp := &Process{h: lh}
			if !lp.alive() {
				return nil, ErrNotRunning
			}
			cur, ierr := identityOf(lh, id.PID)
			if ierr != nil {
				return nil, fmt.Errorf("%w: identidade indisponivel para PID %d: %w", ErrMismatch, id.PID, ierr)
			}
			if !cur.Matches(id) {
				return nil, fmt.Errorf("%w: gravado %+v, atual %+v", ErrMismatch, id, cur)
			}
			return nil, fmt.Errorf("proc: OpenProcess(%d) sem permissao de controle: %w", id.PID, err)
		}
		return nil, fmt.Errorf("proc: OpenProcess(%d): %w", id.PID, err)
	}
	p := &Process{h: h}
	if !p.alive() {
		p.Close()
		return nil, ErrNotRunning
	}
	cur, err := identityOf(h, id.PID)
	if err != nil {
		p.Close()
		return nil, err
	}
	if !cur.Matches(id) {
		p.Close()
		return nil, fmt.Errorf("%w: gravado %+v, atual %+v", ErrMismatch, id, cur)
	}
	p.id = cur
	return p, nil
}

// FindByExe procura um processo vivo cujo caminho completo do executavel corresponda a exePath (C10).
// Usado na reconciliacao para adotar processos orfaos quando a tupla PID esta ausente no banco.
func FindByExe(exePath string) (*Process, error) {
	if exePath == "" {
		return nil, ErrNotRunning
	}
	wantBase := filepath.Base(exePath)
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("proc: CreateToolhelp32Snapshot: %w", err)
	}
	defer func() { _ = windows.CloseHandle(snap) }()

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil, ErrNotRunning
	}
	for {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if strings.EqualFold(name, wantBase) && entry.ProcessID > 0 {
			h, oerr := openProcessFn(openAccess, false, entry.ProcessID)
			if oerr == nil {
				p := &Process{h: h}
				if p.alive() {
					if cur, ierr := identityOf(h, int(entry.ProcessID)); ierr == nil && SameExe(cur.Exe, exePath) {
						p.id = cur
						return p, nil
					}
				}
				p.Close()
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return nil, ErrNotRunning
}

// ExePath devolve o executavel de um PID qualquer (usado para nomear o dono de uma porta).
func ExePath(pid int) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", fmt.Errorf("proc: OpenProcess(%d): %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return imagePath(h)
}

func (p *Process) alive() bool {
	var code uint32
	return windows.GetExitCodeProcess(p.h, &code) == nil && code == stillActive
}

// Alive informa se o processo ainda roda.
func (p *Process) Alive() bool { return p.alive() }

// Wait espera o processo terminar ou ctx acabar. Devolve o codigo de saida.
// Lembrete (spec §5.5): o DayZ sai com 0xFFFFFFFF ate em parada graciosa; nao classifique pelo codigo.
func (p *Process) Wait(ctx context.Context) (uint32, error) {
	for {
		ev, err := windows.WaitForSingleObject(p.h, 250)
		if err != nil {
			return 0, fmt.Errorf("proc: WaitForSingleObject: %w", err)
		}
		if ev == windows.WAIT_OBJECT_0 {
			var code uint32
			if err := windows.GetExitCodeProcess(p.h, &code); err != nil {
				return 0, fmt.Errorf("proc: GetExitCodeProcess: %w", err)
			}
			return code, nil
		}
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
	}
}

// Kill encerra o processo a forca. So deve ser usado nos casos permitidos pela spec (§5.5, §5.6).
func (p *Process) Kill() error {
	if err := windows.TerminateProcess(p.h, 1); err != nil {
		if !p.alive() {
			return nil
		}
		return fmt.Errorf("proc: TerminateProcess(%d): %w", p.id.PID, err)
	}
	return nil
}

type memoryCountersEx struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
	privateUsage               uintptr
}

// PrivateBytes devolve o PrivateUsage do processo (spec §5.5.2: evita contar o cache de .pbo do Working Set).
func (p *Process) PrivateBytes() (uint64, error) {
	return privateBytesOf(p.h)
}

// SelfPrivateBytes devolve o PrivateUsage do proprio processo atual (ex.: ordd).
func SelfPrivateBytes() (uint64, error) {
	return privateBytesOf(windows.CurrentProcess())
}

func privateBytesOf(h windows.Handle) (uint64, error) {
	var m memoryCountersEx
	m.cb = uint32(unsafe.Sizeof(m))
	if r, _, e := procK32GetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.cb)); r == 0 {
		return 0, fmt.Errorf("proc: GetProcessMemoryInfo: %w", e)
	}
	return uint64(m.privateUsage), nil
}

// CPUTime devolve o tempo de CPU acumulado (kernel + usuario) do processo.
func (p *Process) CPUTime() (time.Duration, error) {
	var created, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(p.h, &created, &exit, &kernel, &user); err != nil {
		return 0, fmt.Errorf("proc: GetProcessTimes: %w", err)
	}
	ticks := func(f windows.Filetime) int64 { return int64(f.HighDateTime)<<32 | int64(f.LowDateTime) }
	return time.Duration(ticks(kernel)+ticks(user)) * 100, nil // unidades de 100 ns
}

// Affinity devolve a mascara de CPU atual do processo.
func (p *Process) Affinity() (uint64, error) {
	var procMask, sysMask uintptr
	if r, _, e := procGetProcessAffinityMask.Call(uintptr(p.h), uintptr(unsafe.Pointer(&procMask)), uintptr(unsafe.Pointer(&sysMask))); r == 0 {
		return 0, fmt.Errorf("proc: GetProcessAffinityMask: %w", e)
	}
	return uint64(procMask), nil
}

// Close libera o handle. O processo continua rodando.
func (p *Process) Close() {
	if p.th != 0 {
		_ = windows.CloseHandle(p.th)
		p.th = 0
	}
	if p.h != 0 {
		_ = windows.CloseHandle(p.h)
		p.h = 0
	}
}

// SameExe compara caminhos de executavel do jeito do NTFS.
func SameExe(a, b string) bool { return strings.EqualFold(a, b) }

// createEnvBlock monta um bloco de ambiente UTF-16 (CREATE_UNICODE_ENVIRONMENT) terminado por
// duplo NUL, ordenado sem diferenciar maiusculas como exigido pelo CreateProcess do Windows.
func createEnvBlock(env []string) (*uint16, error) {
	if len(env) == 0 {
		buf := []uint16{0, 0}
		return &buf[0], nil
	}
	envKey := func(s string) string {
		start := 0
		if len(s) > 0 && s[0] == '=' {
			start = 1
		}
		if idx := strings.IndexByte(s[start:], '='); idx >= 0 {
			return strings.ToUpper(s[:start+idx])
		}
		return strings.ToUpper(s)
	}
	sorted := make([]string, len(env))
	copy(sorted, env)
	slices.SortFunc(sorted, func(a, b string) int {
		return strings.Compare(envKey(a), envKey(b))
	})
	size := 1
	for _, s := range sorted {
		if strings.IndexByte(s, 0) >= 0 {
			return nil, errors.New("proc: variavel de ambiente contem byte NUL")
		}
		size += len(s) + 1
	}
	block := make([]uint16, 0, size)
	for _, s := range sorted {
		block = append(block, utf16.Encode([]rune(s))...)
		block = append(block, 0)
	}
	block = append(block, 0)
	return &block[0], nil
}
