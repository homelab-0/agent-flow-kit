//go:build !windows

package config

import "os/exec"

func secretCmdLine(*exec.Cmd, string, []string) {}
