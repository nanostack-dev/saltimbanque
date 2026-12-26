package testserver

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Debugged starts a browser that the library has not started, and returns the address of its
// debugging port.
func Debugged(tb testing.TB, args ...string) string {
	tb.Helper()
	dir, err := os.MkdirTemp("", "debugged-")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { // its last processes can still write
		for end := time.Now().Add(10 * time.Second); os.RemoveAll(dir) != nil && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
	})
	args = append(args, "about:blank")                // or the full browser opens a page of its own
	cmd := exec.Command(Browser(tb), append([]string{ //nolint:gosec // the browser of the tests
		"--remote-debugging-port=0", "--user-data-dir=" + dir, "--headless", "--no-sandbox", "--no-first-run", "--no-default-browser-check",
		"--password-store=basic", "--use-mock-keychain",
	}, args...)...)
	out, err := cmd.StderrPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if cmd.Process.Signal(syscall.SIGTERM) != nil { // Windows has none
			_ = cmd.Process.Kill()
		}
		late := time.AfterFunc(5*time.Second, func() { _ = cmd.Process.Kill() })
		defer late.Stop()
		_ = cmd.Wait()
	})
	lines := bufio.NewReader(out)
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			tb.Fatal("the browser does not listen: ", err)
		}
		if _, address, ok := strings.Cut(line, "listening on ws://"); ok {
			go func() { _, _ = io.Copy(io.Discard, lines) }()
			host, _, _ := strings.Cut(address, "/")
			return "http://" + host
		}
	}
}
