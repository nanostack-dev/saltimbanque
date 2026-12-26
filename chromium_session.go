package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// ChromiumBrowser is what only Chromium has. With another browser, its methods fail with
// ErrUnsupported.
//
//saltimbanquetest:plain
type ChromiumBrowser struct{ browser *Browser }

// Chromium gives access to what only Chromium has.
func (b *Browser) Chromium() *ChromiumBrowser { return &ChromiumBrowser{b} }

// ChromiumPage is what only a page of Chromium has. With another browser, its methods fail with
// ErrUnsupported.
//
//saltimbanquetest:wrap
type ChromiumPage struct{ page *Page }

// Chromium gives access to what only Chromium has.
func (p *Page) Chromium() *ChromiumPage { return &ChromiumPage{p} }

// ChromiumFrame is what only a frame of Chromium has. With another browser, its methods fail with
// ErrUnsupported.
//
//saltimbanquetest:wrap
type ChromiumFrame struct{ frame *Frame }

// Chromium gives access to what only Chromium has.
func (f *Frame) Chromium() *ChromiumFrame { return &ChromiumFrame{f} }

var errOnlyChromium = fmt.Errorf("%w: only Chromium has it", ErrUnsupported)

// CDPSession is a session of the Chrome DevTools Protocol, for what this library does not have:
// https://chromedevtools.github.io/devtools-protocol. What it turns on does not reach the library,
// but what it changes in the page does.
//
// It ends with its page, also when that crashes, and then every command fails with ErrClosed. It can
// read files of the machine, so do not hand it to somebody who may only use the page.
//
//saltimbanquetest:wrap
type CDPSession struct {
	browser *Browser
	page    *Page // nil for a session of the browser
	raw     driver.Session
	heard   chan struct{} // closed when the functions have heard the last event

	on        map[string]*topic[func(protocolEvent)] // by the name of the event; browserState.mu guards it
	callbacks callbackQueue
}

type protocolEvent struct {
	method string
	params json.RawMessage
}

// NewSession opens a session with the page and the iframes that share its process.
//
//	session, err := page.Chromium().NewSession(ctx)
//	if err != nil {
//		return err
//	}
//	err = session.Send(ctx, "Emulation.setCPUThrottlingRate", map[string]any{"rate": 4}, nil)
func (p *ChromiumPage) NewSession(ctx context.Context) (s *CDPSession, err error) {
	return p.page.mainFrame().Chromium().NewSession(ctx)
}

// NewSession opens a session with an iframe that has a process of its own, which is so for one of
// another site. For the others it fails with ErrInvalid: they are in the session of the page.
func (f *ChromiumFrame) NewSession(ctx context.Context) (s *CDPSession, err error) {
	p := f.frame.page
	err = f.frame.do(ctx, "open a protocol session", "", nil, func(ctx context.Context) error {
		s, err = p.browser.newSession(ctx, p, p.driver, f.frame.id)
		if errors.Is(err, driver.ErrShared) {
			return fmt.Errorf("%w: the iframe shares the process of the frame around it, so its session is that of the page: use Page.Chromium", ErrInvalid)
		}
		return p.driverError(err)
	})
	return s, err
}

// NewSession opens a session with the browser itself. It fails with ErrInvalid when the browser was
// started with Dialer or Proxy, because such a session could open connections around them.
func (b *ChromiumBrowser) NewSession(ctx context.Context) (*CDPSession, error) {
	const op = "open a protocol session"
	ctx, cancel := withDefaultTimeout(ctx, DefaultActionTimeout)
	defer cancel()
	if b.browser.dial != nil || b.browser.policy.second() != nil {
		return nil, b.browser.fail(op, fmt.Errorf("%w: with Dialer or Proxy, a session of the browser could open connections around them: use that of a page", ErrInvalid))
	}
	s, err := b.browser.newSession(ctx, nil, b.browser.driver, "")
	if err != nil {
		return nil, b.browser.fail(op, err)
	}
	return s, nil
}

// newSession takes a page or the browser as from.
func (b *Browser) newSession(ctx context.Context, p *Page, from any, frame driver.FrameID) (*CDPSession, error) {
	remote, able := from.(driver.Remote)
	if !able {
		return nil, errOnlyChromium
	}
	s := &CDPSession{browser: b, page: p, heard: make(chan struct{}), on: map[string]*topic[func(protocolEvent)]{}}
	s.callbacks.tell = s.tellMissed
	raw, err := remote.NewSession(ctx, frame, s.receive)
	if err != nil {
		return nil, err
	}
	s.raw = raw
	go func() {
		<-raw.Done()
		s.callbacks.mustRun(func() { close(s.heard) })
	}()
	return s, nil
}

// receive gets the events, in their order.
func (s *CDPSession) receive(method string, params json.RawMessage) {
	s.browser.mu.Lock()
	defer s.browser.mu.Unlock()
	var heard []*topic[func(protocolEvent)]
	for _, name := range []string{method, ""} {
		if t := s.on[name]; t != nil && t.heard() {
			heard = append(heard, t)
		}
	}
	if len(heard) > 0 {
		s.callbacks.add(protocolCalls, len(params), func() func() { return callAll(protocolEvent{method, params}, heard...) })
	}
}

// Send sends a command and decodes its answer into result, which may be nil. params is what
// encoding/json makes an object of, or nil.
//
//	var layout struct{ CSSContentSize struct{ Width, Height float64 } }
//	err := session.Send(ctx, "Page.getLayoutMetrics", nil, &layout)
func (s *CDPSession) Send(ctx context.Context, method string, params, result any) error {
	return s.do(ctx, "send "+method, func(ctx context.Context) error {
		var args json.RawMessage
		if params != nil {
			var err error
			if args, err = json.Marshal(params); err != nil {
				return fmt.Errorf("%w: %w", ErrInvalid, err)
			}
		}
		answer, err := s.raw.Send(ctx, method, args)
		if err != nil || result == nil {
			return err
		}
		if err := json.Unmarshal(answer, result); err != nil {
			return fmt.Errorf("the answer does not fit into the result: %w", err)
		}
		return nil
	})
}

// On calls fn for each event with this name, or for all with an empty one. The browser sends the
// events of a domain after its command "enable". params is nil for an event of more than 16 MiB.
//
//	session.On("Animation.animationCreated", func(_ string, params json.RawMessage) { fmt.Printf("%s\n", params) })
//	err := session.Send(ctx, "Animation.enable", nil, nil)
func (s *CDPSession) On(method string, fn func(method string, params json.RawMessage)) *Listener {
	s.browser.mu.Lock()
	t := s.on[method]
	if t == nil {
		t = &topic[func(protocolEvent)]{}
		s.on[method] = t
	}
	s.browser.mu.Unlock()
	return listen(t, func(e protocolEvent) { fn(e.method, e.params) }, s, s.heard)
}

// Done is closed when the session has ended: after Detach, or with its page, iframe or browser.
func (s *CDPSession) Done() <-chan struct{} { return s.raw.Done() }

// Detach ends the session, and with it what it has turned on. It fails with ErrClosed when the
// session has ended already.
func (s *CDPSession) Detach(ctx context.Context) error { return s.do(ctx, "detach", s.raw.Close) }

// do runs a command and builds its error.
func (s *CDPSession) do(ctx context.Context, op string, run func(context.Context) error) error {
	inside := func(ctx context.Context) error {
		err := run(ctx)
		if errors.Is(err, driver.ErrDetached) {
			err = errSessionOver
		}
		return err
	}
	if s.page != nil {
		return s.page.do(ctx, op, "", func(ctx context.Context) error { return s.page.driverError(inside(ctx)) })
	}
	ctx, cancel := withDefaultTimeout(ctx, DefaultActionTimeout)
	defer cancel()
	if err := inside(ctx); err != nil {
		return s.browser.fail(op, err)
	}
	return nil
}

var errSessionOver = fmt.Errorf("%w: the session has ended", ErrClosed)

func (s *CDPSession) tellMissed(kind string, count int) {
	if s.page != nil {
		s.page.remark(missedNote(kind, count))
		return
	}
	s.browser.log.Warn(missedNote(kind, count))
}

func (s *CDPSession) owner() *Browser { return s.browser }

func (s *CDPSession) watch() {} // the program says to the browser itself what it wants

func (s *CDPSession) around(ctx context.Context, op, target string, run func(context.Context) error) error {
	if s.page != nil {
		return s.page.around(ctx, op, target, run)
	}
	ctx, cancel := withDefaultTimeout(ctx, DefaultActionTimeout)
	defer cancel()
	return run(ctx)
}

func (s *CDPSession) failNext(err error) error {
	if s.page != nil && err != nil {
		return s.page.failNext(err)
	}
	if err == nil {
		err = errSessionOver
	}
	return s.browser.fail(nextOp, err)
}

// fail builds the error of an operation on the browser itself.
func (b *Browser) fail(op string, err error) error {
	err = b.rootError(err)
	kind := errorKind(err)
	if errors.Is(err, ErrUnsupported) {
		kind = ErrUnsupported
	}
	e := &Error{Op: op, Kind: kind, Reason: reasonOf(err), Err: err}
	for _, c := range b.everyContext() { // the answer can speak of any of them
		e = c.redact(e)
	}
	return e
}

// everyContext returns those that close now too.
func (b *Browser) everyContext() []*BrowserContext {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Collect(maps.Values(b.contexts))
}
