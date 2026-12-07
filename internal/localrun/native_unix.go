//go:build unix

package localrun

import (
	"syscall"

	"github.com/homelab-0/agent-flow-kit/internal/localengine"
)

// nativeAlive says the process ref names still runs and is the one AFK
// started (same pid, same start time).
func nativeAlive(ref string) bool {
	pid, ident, ok := parseNativeRef(ref)
	if !ok {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil && err != syscall.EPERM {
		return false
	}
	return localengine.ProcessIdent(pid) == ident
}

// nativeSignal signals the process group of the run ref names: AFK
// started it in a session of its own, so its pid is the group's, and
// vLLM's engine and worker processes are in it.
func nativeSignal(ref string, kill bool) error {
	pid, _, ok := parseNativeRef(ref)
	if !ok || !nativeAlive(ref) {
		return nil
	}
	sig := syscall.SIGTERM
	if kill {
		sig = syscall.SIGKILL
	}
	if err := syscall.Kill(-pid, sig); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}

// nativeReap kills what is left of the group once its leader is gone
// (a worker that outlived it would hold GPU memory).
func nativeReap(ref string) {
	if pid, _, ok := parseNativeRef(ref); ok {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}
