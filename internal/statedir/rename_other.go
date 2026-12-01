//go:build !linux && !darwin && !windows

package statedir

func renameNoReplace(old, new string) error { return errNoNoReplace }
