//go:build windows

package procgroup

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Group is a running command and any descendant processes it started inside
// the group. Call Close after Wait returns to release any operating system
// handle held for it.
type Group struct {
	pid uint32
	mu  sync.Mutex
	job windows.Handle
}

func startGroup(cmd *exec.Cmd) (*Group, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	if err := setJobLimits(job, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE|windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}

	var attr syscall.SysProcAttr
	if cmd.SysProcAttr != nil {
		attr = *cmd.SysProcAttr
	}
	// Start suspended so no child process can escape or exit before the job
	// object is assigned.
	attr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_SUSPENDED
	cmd.SysProcAttr = &attr

	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	pid := uint32(cmd.Process.Pid)
	if err := assignJobAndResume(job, pid); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = windows.CloseHandle(job)
		return nil, err
	}
	return &Group{pid: pid, job: job}, nil
}

func setJobLimits(job windows.Handle, flags uint32) error {
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: flags,
		},
	}
	_, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	return err
}

func assignJobAndResume(job windows.Handle, pid uint32) error {
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	err = windows.AssignProcessToJobObject(job, proc)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		// A parent job object may forbid BREAKAWAY_OK; retry with kill-on-close
		// only so nested job creation still works.
		if limitErr := setJobLimits(job, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE); limitErr == nil {
			err = windows.AssignProcessToJobObject(job, proc)
		}
	}
	_ = windows.CloseHandle(proc)
	if err != nil {
		return err
	}
	return resumeProcess(pid)
}

func resumeProcess(pid uint32) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap) //nolint:errcheck // snapshot handle

	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	err = windows.Thread32First(snap, &entry)
	resumed := 0
	for err == nil {
		if entry.OwnerProcessID == pid {
			th, openErr := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
			if openErr != nil {
				return openErr
			}
			_, resumeErr := windows.ResumeThread(th)
			_ = windows.CloseHandle(th)
			if resumeErr != nil {
				return resumeErr
			}
			resumed++
		}
		entry.Size = uint32(unsafe.Sizeof(entry))
		err = windows.Thread32Next(snap, &entry)
	}
	if err != nil && !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return err
	}
	if resumed == 0 {
		return fmt.Errorf("procgroup: no thread found for pid %d", pid)
	}
	return nil
}

func (g *Group) terminate() error {
	g.mu.Lock()
	job := g.job
	g.mu.Unlock()
	if job == 0 {
		return nil
	}
	err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, g.pid)
	if err == nil || errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil
	}
	if errors.Is(err, windows.ERROR_INVALID_HANDLE) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
		return errors.ErrUnsupported
	}
	return err
}

func (g *Group) kill() error {
	g.mu.Lock()
	job := g.job
	g.mu.Unlock()
	if job == 0 {
		return nil
	}
	return windows.TerminateJobObject(job, 1)
}

func (g *Group) close() error {
	g.mu.Lock()
	job := g.job
	g.job = 0
	g.mu.Unlock()
	if job == 0 {
		return nil
	}
	return windows.CloseHandle(job)
}
