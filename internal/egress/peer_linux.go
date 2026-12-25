package egress

import (
	"bufio"
	"net"
	"os"
	"strconv"
	"strings"
)

// sameUser looks in the kernel's socket table for the user that owns the other end
// of a loopback connection. When the table does not tell, it accepts: the check
// makes the proxy harder to borrow, the dial function is the real boundary.
func sameUser(client, proxy net.Addr) bool {
	from, okFrom := client.(*net.TCPAddr)
	to, okTo := proxy.(*net.TCPAddr)
	if !okFrom || !okTo {
		return true
	}
	known := false
	// An IPv6 socket can also reach an IPv4 address.
	for _, table := range []string{"/proc/self/net/tcp", "/proc/self/net/tcp6"} {
		for _, uid := range owners(table, from.Port, to.Port) {
			if uid == os.Getuid() {
				return true
			}
			known = true
		}
	}
	return !known
}

func owners(table string, localPort, remotePort int) []int {
	f, err := os.Open(table)
	if err != nil {
		return nil
	}
	defer f.Close()
	var uids []int
	for lines := bufio.NewScanner(f); lines.Scan(); {
		// sl local_address rem_address st tx_queue:rx_queue tr:tm->when retrnsmt uid
		columns := strings.Fields(lines.Text())
		if len(columns) < 8 || hexPort(columns[1]) != localPort || hexPort(columns[2]) != remotePort {
			continue
		}
		if uid, err := strconv.Atoi(columns[7]); err == nil {
			uids = append(uids, uid)
		}
	}
	return uids
}

func hexPort(address string) int {
	_, port, _ := strings.Cut(address, ":")
	n, err := strconv.ParseUint(port, 16, 16)
	if err != nil {
		return -1
	}
	return int(n)
}
