package project

import (
	"fmt"
	"os"
	"syscall"
)

func gitIdentity(path string) string {
	info, err := os.Lstat(path)
	if err != nil || !(info.IsDir() || info.Mode().IsRegular()) {
		return ""
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Birthtimespec.Sec == 0 {
		return ""
	}
	id := fmt.Sprintf("darwin:%d:%d:%d:%d", st.Dev, st.Ino, st.Birthtimespec.Sec, st.Birthtimespec.Nsec)
	if info.Mode().IsRegular() {
		id += fmt.Sprintf(":%d", info.ModTime().UnixNano())
	}
	return digest(id)
}
