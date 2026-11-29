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
	for p := uint32(os.Getppid()); p != 0 && !seen[p] && len(seen) < 256; p = procs[p].ppid {
		seen[p] = true
		pr, ok := procs[p]
		if !ok {
			break
		}
		if strings.EqualFold(pr.exe, "afk.exe") {
			found = append(found, ancestorAFK)
		}
	}
	return found, nil
}
