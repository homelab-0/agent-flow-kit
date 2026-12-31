package procgroup

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var kernel32 = windows.NewLazySystemDLL("kernel32.dll")

// Run runs cmd in a job object of its own and returns once that is empty: whatever cmd
// started ends with it or with ctx, at once, as Windows has no interrupt for it. Only
// this process has the job's handle, so Windows ends them all, too, if AFK is killed.
// A job that AFK is in itself then has this one inside.
func Run(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job)
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if ok, _, err := kernel32.NewProc("SetInformationJobObject").Call(uintptr(job), windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); ok == 0 {
		return err
	}
	cmd.WaitDelay = time.Second
	// It stands still until it is in the job, and so can't start anything outside. Its
	// console is one of its own without a window, or it could take keys from AFK's or
	// change how that works.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := uint32(cmd.Process.Pid) // not given out again before cmd.Wait
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	if err == nil {
		defer windows.CloseHandle(process)
		if err = windows.AssignProcessToJobObject(job, process); err == nil {
			err = resume(pid)
		}
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("Windows did not let AFK start it in a way that it can end: %w", err)
	}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		_, _ = windows.WaitForSingleObject(process, windows.INFINITE)
	}()
	select {
	case <-exited:
	case <-ctx.Done():
	}
	if windows.TerminateJobObject(job, 1) != nil {
		_ = cmd.Process.Kill()
	}
	<-exited
	err = cmd.Wait()
	// Ending takes a moment, and until then they keep their folder from being removed.
	for end := time.Now().Add(time.Second); active(job) && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	if err == nil {
		err = ctx.Err()
	}
	return err
}

// resume lets a process go on that was started suspended. Go doesn't give out its thread.
func resume(pid uint32) error {
	all, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(all)
	entry, resumed := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}, false
	for err = windows.Thread32First(all, &entry); err == nil; err = windows.Thread32Next(all, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		before, err := windows.ResumeThread(thread)
		_ = windows.CloseHandle(thread)
		if err != nil {
			return err
		}
		resumed = resumed || before > 0 // another program may have put a thread of its own there
	}
	if resumed {
		return nil
	} else if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return errors.New("its thread was not found")
	}
	return err
}

// active reports whether something still runs in the job.
func active(job windows.Handle) bool {
	var info [12]uint32 // JOBOBJECT_BASIC_ACCOUNTING_INFORMATION: four times, page faults, processes in all and now
	ok, _, _ := kernel32.NewProc("QueryInformationJobObject").Call(uintptr(job), windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 0)
	return ok != 0 && info[10] > 0
}
