//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// createNoWindow is the Windows CREATE_NO_WINDOW process creation flag.
const createNoWindow = 0x08000000

// hideConsole keeps the console CLI from opening its own terminal window
// when the windowed companion starts it.
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// The companion's children live in one job object set to end them when its
// last handle closes. Only this process holds a handle, and Windows closes
// it however the process ends (a crash or Task Manager included), so no
// potato CLI is left sharing or forwarding without a window to stop it.
var (
	jobMu     sync.Mutex
	jobHandle windows.Handle
)

func childJob() (windows.Handle, error) {
	jobMu.Lock()
	defer jobMu.Unlock()
	if jobHandle != 0 {
		return jobHandle, nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			// A game potato starts for a friend leaves the job (it is
			// created with CREATE_BREAKAWAY_FROM_JOB), so closing the
			// window doesn't close the game, unless this window itself
			// runs in a job that forbids breakaway: potato then starts
			// the game inside the job and logs a note. potato.exe is put
			// in the job after it starts, and stays: a process can't
			// take itself out of a job.
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK,
		},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	jobHandle = job
	return job, nil
}

// stillActive is Windows' STILL_ACTIVE exit code (259) from GetExitCodeProcess.
const stillActive = 259

// tieToCompanion makes the started process end when the companion does.
func tieToCompanion(cmd *exec.Cmd) error {
	job, err := childJob()
	if err != nil {
		return fmt.Errorf("creating job object: %w", err)
	}
	access := uint32(windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE | windows.PROCESS_QUERY_LIMITED_INFORMATION)
	proc, err := windows.OpenProcess(access, false, uint32(cmd.Process.Pid))
	if err != nil {
		return fmt.Errorf("opening process: %w", err)
	}
	defer windows.CloseHandle(proc)
	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		// A fast-exiting child (e.g. immediate refusal) can already be
		// terminating here, making Windows return ERROR_ACCESS_DENIED.
		// An exited child cannot outlive the window; let Wait() report
		// its real events and exit status.
		var code uint32
		if gerr := windows.GetExitCodeProcess(proc, &code); gerr == nil && code != stillActive {
			return nil
		}
		return fmt.Errorf("assigning process to job: %w", err)
	}
	return nil
}
