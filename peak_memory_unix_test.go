//go:build unix

package saltimbanque

import (
	"os"
	"runtime"
	"syscall"
)

// peakMemory returns how many bytes a process had at most.
func peakMemory(s *os.ProcessState) int64 {
	most := s.SysUsage().(*syscall.Rusage).Maxrss
	if runtime.GOOS != "darwin" {
		most *= 1024
	}
	return most
}
