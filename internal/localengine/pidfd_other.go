//go:build !linux

package localengine

func pidfdSignal(Proc, bool) (bool, error) { return false, nil }
