package saltimbanque

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// connectPipes passes the pipes as inherited handles, whose values Chromium reads
// from its command line on Windows.
func connectPipes(cmd *exec.Cmd, commands, messages *os.File) error {
	in, out := syscall.Handle(commands.Fd()), syscall.Handle(messages.Fd())
	for _, h := range []syscall.Handle{in, out} {
		if err := syscall.SetHandleInformation(h, syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT); err != nil {
			return err
		}
	}
	cmd.Args = append(cmd.Args, fmt.Sprintf("--remote-debugging-io-pipes=%d,%d", in, out))
	cmd.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{in, out}, HideWindow: true}
	return nil
}

// killTree ends the browser and its helpers.
func killTree(p *os.Process) {
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(p.Pid)).Run()
	_ = p.Kill()
}

// reapHelpers does nothing: Windows has no processes that wait to be collected.
func reapHelpers(*os.Process) {}

// lockDir renames dir and writes the number of this process in it: Windows does
// not rename a directory with an open file.
func lockDir(dir, final string) (io.Closer, error) {
	if err := os.WriteFile(filepath.Join(dir, lockName), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return nil, err
	}
	return io.NopCloser(nil), os.Rename(dir, final)
}

// holdDir locks the directory of LaunchPersistent for this browser, or fails with errInUse:
// Windows opens a file only once when nobody shares it.
func holdDir(dir string) (io.Closer, error) {
	name, err := syscall.UTF16PtrFromString(filepath.Join(dir, lockName))
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	const sharingViolation = syscall.Errno(32)
	switch {
	case errors.Is(err, sharingViolation):
		return nil, errInUse
	case err != nil:
		return nil, err
	}
	return os.NewFile(uintptr(h), lockName), nil
}

// isOrphan reports whether the process that made the profile is gone.
func isOrphan(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, lockName))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return false
	}
	const queryLimitedInformation, stillActive = 0x1000, 259
	h, err := syscall.OpenProcess(queryLimitedInformation, false, uint32(pid))
	if err != nil {
		return !errors.Is(err, syscall.ERROR_ACCESS_DENIED)
	}
	defer syscall.CloseHandle(h) //nolint:errcheck // nothing to do about it
	var code uint32
	return syscall.GetExitCodeProcess(h, &code) == nil && code != stillActive
}

// watch does nothing: see its comment for unix. Not needed as far as we know.
func watch(*os.Process) (stop func()) { return func() {} }
