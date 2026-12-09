//go:build windows

package steamcmd

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// procJob encapsula um Windows Job Object com JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE (C10),
// garantindo que encerrar ou cancelar o SteamCMD tambem termine todos os processos filhos.
type procJob struct {
	h windows.Handle
}

func attachProcessJob(pid int) (*procJob, error) {
	if pid <= 0 {
		return nil, nil
	}
	jh, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("steamcmd: CreateJobObject: %w", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		jh,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(jh)
		return nil, fmt.Errorf("steamcmd: SetInformationJobObject: %w", err)
	}
	ph, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		_ = windows.CloseHandle(jh)
		return nil, fmt.Errorf("steamcmd: OpenProcess(%d) para Job Object: %w", pid, err)
	}
	err = windows.AssignProcessToJobObject(jh, ph)
	_ = windows.CloseHandle(ph)
	if err != nil {
		_ = windows.CloseHandle(jh)
		return nil, fmt.Errorf("steamcmd: AssignProcessToJobObject(%d): %w", pid, err)
	}
	return &procJob{h: jh}, nil
}

func (j *procJob) Terminate() {
	if j == nil || j.h == 0 {
		return
	}
	_ = windows.TerminateJobObject(j.h, 1)
}

func (j *procJob) Close() {
	if j == nil || j.h == 0 {
		return
	}
	_ = windows.CloseHandle(j.h)
	j.h = 0
}
