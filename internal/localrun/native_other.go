//go:build !linux

package localrun

import (
	"errors"
	"os"
)

func nativeCheck(string) (bool, error) { return false, nil }

func nativeSignal(string, bool) error {
	return errors.New("AFK runs vLLM natively on Linux only")
}

func nativeLeft(string) []int { return nil }

func nativeReap(string) error { return nil }

// HoldVenv and ClaimUnusedVenv are Linux only, as native runs are.
func HoldVenv(string, string) (*os.File, error) {
	return nil, errors.New("AFK runs vLLM natively on Linux only")
}

func ClaimUnusedVenv(string, string) (func(), error) { return func() {}, nil }

func VenvInUse(string, string) bool { return false }
