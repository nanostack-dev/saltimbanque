//go:build unix

package saltimbanque

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

// connectPipes gives the browser file descriptors 3 (commands) and 4 (messages).
func connectPipes(cmd *exec.Cmd, commands, messages *os.File) error {
	cmd.ExtraFiles = []*os.File{commands, messages}
	// Its own process group, so that one signal reaches every helper.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

// killTree ends the browser and its helpers. It is safe until the process has
// been waited for, because its number cannot be used again before.
func killTree(p *os.Process) {
	_ = syscall.Kill(-p.Pid, syscall.SIGKILL)
}

// reapHelpers waits for the killed helpers of a browser that has been collected.
// They become children of process 1, and when that is this program, as in a
// container without an init process, nobody else collects them. The group holds
// processes of this browser only, so other children of the program are safe.
func reapHelpers(browser *os.Process) {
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

// watch kills the browser when this program ends without closing it. The headless
// shell, and Chromium on Linux, end when their pipe closes, but Google Chrome on
// macOS runs on. Then a shell waits for the end of a pipe that only we hold.
func watch(browser *os.Process) (stop func()) {
	if !isDarwin {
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

// lockDir locks dir through a file in it and then renames it to final.
func lockDir(dir, final string) (io.Closer, error) {
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// A file system without locks only loses the cleanup of orphans.
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err := os.Rename(dir, final); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

// holdDir locks the directory of LaunchPersistent for this browser, or fails with errInUse.
func holdDir(dir string) (io.Closer, error) {
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// A file system without locks cannot tell.
	if errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB), syscall.EWOULDBLOCK) {
		return nil, errors.Join(errInUse, f.Close())
	}
	return heldDir{f}, nil
}

// heldDir unlocks before it closes: a program that starts at the same time has a copy of the
// file for a moment, and with it the lock.
type heldDir struct{ *os.File }

func (d heldDir) Close() error {
	return errors.Join(syscall.Flock(int(d.Fd()), syscall.LOCK_UN), d.File.Close())
}

// isOrphan reports whether no living process holds the lock of a profile. A lock
// works across containers that share a directory; a process number would not.
func isOrphan(dir string) bool {
	f, err := os.OpenFile(filepath.Join(dir, lockName), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}
