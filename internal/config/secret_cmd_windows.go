//go:build windows

package config

import (
	"os/exec"
	"syscall"
)

// secretCmdLine hands a cmd: reference to cmd.exe as written. Go's
// escaping of the argument (\" for a quote) isn't what cmd.exe reads, so
// a quoted path such as "C:\Program Files\...\bw.exe" would break.
func secretCmdLine(c *exec.Cmd, name string, args []string) {
	if name == "cmd" && len(args) == 2 && args[0] == "/C" {
		c.SysProcAttr = &syscall.SysProcAttr{CmdLine: "cmd /C " + args[1]}
	}
}
