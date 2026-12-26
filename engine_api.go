package saltimbanque

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// This file is the part of the engine that actions, expectations and locators use.
//
//	frames       p.mainFrame, p.frames, h.contentFrame, f.owner, f.visible
//	scripts      f.object, f.eval, f.evalFunc, f.evalHandle, h.call, h.callHandle, h.adopt, h.release
//	geometry     h.box, f.mapping, p.viewport                       (engine_geometry.go)
//	input        p.moveMouse, p.pressMouse, p.releaseMouse, p.clickAt, p.tapAt,
//	             p.pressKeys, p.typeText, p.insertText, p.withModifiers, p.releaseInput (engine_input.go)
//	navigation   p.settle, p.beginBarrier, b.wait, b.end, b.unlessNavigated (engine_barrier.go)
//	proof        b.heard, b.unguarded (engine_told.go): what a document said of input before it left
//	page address p.urlMatcher                                           (engine_url.go)
//	screenshots  h.screenshot, h.markSecret                             (screenshot.go)
//	limits       p.actionContext, p.expectContext, p.fail
//
// A handle belongs to one document. When a call returns an error for which
// retriable is true, resolve the element again. After errNotRouted, errNoLayout and
// errPerspective nothing was done: measure again. Any other error is final.

// world names one of the two JavaScript worlds of a document.
type world = driver.WorldKind

const (
	mainWorld    = driver.Main    // where the scripts of the page run
	utilityWorld = driver.Utility // same DOM, own globals: the page cannot break it
)

// handle is a JavaScript object that the page holds for us.
type handle struct {
	ctx    *execContext
	object driver.Object
}

func (h *handle) frame() *Frame { return h.ctx.frame }

// Errors that mean "the document changed: look the element up again".
var (
	errContextLost = driver.ErrWorldEnded
	errFrameGone   = driver.ErrFrameGone
	errNoNode      = driver.ErrNoNode
)

// Errors of single calls.
var (
	errNoLayout      = driver.ErrNoLayout
	errNotRouted     = driver.ErrNotRouted // nothing was pressed
	errPerspective   = errors.New("the iframe has a 3D perspective transform")
	errInterrupted   = errors.New("a navigation interrupted the script")
	errDownload      = driver.ErrDownload
	errBrowserGone   = fmt.Errorf("%w: the browser process ended", ErrClosed)
	errBrowserClosed = fmt.Errorf("%w: the browser was closed", ErrClosed)
	errContextClosed = fmt.Errorf("%w: the context was closed", ErrClosed)
	errTooManyPages  = fmt.Errorf("the context has %d open pages, so the new one was closed", maxPages)
	errPageClosed    = fmt.Errorf("%w: the page was closed", ErrClosed)
	errPageCrashed   = fmt.Errorf("%w: its renderer process ended", ErrCrashed)
	errPageDownload  = fmt.Errorf("%w: the new page was only a download", ErrClosed)
)

// scriptError is an exception thrown in the page. It is final: the script ran.
type scriptError = driver.ScriptError

// sentError is a failure after the input was on its way: the page may have handled
// it, so the action must not be repeated.
type sentError = driver.SentError

// retriable reports whether the element or its document went away, so that a new
// lookup can succeed. A closed or crashed page, an exception and the end of ctx
// are final.
func retriable(err error) bool {
	return errors.Is(err, errContextLost) || errors.Is(err, errFrameGone) || errors.Is(err, errNoNode)
}

// testHooks run at fixed moments of an action, so that a test can change the
// page there. Set them on Page.hooks before the action.
type testHooks struct {
	beforeAttempt, beforeScreenshot, beforeInput func()
	beforePress, afterPress                      func() // the click guard is armed
	beforeText, afterText                        func()
}

func runHook(fn func()) {
	if fn != nil {
		fn()
	}
}

// mainFrame returns the top frame. It is the same for the life of the page.
func (p *Page) mainFrame() *Frame {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	return p.main
}

// frames returns all frames of the page, parents before children.
func (p *Page) frames() []*Frame {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	return p.main.subtree()
}

// config returns the options of the page's context.
func (p *Page) config() *contextConfig { return &p.context.cfg }

// parentFrame returns nil for the main frame.
func (f *Frame) parentFrame() *Frame { return f.parent }

// currentURL returns the address of the frame.
func (f *Frame) currentURL() string {
	f.page.browser.mu.Lock()
	defer f.page.browser.mu.Unlock()
	return f.url
}

// eval evaluates an expression and decodes its JSON value into out, which may be
// nil. It waits for a document while the frame navigates.
func (f *Frame) eval(ctx context.Context, w world, expression string, out any) error {
	x, err := f.context(ctx, w)
	if err != nil {
		return err
	}
	v, err := x.evaluate(ctx, expression, false)
	if err != nil {
		return err
	}
	return decodeResult(v, out)
}

// evalFunc calls a JavaScript function, given as source, with JSON values or
// handles of the same world. undefined leaves out as it is.
func (f *Frame) evalFunc(ctx context.Context, w world, fn string, out any, args ...any) error {
	x, err := f.context(ctx, w)
	if err != nil {
		return err
	}
	v, err := x.callFunction(ctx, nil, fn, false, args)
	if err != nil {
		return err
	}
	return decodeResult(v, out)
}

// evalHandle is evalFunc for a result that stays in the page. For a primitive
// result the handle is nil and its JSON value is returned; it is nil for undefined.
func (f *Frame) evalHandle(ctx context.Context, w world, fn string, args ...any) (*handle, json.RawMessage, error) {
	x, err := f.context(ctx, w)
	if err != nil {
		return nil, nil, err
	}
	v, err := x.callFunction(ctx, nil, fn, true, args)
	if err != nil {
		return nil, nil, err
	}
	return x.wrap(v), v.JSON, nil
}

// object returns the helper object that source evaluates to. It is built at the
// first use in each document and world, and kept under name. Never release it.
func (f *Frame) object(ctx context.Context, w world, name, source string) (*handle, error) {
	x, err := f.context(ctx, w)
	if err != nil {
		return nil, err
	}
	return x.lazy(ctx, name, source)
}

// call calls a JavaScript function with this = h and decodes the JSON result into
// out, which may be nil. Arguments are JSON values, zero values included, or
// handles of the same world. A promise is awaited.
//
//	err := injected.call(ctx, "function(el, v) { return this.fill(el, v) }", &res, el, "text")
func (h *handle) call(ctx context.Context, fn string, out any, args ...any) error {
	v, err := h.ctx.callFunction(ctx, h, fn, false, args)
	if err != nil {
		return err
	}
	return decodeResult(v, out)
}

// callHandle is call for a result that stays in the page, as in evalHandle.
func (h *handle) callHandle(ctx context.Context, fn string, args ...any) (*handle, error) {
	v, err := h.ctx.callFunction(ctx, h, fn, true, args)
	if err != nil {
		return nil, err
	}
	return h.ctx.wrap(v), nil
}

// release lets the page free the object. It does not wait.
func (h *handle) release() {
	if h != nil {
		h.ctx.js.Release(h.object)
	}
}

// adopt returns the same DOM node as a handle of another world of its document.
func (h *handle) adopt(ctx context.Context, w world) (*handle, error) {
	if h.ctx.js.Kind() == w {
		return h, nil
	}
	x, err := h.frame().context(ctx, w)
	if err != nil {
		return nil, err
	}
	p := h.frame().page
	node, err := p.driver.Adopt(ctx, h.object, x.js)
	if err != nil {
		return nil, p.driverError(err)
	}
	return &handle{ctx: x, object: node}, nil
}

// contentFrame returns the frame inside an iframe element. It returns nil when h
// is not an iframe, or when its frame has not been announced yet: try again.
func (h *handle) contentFrame(ctx context.Context) (*Frame, error) {
	p := h.frame().page
	id, err := p.driver.ContentFrame(ctx, h.object)
	if err != nil {
		return nil, p.driverError(err)
	}
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	f := p.frameIDs[id]
	if f == nil || f.parent == nil || f == h.frame() {
		return nil, nil //nolint:nilnil // documented: not an iframe
	}
	return f, nil
}

// owner returns the iframe element of the frame, in the isolated world of its
// parent. Release it after use.
func (f *Frame) owner(ctx context.Context) (*handle, error) {
	mu := &f.page.browser.mu
	mu.Lock()
	parent, id, detached := f.parent, f.id, f.detached
	mu.Unlock()
	if parent == nil || detached {
		return nil, f.page.goneOr(errFrameGone)
	}
	x, err := parent.context(ctx, utilityWorld)
	if err != nil {
		return nil, err
	}
	element, err := f.page.driver.FrameElement(ctx, id, x.js)
	if err != nil {
		return nil, f.page.driverError(err)
	}
	return &handle{ctx: x, object: element}, nil
}

// Same rule as Playwright's isElementVisible (injected/src/domUtils.ts).
const elementVisibleJS = `function(el) {
	if (!Element.prototype.checkVisibility.call(el)) return false;
	if (getComputedStyle(el).visibility !== 'visible') return false;
	const r = el.getBoundingClientRect();
	return r.width > 0 && r.height > 0;
}`

// visible reports whether every iframe element from the main frame down to f is
// visible. It is true for the main frame.
func (f *Frame) visible(ctx context.Context) (bool, error) {
	for at := f; at.parentFrame() != nil; at = at.parentFrame() {
		el, err := at.owner(ctx)
		if err != nil {
			return false, err
		}
		v, err := el.ctx.callFunction(ctx, nil, elementVisibleJS, false, []any{el})
		el.release()
		if err != nil {
			return false, err
		}
		var ok bool
		if err := decodeResult(v, &ok); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// actionContext adds the default limit of actions when ctx has no deadline.
func (p *Page) actionContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return withDefaultTimeout(ctx, p.config().actionTimeout)
}

// expectContext adds the default limit of expectations when ctx has no deadline.
func (p *Page) expectContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return withDefaultTimeout(ctx, p.config().expectTimeout)
}

func withDefaultTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, d)
}

// reasonOf is the text of an error without the end of its context, which Error
// writes as "(timed out)".
func reasonOf(err error) string {
	timeout := context.DeadlineExceeded.Error()
	reason := strings.TrimSuffix(err.Error(), ": "+timeout)
	if reason == timeout {
		return "the page did not answer"
	}
	return reason
}

// fail builds the error of an operation on this page. The end of the page
// replaces kind, and an *Error passes through as it is.
func (p *Page) fail(op, target string, kind error, reason string, err error) error {
	if e, ok := errors.AsType[*Error](err); ok {
		return e
	}
	for _, final := range []error{ErrCrashed, ErrClosed, ErrInvalid} {
		if errors.Is(err, final) {
			return p.finish(&Error{Op: op, Target: target, Kind: final, Reason: err.Error(), URL: p.URL(), Err: err})
		}
	}
	if reason == "" && err != nil {
		switch s, thrown := errors.AsType[*scriptError](err); {
		case thrown:
			reason = "the script threw " + s.Message
		case kind == nil || errors.Is(kind, ErrNavigation):
			reason = reasonOf(err)
		}
	}
	return p.finish(&Error{Op: op, Target: target, Kind: kind, Reason: reason, URL: p.URL(), Err: err})
}

// blocker finds a page with an open dialog that can share the process of this one, because
// one has opened the other. browserState.mu is held.
func (p *Page) blocker() *Page {
	first := func(q *Page) *Page {
		for q.opener != nil {
			q = q.opener
		}
		return q
	}
	for _, q := range p.context.pages {
		if q != p && q.dialog != nil && first(q) == first(p) {
			return q
		}
	}
	return nil
}

// finish adds what remark has kept, and removes the secrets.
func (p *Page) finish(e *Error) *Error {
	p.browser.mu.Lock()
	if q := p.blocker(); q != nil && errors.Is(e.Err, context.DeadlineExceeded) {
		note := fmt.Sprintf("%s has an open dialog (%s) that nobody has answered. It also stops this page: answer it with OnDialog", cmp.Or(q.main.url, "a page that is opening"), q.dialog.opened.Type)
		if e.Note != "" {
			note = e.Note + "; " + note
		}
		e.Note = note
	}
	if e.Note != "" && p.remarks != "" {
		e.Note += "; "
	}
	e.Note += p.remarks
	p.remarks = ""
	p.browser.mu.Unlock()
	return p.context.redact(e)
}
