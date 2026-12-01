//go:build !unix

package config

import "os/exec"

func detach(*exec.Cmd) {}
