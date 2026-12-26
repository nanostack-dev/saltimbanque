package proctree

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// ConnectPipes passes the pipes as inherited handles, whose values Chromium reads
// from its command line on Windows.
func ConnectPipes(cmd *exec.Cmd, commands, messages *os.File) error {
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

// Kill ends the browser and its helpers.
func Kill(p *os.Process) {
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(p.Pid)).Run()
	_ = p.Kill()
}

// Reap does nothing: Windows has no processes that wait to be collected.
func Reap(*os.Process) {}

// Watch does nothing: see its comment for unix. Not needed as far as we know.
func Watch(*os.Process) (stop func()) { return func() {} }
