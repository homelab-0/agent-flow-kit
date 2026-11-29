//go:build !unix

package mcp

import "os"

func ownedByMe(os.FileInfo) bool { return true }
