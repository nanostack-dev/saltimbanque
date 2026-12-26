package saltimbanque

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestPause(t *testing.T) {
	keys, press := io.Pipe()
	var screen bytes.Buffer
	before := terminal
	terminal = &keyboardReader{open: func() (io.Reader, io.Writer, error) { return keys, &screen, nil }}
	defer func() { terminal = before }()

	p := openPage(t)
	content(t, p, "<p>text")
	paused := func() chan error {
		done := make(chan error, 1)
		go func() { done <- p.Pause(testContext(t)) }()
		eventually(t, "it waits", func() bool {
			terminal.mu.Lock()
			defer terminal.mu.Unlock()
			return len(terminal.waiters) == 1
		})
		return done
	}

	done := paused()
	equal(t, "the page answers", script[string](t, p, "document.querySelector('p').textContent"), "text")
	if _, err := io.WriteString(press, "\n"); err != nil {
		t.Fatal(err)
	}
	do(t, <-done)
	if text := screen.String(); !strings.Contains(text, "paused at about:blank: press Enter to go on\n") {
		t.Errorf("the terminal shows %q", text)
	}

	// A call that has ended takes no key from the next one.
	failsWith(t, p.Pause(within(t, 50*time.Millisecond)), context.DeadlineExceeded, "nobody has pressed Enter")
	done = paused()
	if _, err := io.WriteString(press, "\n"); err != nil {
		t.Fatal(err)
	}
	do(t, <-done)

	done = paused()
	do(t, p.Close())
	failsWith(t, <-done, ErrClosed)
	failsWith(t, p.Pause(testContext(t)), ErrClosed)
	_ = press.Close()
}

// The address in the terminal shows no secret, and a second page waits for its own key.
func TestPauseOfTwoPages(t *testing.T) {
	keys, press := io.Pipe()
	var screen bytes.Buffer
	before := terminal
	terminal = &keyboardReader{open: func() (io.Reader, io.Writer, error) { return keys, &screen, nil }}
	defer func() { terminal = before }()

	server := startServer(t)
	one, two := openPage(t), openPage(t)
	one.Context().AddSecrets("sk_live_1234")
	_, err := one.Goto(testContext(t), server.Prefix+"/empty.html?token=sk_live_1234")
	do(t, err)
	first, second := make(chan error, 1), make(chan error, 1)
	waits := func(n int) {
		eventually(t, "it waits", func() bool {
			terminal.mu.Lock()
			defer terminal.mu.Unlock()
			return len(terminal.waiters) == n
		})
	}
	go func() { first <- one.Pause(testContext(t)) }()
	waits(1)
	go func() { second <- two.Pause(testContext(t)) }()
	waits(2)
	if _, err := io.WriteString(press, "\n"); err != nil {
		t.Fatal(err)
	}
	do(t, <-first)
	waits(1)
	// The end of the terminal lets everybody go on.
	_ = press.Close()
	do(t, <-second)
	if text := screen.String(); strings.Contains(text, "sk_live") || !strings.Contains(text, "/empty.html?token=") {
		t.Errorf("the terminal shows %q", text)
	}
}

func TestPauseWithoutATerminal(t *testing.T) {
	before := terminal
	terminal = &keyboardReader{open: func() (io.Reader, io.Writer, error) { return nil, nil, errors.New("no such device") }}
	defer func() { terminal = before }()
	p := openPage(t)
	start := time.Now()
	failsWith(t, p.Pause(testContext(t)), ErrInvalid, "there is no terminal", "take the call of Pause away")
	if d := time.Since(start); d > time.Second {
		t.Errorf("it took %s", d)
	}
}
