//go:build !unix

package localrun

import "errors"

func nativeAlive(string) bool { return false }

func nativeCheck(string) (bool, error) { return false, nil }

func nativeSignal(string, bool) error {
	return errors.New("AFK runs vLLM natively on Linux only")
}

func nativeLeft(string) []int { return nil }

func nativeReap(string) {}

// KillNewGroup kills a run AFK just started (Linux only).
func KillNewGroup(int) {}
