package allotment

import (
	"bufio"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// peerCommand is the command name of the process at the other end of a
// TCP connection to this machine, or "". A TCP socket carries no peer
// credentials (SO_PEERCRED is for Unix sockets), so it reads /proc: the
// caller's socket is the line of /proc/net/tcp or tcp6 whose local
// address is the caller's and whose remote address is the door's; its
// inode names the socket; the process that holds a descriptor of that
// socket is the caller. It finds only a process the door may read, of
// the same user, in the same network namespace. local and remote are as
// the door sees them: local is the door's own address.
func peerCommand(local, remote net.Addr) string {
	l, ok1 := local.(*net.TCPAddr)
	r, ok2 := remote.(*net.TCPAddr)
	if !ok1 || !ok2 || !r.IP.IsLoopback() {
		return ""
	}
	inode := ""
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		if inode = socketInode(f, r, l); inode != "" {
			break
		}
	}
	if inode == "" {
		return ""
	}
	target := "socket:[" + inode + "]"
	procs, _ := filepath.Glob("/proc/[0-9]*")
	for _, p := range procs {
		fds, err := os.ReadDir(filepath.Join(p, "fd"))
		if err != nil {
			continue
		}
		for _, fd := range fds {
			if link, err := os.Readlink(filepath.Join(p, "fd", fd.Name())); err == nil && link == target {
				comm, err := os.ReadFile(filepath.Join(p, "comm"))
				if err != nil {
					return ""
				}
				return strings.TrimSpace(string(comm))
			}
		}
	}
	return ""
}

// socketInode is the inode of the socket in a /proc/net/tcp table whose
// local end is at and whose remote end is to.
func socketInode(table string, at, to *net.TCPAddr) string {
	f, err := os.Open(table)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Scan() // the header
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 10 {
			continue
		}
		if procAddrIs(fields[1], at) && procAddrIs(fields[2], to) {
			return fields[9]
		}
	}
	return ""
}

// procAddrIs reads an address of /proc/net/tcp ("0100007F:1F90"): the IP
// in hex, each 32-bit word in host order (little-endian here), and the
// port in hex.
func procAddrIs(s string, a *net.TCPAddr) bool {
	host, port, ok := strings.Cut(s, ":")
	if !ok {
		return false
	}
	p, err := strconv.ParseUint(port, 16, 16)
	if err != nil || int(p) != a.Port {
		return false
	}
	raw, err := hex.DecodeString(host)
	if err != nil || (len(raw) != 4 && len(raw) != 16) {
		return false
	}
	ip := make(net.IP, len(raw))
	for w := 0; w < len(raw); w += 4 {
		for i := 0; i < 4; i++ {
			ip[w+i] = raw[w+3-i]
		}
	}
	return ip.Equal(a.IP)
}
