//go:build !windows

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// afkAncestors are the afk serve and afk mcp serve processes above this
// one: from /proc on Linux (each argument as it was given), from ps
// elsewhere.
func afkAncestors() ([]afkAncestor, error) {
	self, _ := os.Executable()
	if runtime.GOOS == "linux" {
		if _, err := os.Stat("/proc/self/stat"); err == nil {
			return walkUp(procParent, func(pid int) (afkAncestor, bool) {
				b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
				if err != nil {
					return 0, false
				}
				argv := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
				return classifyArgv(argv, self)
			})
		}
	}
	procs, err := psList()
	if err != nil {
		return nil, err
	}
	return walkUp(func(pid int) (int, bool) {
		p, ok := procs[pid]
		return p.ppid, ok
	}, func(pid int) (afkAncestor, bool) {
		return classifyAFK(procs[pid].args, self)
	})
}

// walkUp follows the parents from this process's parent up to the top,
// pid 1 included, and gives what classify says of each.
func walkUp(parent func(pid int) (int, bool), classify func(pid int) (afkAncestor, bool)) ([]afkAncestor, error) {
	var found []afkAncestor
	seen := map[int]bool{}
	for p := os.Getppid(); p > 0 && !seen[p] && len(seen) < 256; {
		seen[p] = true
		if a, ok := classify(p); ok {
			found = append(found, a)
		}
		next, ok := parent(p)
		if !ok {
			break
		}
		p = next
	}
	return found, nil
}

// procParent is a process's parent, from /proc/<pid>/stat: the field
// after the command name, which is in parentheses and may hold anything.
func procParent(pid int) (int, bool) {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, false
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 2 {
		return 0, false
	}
	pp, err := strconv.Atoi(f[1])
	return pp, err == nil
}

type psProc struct {
	ppid int
	args string
}

func psList() (map[int]psProc, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := "ps"
	if _, err := exec.LookPath(bin); err != nil {
		bin = "/bin/ps"
	}
	// -ww: the whole command line, however long.
	out, err := exec.CommandContext(ctx, bin, "-A", "-ww", "-o", "pid=", "-o", "ppid=", "-o", "args=").Output()
	if err != nil {
		return nil, errors.New("ps: " + err.Error())
	}
	procs := map[int]psProc{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		ppid, e2 := strconv.Atoi(f[1])
		if e1 != nil || e2 != nil {
			continue
		}
		if _, dup := procs[pid]; dup {
			// A line forged by a newline in some process's arguments:
			// the first line for a pid is ps's own.
			continue
		}
		args := ""
		if len(f) > 2 {
			args = strings.Join(f[2:], " ")
		}
		procs[pid] = psProc{ppid, args}
	}
	if len(procs) == 0 {
		return nil, errors.New("ps listed no processes")
	}
	return procs, nil
}
