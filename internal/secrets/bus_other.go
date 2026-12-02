//go:build darwin || windows

package secrets

var errNoBus error

func busReady() error { return nil }
