package saltimbanque

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/proctree"
	"github.com/nanostack-dev/saltimbanque/internal/profile"
)

const (
	isDarwin = runtime.GOOS == "darwin"
	// launchLimit applies when the context of Launch has no deadline. The first
	// start on a slow machine reads some 200 MB from disk.
	launchLimit = 60 * time.Second
)

// process is a running browser with its private directory.
type process struct {
	cmd       *exec.Cmd
	profile   *profile.Profile
	downloads string
	commands  *os.File // we write
	messages  *os.File // we read
	output    *tail
	unwatch   func() // ends the watchdog

	ended    chan struct{} // closed when the process is collected and its own data removed
	status   string        // set before ended is closed
	cleanErr error         // set before ended is closed
}

// startProcess starts the browser. Its end is noticed, and cleaned up after, even
// if nobody closes it.
func startProcess(c *launchConfig, executable, proxyAddr string) (*process, error) {
	prof, err := profile.New(c.workDir, c.userData)
	if err != nil {
		return nil, fmt.Errorf("prepare the profile: %w", err)
	}
	p := &process{profile: prof, downloads: prof.Downloads(), output: &tail{}, ended: make(chan struct{})}
	if err := p.spawn(c, executable, proxyAddr); err != nil {
		return nil, errors.Join(err, prof.Remove())
	}
	p.unwatch = proctree.Watch(p.cmd.Process)
	go p.collect()
	return p, nil
}

func (p *process) spawn(c *launchConfig, executable, proxyAddr string) error {
	args, err := c.kind().Command(driver.LaunchOptions{
		Profile: p.profile.UserData(), Headed: c.headed, Proxy: proxyAddr,
		Args: c.chromium.Args, Drop: c.chromium.DropArgs, Sandbox: c.chromium.Sandbox,
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	childIn, commands, err := os.Pipe()
	if err != nil {
		return err
	}
	messages, childOut, err := os.Pipe()
	if err != nil {
		return errors.Join(err, childIn.Close(), commands.Close())
	}
	p.commands, p.messages = commands, messages
	p.cmd = exec.Command(executable, args...)
	p.cmd.Env = browserEnv(c)
	p.cmd.Stdout, p.cmd.Stderr = p.output, p.output
	// A helper that outlives the browser would keep Wait busy through the output pipe.
	p.cmd.WaitDelay = 2 * time.Second
	if err = proctree.ConnectPipes(p.cmd, childIn, childOut); err == nil {
		err = p.cmd.Start()
	}
	// Our copies of the browser's ends must go, or we never see it end.
	err = errors.Join(err, childIn.Close(), childOut.Close())
	if err != nil {
		commands.Close()
		messages.Close()
	}
	return err
}

// collect waits for the end of the browser, ends helpers that are left, and
// removes its data.
func (p *process) collect() {
	proctree.WaitExit(p.cmd.Process)
	p.unwatch() // while the process number is still reserved
	proctree.Kill(p.cmd.Process)
	err := p.cmd.Wait()
	p.status = "exit status 0"
	if err != nil {
		p.status = err.Error()
	}
	proctree.Reap(p.cmd.Process)
	p.messages.Close() // ends the connection even if a stray process holds the pipe
	p.cleanErr = p.profile.Leave()
	close(p.ended)
}

// stop waits a moment for a browser that was asked to close, then kills it. It removes all that
// is left of it.
func (p *process) stop(patience time.Duration) error {
	select {
	case <-p.ended:
		return errors.Join(p.cleanErr, p.profile.Remove())
	case <-time.After(patience):
	}
	proctree.Kill(p.cmd.Process)
	select {
	case <-p.ended:
		return errors.Join(p.cleanErr, p.profile.Remove())
	case <-time.After(closeLimit):
		return errors.New("the browser process does not end")
	}
}

// lastWords explains an unexpected end: the exit status and the last output.
func (p *process) lastWords() string {
	status := "still running, but its connection is closed"
	select {
	case <-p.ended:
		status = p.status
	case <-time.After(time.Second):
	}
	if out := p.output.String(); out != "" {
		return status + "\n" + out
	}
	return status
}

// tail keeps the end of what the browser prints.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

const tailSize = 8 << 10

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if extra := len(t.buf) - tailSize; extra > 0 {
		t.buf = bytes.Clone(t.buf[extra:])
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

var _ io.Writer = (*tail)(nil)

// startError turns a browser that did not come up into a message one can act on.
// The hints follow Playwright's chromium.ts.
func startError(p *process, err error) error {
	out := p.output.String()
	hint := ""
	switch {
	case strings.Contains(out, "No usable sandbox"), strings.Contains(out, "crbug.com/357670"), strings.Contains(out, "crbug.com/638180"):
		hint = "the sandbox of the browser does not work here: allow user namespaces or leave out Sandbox of WithChromium"
	case strings.Contains(out, "Missing X server"), strings.Contains(out, "$DISPLAY"):
		hint = "there is no display: drop the Headed option or run under xvfb-run"
	case strings.Contains(out, "existing browser session"), strings.Contains(out, "ProcessSingleton"):
		hint = profile.ErrInUse.Error()
	case strings.Contains(out, "error while loading shared libraries"):
		hint = "a system library is missing"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		if hint == "" {
			hint = "the browser did not answer in time"
		}
		return fmt.Errorf("%s: %w\n%s", hint, err, out)
	}
	if hint == "" {
		hint = "the browser ended at start"
	}
	return fmt.Errorf("%s: %s", hint, p.lastWords())
}
