//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// afkAncestors are the afk serve and afk mcp serve processes above this
// one, from ps.
func afkAncestors() ([]afkAncestor, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// -ww: the whole command line, however long.
	out, err := exec.CommandContext(ctx, "ps", "-A", "-ww", "-o", "pid=", "-o", "ppid=", "-o", "args=").Output()
	if err != nil {
		return nil, errors.New("ps: " + err.Error())
	}
	type proc struct {
		ppid int
		args string
	}
	procs := map[int]proc{}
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
		args := ""
		if len(f) > 2 {
			args = strings.Join(f[2:], " ")
		}
		procs[pid] = proc{ppid, args}
	}
	if len(procs) == 0 {
		return nil, errors.New("ps listed no processes")
	}
	self, _ := os.Executable()
	var found []afkAncestor
	seen := map[int]bool{}
	for p := os.Getppid(); p > 1 && !seen[p] && len(seen) < 256; p = procs[p].ppid {
		seen[p] = true
		pr, ok := procs[p]
		if !ok {
			break
		}
		if a, ok := classifyAFK(pr.args, self); ok {
			found = append(found, a)
		}
	}
	return found, nil
}
