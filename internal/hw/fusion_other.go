//go:build !linux

package hw

func amdFusion(string) (fusion, ok bool) { return false, false }
