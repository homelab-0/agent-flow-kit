//go:build !linux

package mcp

// systemCache is nil off Linux: each bridge keeps its token in its own
// memory, so each CLI session reads it from 1Password once.
func systemCache() Cache { return nil }
