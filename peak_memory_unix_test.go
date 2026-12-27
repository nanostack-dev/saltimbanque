//go:build unix

package saltimbanque

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// peakMemory runs a program and returns how many bytes it had at most.
func peakMemory(cmd *exec.Cmd) (most int64, err error) {
	if runtime.GOOS != "linux" {
		err := cmd.Run()
		if cmd.ProcessState == nil {
			return 0, err
		}
		most := cmd.ProcessState.SysUsage().(*syscall.Rusage).Maxrss
		if runtime.GOOS != "darwin" {
			most *= 1024
		}
		return most, err
	}
	// The usage of a process on Linux begins with that of the one that has started it, which is
	// 1.5 GB for a test with the race detector. What its own memory was is only told while it runs.
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	over := make(chan error, 1)
	go func() { over <- cmd.Wait() }()
	status := fmt.Sprintf("/proc/%d/status", cmd.Process.Pid)
	for {
		text, _ := os.ReadFile(status)
		if _, after, ok := bytes.Cut(text, []byte("VmHWM:")); ok {
			number, _, _ := strings.Cut(strings.TrimSpace(string(after)), " ")
			if kib, err := strconv.ParseInt(number, 10, 64); err == nil {
				most = max(most, kib*1024)
			}
		}
		select {
		case err := <-over:
			return most, err
		case <-time.After(10 * time.Millisecond):
		}
	}
}
