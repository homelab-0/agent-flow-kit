//go:build windows

package main

import (
	"errors"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// afkAncestors are the afk processes above this one. Windows gives a
// process's name but not its command line, so an afk above is only afk.
func afkAncestors() ([]afkAncestor, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, errors.New("process list: " + err.Error())
	}
	defer windows.CloseHandle(snap)
	type proc struct {
		ppid uint32
		exe  string
	}
	procs := map[uint32]proc{}
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		procs[e.ProcessID] = proc{e.ParentProcessID, windows.UTF16ToString(e.ExeFile[:])}
	}
	if len(procs) == 0 {
		return nil, errors.New("the process list is empty")
	}
	var found []afkAncestor
	seen := map[uint32]bool{}
	child, childOK := created(uint32(os.Getpid()))
	for p := uint32(os.Getppid()); p != 0 && !seen[p] && len(seen) < 256; p = procs[p].ppid {
		seen[p] = true
		pr, ok := procs[p]
		if !ok {
			break
		}
		// A parent that ended leaves its id for Windows to give out
		// again: a process started after its child isn't its parent.
		at, atOK := created(p)
		if childOK && atOK && at > child {
			break
		}
		if atOK {
			child, childOK = at, true
		}
		if strings.EqualFold(pr.exe, "afk.exe") {
			found = append(found, ancestorAFK)
		}
	}
	return found, nil
}

// created is when a process started, as Windows counts time; ok is false
// when it can't be asked.
func created(pid uint32) (int64, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	var c, e, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &e, &k, &u) != nil {
		return 0, false
	}
	return c.Nanoseconds(), true
}
