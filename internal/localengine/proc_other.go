//go:build !unix && !windows

package localengine

import (
	"errors"
	"os/exec"
)

func detach(*exec.Cmd) {}

func startTicks(int) uint64 { return 0 }

func processAlive(Proc) bool { return false }

func signalProcess(int, bool) error { return errors.New("not supported here") }
