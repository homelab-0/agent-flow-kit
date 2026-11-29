//go:build !unix && !windows

package hooks

import "os/exec"

func detach(*exec.Cmd) {}

func reap(*exec.Cmd) {}
