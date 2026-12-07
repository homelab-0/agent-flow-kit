package localengine

import (
	"bufio"
	"fmt"
	"os"
	"runtime"
	"strings"
)

// listenSocketID is the inode of the socket listening on 127.0.0.1 (or
// any address) at port, from the kernel's socket tables on Linux; "" when
// there is none or it can't be read (other systems).
func listenSocketID(port int) string {
	if runtime.GOOS != "linux" {
		return ""
	}
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		if id := listenInode(f, port); id != "" {
			return "socket:" + id
		}
	}
	return ""
}

// listenInode reads one /proc/net/tcp table for a listening socket on
// port and returns its inode.
func listenInode(file string, port int) string {
	fh, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer fh.Close()
	want := fmt.Sprintf(":%04X", port)
	other := ""
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		// sl local_address rem_address st tx:rx tr:when retrnsmt uid timeout inode
		if len(f) < 10 || f[3] != "0A" || !strings.HasSuffix(f[1], want) || f[9] == "0" {
			continue
		}
		// AFK starts LM Studio on 127.0.0.1 (or ::1): a socket there is
		// the one; another address is only a fallback.
		switch strings.TrimSuffix(f[1], want) {
		case "0100007F", "00000000000000000000000001000000":
			return f[9]
		}
		if other == "" {
			other = f[9]
		}
	}
	return other
}
