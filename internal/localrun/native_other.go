//go:build !unix

package localrun

import "errors"

func nativeAlive(string) bool { return false }

func nativeSignal(string, bool) error {
	return errors.New("AFK runs vLLM natively on Linux only")
}

func nativeReap(string) {}
