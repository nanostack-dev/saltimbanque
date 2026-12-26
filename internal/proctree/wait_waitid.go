//go:build darwin || linux

package proctree

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

// WaitExit returns when the process has ended, without collecting it: its number,
// which is also that of its group, stays reserved until then.
func WaitExit(p *os.Process) {
	const (
		idTypePID = 1
		exited    = 0x4
	)
	noWait := uintptr(0x1000000) // WNOWAIT on Linux
	if runtime.GOOS == "darwin" {
		noWait = 0x20
	}
	var info [32]uint64 // siginfo_t is 128 bytes or less
	for {
		_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, idTypePID, uintptr(p.Pid), uintptr(unsafe.Pointer(&info[0])), exited|noWait, 0, 0)
		if errno != syscall.EINTR {
			return
		}
	}
}
