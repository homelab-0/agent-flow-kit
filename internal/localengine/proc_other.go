//go:build !unix && !windows

package localengine

import (
	"errors"
	"os/exec"
)

func detach(*exec.Cmd) {}

func processIdent(int) string { return "" }

func processAlive(Proc) bool { return false }

func signalProcess(int, bool) error { return errors.New("not supported here") }

func killGroup(cmd *exec.Cmd) error { return cmd.Process.Kill() }

func newProcessIdent(pid int) string { return processIdent(pid) }

func pidRuns(int) bool { return false }
