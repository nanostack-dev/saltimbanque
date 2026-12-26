//go:build unix

package proctree

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
)

// ConnectPipes gives the browser file descriptors 3 (commands) and 4 (messages).
func ConnectPipes(cmd *exec.Cmd, commands, messages *os.File) error {
	cmd.ExtraFiles = []*os.File{commands, messages}
	// Its own process group, so that one signal reaches every helper.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

// Kill ends the browser and its helpers. It is safe until the process has
// been waited for, because its number cannot be used again before.
func Kill(p *os.Process) {
	_ = syscall.Kill(-p.Pid, syscall.SIGKILL)
}

// Reap waits for the killed helpers of a browser that has been collected.
// They become children of process 1, and when that is this program, as in a
// container without an init process, nobody else collects them. The group holds
// processes of this browser only, so other children of the program are safe.
func Reap(browser *os.Process) {
	inherited := false
	for {
		_, err := syscall.Wait4(-browser.Pid, nil, 0, nil)
		if err != nil && !errors.Is(err, syscall.EINTR) {
			break
		}
		inherited = true
	}
	if !inherited {
		return
	}
	// The crash handlers of full Chromium leave the group and end a moment later,
	// so this finds those of earlier browsers. Nobody who started one could wait for
	// it: each is the orphan of a process that has ended.
	files, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, file := range files {
		raw, _ := os.ReadFile(file)
		var pid, parent int
		_, err := fmt.Sscanf(string(raw), "%d (chrome_crashpad) Z %d", &pid, &parent)
		if err == nil && parent == os.Getpid() {
			_, _ = syscall.Wait4(pid, nil, syscall.WNOHANG, nil)
		}
	}
}

// Watch kills the browser when this program ends without closing it. The headless
// shell, and Chromium on Linux, end when their pipe closes, but Google Chrome on
// macOS runs on. Then a shell waits for the end of a pipe that only we hold.
func Watch(browser *os.Process) (stop func()) {
	if runtime.GOOS != "darwin" {
		return func() {}
	}
	r, w, err := os.Pipe()
	if err != nil {
		return func() {}
	}
	defer func() { _ = r.Close() }()
	cmd := exec.Command("/bin/sh", "-c", `read -r _; kill -9 -- "-$1"`, "saltimbanque-watchdog", strconv.Itoa(browser.Pid))
	cmd.Stdin = r
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if cmd.Start() != nil {
		_ = w.Close()
		return func() {}
	}
	return func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = w.Close()
	}
}
