package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func openSession(t *testing.T, p *Page) *CDPSession {
	t.Helper()
	s, err := p.Chromium().NewSession(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSessionAnswers(t *testing.T) {
	p := openPage(t)
	ctx, s := testContext(t), openSession(t, p)
	var layout struct{ CSSContentSize struct{ Width float64 } }
	if err := s.Send(ctx, "Page.getLayoutMetrics", nil, &layout); err != nil || layout.CSSContentSize.Width != 1280 {
		t.Errorf("%+v, %v", layout, err)
	}
	var raw json.RawMessage
	if err := s.Send(ctx, "Runtime.evaluate", struct {
		Expression string `json:"expression"`
	}{"6 * 7"}, &raw); err != nil || !strings.Contains(string(raw), "42") {
		t.Errorf("%s, %v", raw, err)
	}
	var wrong []string
	errorHas(t, s.Send(ctx, "Page.getLayoutMetrics", nil, &wrong), "send Page.getLayoutMetrics: the answer does not fit into the result")
	err := s.Send(ctx, "Runtime.evaluate", map[string]any{"expression": make(chan int)}, nil)
	if !errors.Is(err, ErrInvalid) {
		t.Error(err)
	}

	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	err = s.Send(short, "Runtime.evaluate", map[string]any{"expression": "new Promise(() => {})", "awaitPromise": true}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
}

// What the browser says in an error can have a secret in it.
func TestSessionTellsNoSecret(t *testing.T) {
	p := openPage(t)
	p.Context().AddSecrets("hunter2secret")
	own, err := p.Context().Browser().Chromium().NewSession(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*CDPSession{openSession(t, p), own} {
		err, ok := errors.AsType[*Error](s.Send(testContext(t), "No.hunter2secret", nil, nil))
		if !ok || !strings.Contains(err.Reason, "***") || strings.Contains(err.Reason, "hunter2") {
			t.Errorf("%+v", err)
		}
	}
}

// Next works with the events of a session.
func TestNextOfASession(t *testing.T) {
	p := openPage(t)
	ctx := testContext(t)
	own, err := p.Context().Browser().Chromium().NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*CDPSession{openSession(t, p), own} {
		on := func(fn func(json.RawMessage)) *Listener {
			return s.On("Target.targetInfoChanged", func(_ string, params json.RawMessage) { fn(params) })
		}
		if err := s.Send(ctx, "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := Next(ctx, on, func(ctx context.Context) error {
			_, err := p.Goto(ctx, "data:text/html,x")
			return err
		}, nil); err != nil {
			t.Error(err)
		}
		if err := s.Detach(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := Next(ctx, on, nil, nil); !errors.Is(err, ErrClosed) {
			t.Error(err)
		}
	}
}

// A listener that has stopped hears nothing, and one that is slow holds nothing up.
func TestListenersOfASession(t *testing.T) {
	p := openPage(t)
	ctx, s := testContext(t), openSession(t, p)
	var calls atomic.Int64
	l := s.On("Runtime.consoleAPICalled", func(string, json.RawMessage) { calls.Add(1) })
	free := make(chan struct{})
	s.On("Runtime.consoleAPICalled", func(string, json.RawMessage) { <-free })
	if err := s.Send(ctx, "Runtime.enable", nil, nil); err != nil {
		t.Fatal(err)
	}
	script[any](t, p, `() => { console.log(1); console.log(2); }`)
	eventually(t, "a call", func() bool { return calls.Load() == 1 })
	l.Stop()
	close(free)
	script[any](t, p, `() => { console.log(3); }`)
	if err := s.Detach(ctx); err != nil {
		t.Fatal(err)
	}
	<-s.heard
	equal(t, "calls", calls.Load(), 1)
}

func TestSessionEndsWithACrash(t *testing.T) {
	p := openPage(t)
	s := openSession(t, p)
	waiting := make(chan error, 1)
	go func() {
		waiting <- s.Send(testContext(t), "Runtime.evaluate", map[string]any{"expression": "new Promise(() => {})", "awaitPromise": true}, nil)
	}()
	_, _ = p.Goto(testContext(t), "chrome://crash")
	if err := <-waiting; !errors.Is(err, ErrCrashed) {
		t.Error(err)
	}
	<-s.Done()
	if err := s.Send(testContext(t), "Page.enable", nil, nil); !errors.Is(err, ErrCrashed) {
		t.Error(err)
	}
}

// A session of the browser could make a context that goes around the dialer. One of a page
// cannot reach further than the page.
func TestRawPageSessionStaysBehindTheDialer(t *testing.T) {
	b := launchBrowser(t, Dialer(func(context.Context, string, string) (net.Conn, error) {
		return nil, ErrBlocked
	}))
	if _, err := b.Chromium().NewSession(testContext(t)); !errors.Is(err, ErrInvalid) {
		t.Errorf("a session of the browser: %v", err)
	}
	p := pageOf(t, b)
	s := openSession(t, p)
	for method, params := range map[string]map[string]any{
		"Target.attachToBrowserTarget":  nil,
		"Target.createBrowserContext":   {"proxyServer": "direct://", "proxyBypassList": "<-loopback>"},
		"Target.exposeDevToolsProtocol": {"targetId": string(p.id)},
		"Target.setRemoteLocations":     {"locations": []any{map[string]any{"host": "127.0.0.1", "port": 1}}},
		"SystemInfo.getInfo":            nil,
	} {
		err := s.Send(testContext(t), method, params, nil)
		if err == nil || errors.Is(err, ErrClosed) || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("a page can %s: %v", method, err)
		}
	}
}
