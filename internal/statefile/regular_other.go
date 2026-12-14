//go:build !unix

package statefile

import "os"

func openRead(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
