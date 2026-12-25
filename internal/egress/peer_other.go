//go:build !linux

package egress

import "net"

// sameUser accepts everyone: only Linux tells who owns a socket without cgo.
func sameUser(_, _ net.Addr) bool { return true }
