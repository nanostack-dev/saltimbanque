package saltimbanque

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
)

// Pause keeps the page as it is until somebody presses Enter in the terminal, or ctx ends.
// Meanwhile the browser goes on, so you can look at the page and use it, best in a browser
// with a window. Without a terminal, as in CI, it fails with ErrInvalid at once.
//
//	browser, err := saltimbanque.Launch(ctx, saltimbanque.Headed())
//	// ...
//	err = page.Pause(ctx)
//
// It has no limit of its own. go test ends after 10 minutes unless it gets -timeout 0.
func (p *Page) Pause(ctx context.Context) error {
	const op = "pause"
	return p.perform(ctx, op, "", func(ctx context.Context) error {
		p.browser.mu.Lock()
		gone := p.gone
		p.browser.mu.Unlock()
		if gone != nil {
			return p.fail(op, "", nil, "", gone)
		}
		enter, stop, err := terminal.wait(fmt.Sprintf("paused at %s: press Enter to go on", p.context.hide(p.URL())))
		if err != nil {
			return p.fail(op, "", ErrInvalid, "there is no terminal where somebody could press Enter: take the call of Pause away", err)
		}
		defer stop()
		select {
		case <-enter:
			return nil
		case <-p.goneCh:
			return p.fail(op, "", nil, "", p.goneOr(errPageClosed))
		case <-ctx.Done():
			return p.fail(op, "", nil, "nobody has pressed Enter", ctx.Err())
		}
	})
}

// keyboardReader waits for Enter. A read of a terminal cannot be stopped, so one goroutine
// reads for all calls, from the first one until the program ends.
type keyboardReader struct {
	open func() (io.Reader, io.Writer, error)

	mu      sync.Mutex
	out     io.Writer // nil until it is open
	waiters []chan struct{}
}

// Not the standard input: go test does not pass it on.
var terminal = &keyboardReader{open: func() (io.Reader, io.Writer, error) {
	in, out := "/dev/tty", "/dev/tty"
	if runtime.GOOS == "windows" {
		in, out = "CONIN$", "CONOUT$"
	}
	r, err := os.OpenFile(in, os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	w, err := os.OpenFile(out, os.O_RDWR, 0)
	if err != nil {
		_ = r.Close()
		return nil, nil, err
	}
	return r, w, nil
}}

// wait writes the message and returns a channel that the next Enter closes.
func (k *keyboardReader) wait(message string) (enter <-chan struct{}, stop func(), err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.out == nil {
		in, out, err := k.open()
		if err != nil {
			return nil, nil, err
		}
		k.out = out
		go k.read(in)
	}
	if _, err := fmt.Fprintln(k.out, message); err != nil {
		return nil, nil, err
	}
	c := make(chan struct{})
	k.waiters = append(k.waiters, c)
	return c, func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.waiters = without(k.waiters, c)
	}, nil
}

// read lets the calls go on, the oldest first. When the terminal ends, all of them do.
func (k *keyboardReader) read(in io.Reader) {
	lines := bufio.NewReader(in)
	for {
		_, err := lines.ReadString('\n')
		k.mu.Lock()
		n := min(1, len(k.waiters))
		if err != nil {
			n, k.out = len(k.waiters), nil
		}
		for _, c := range k.waiters[:n] {
			close(c)
		}
		k.waiters = k.waiters[n:]
		k.mu.Unlock()
		if err != nil {
			return
		}
	}
}
