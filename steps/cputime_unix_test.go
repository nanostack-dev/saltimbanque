//go:build unix

package steps

import (
	"syscall"
	"time"
)

// cpuTime is what this process has used. A clock on the wall also counts the time
// in which other programs have the processor.
func cpuTime() time.Duration {
	var used syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &used); err != nil {
		panic(err)
	}
	return time.Duration(used.Utime.Nano() + used.Stime.Nano())
}
