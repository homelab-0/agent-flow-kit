//go:build !linux && !windows

package localengine

func ownedSignal(Proc, bool) (bool, error) { return false, nil }
