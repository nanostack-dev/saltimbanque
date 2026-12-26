package testserver

import (
	"math/rand/v2"
	"net"
	"strconv"
	"testing"
)

// The ports that no system gives out by itself: Linux starts at 32768, macOS
// and Windows at 49152.
const (
	firstQuietPort = 20000
	quietPorts     = 12000
)

// ClosedPort returns a port of this machine that nobody listens on. A port that
// the system chose and that was freed again would not do: a server of another
// test can get the same one a moment later.
func ClosedPort(tb testing.TB) string {
	tb.Helper()
	for range 100 {
		port := strconv.Itoa(firstQuietPort + rand.IntN(quietPorts))
		l, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err != nil {
			continue
		}
		if err := l.Close(); err != nil {
			tb.Fatal(err)
		}
		return port
	}
	tb.Fatal("no free port was found")
	return ""
}
