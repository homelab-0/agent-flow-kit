//go:build !linux && !darwin && !windows

package project

func gitIdentity(string) string { return "" }
