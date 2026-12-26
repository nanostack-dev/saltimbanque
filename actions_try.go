package saltimbanque

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// Every action, read and expectation is a function that tries once. retry calls it
// until it works, and looks the element up again each time.

// obstacle says why a try could not go on. The next try can succeed, unless the
// obstacle is final.
type obstacle struct {
	kind    error // one of the Err values
	reason  string
	final   bool
	busy    bool             // the frame has a document, which has not answered: that says nothing about it
	state   string           // of the element, see injected.Result
	matches []injected.Match // of an ambiguous selector
	missing *spot            // where nothing was found
	cause   error            // for Error.Err

	// wait returns when the page has changed enough for another try. It is set when
	// the try has sent no input.
	wait func(context.Context) error
}

func (o *obstacle) Error() string { return o.reason }

// passing reports an obstacle that every try meets for a moment. A look that was cut
// short there says less than the look before it.
func (o *obstacle) passing() bool {
	return o.reason == "" || o.busy || o.state == injected.StateStable && o.reason == "not seen at rest yet"
}

const (
	pollSlice = time.Second           // one call polls so long in the page, then Go looks around
	firstLook = pollSlice / 10        // and the first one, so that the reason is known when the caller cancels
	roundTrip = 30 * time.Millisecond // kept free at the end, so that the page can still give its reason
)

// attempts is how one method of a locator is repeated.
type attempts struct {
	op      string
	locator *Locator
	instant bool // answers with what is there now
	late    bool // the first look happens even when no time is left

	skipBusy    bool // an instant answer takes a frame that does not answer for one that is not there
	quickFrames bool // do not wait for iframes: without them the check passes
	overlays    bool // the functions of AddLocatorHandler come first
}

// act runs what reads an element, with the default limit for actions.
func (l *Locator) act(ctx context.Context, op string, try func(context.Context, *spot) error) error {
	return l.attempt(ctx, attempts{op: op}, try)
}

func (l *Locator) attempt(ctx context.Context, a attempts, try func(context.Context, *spot) error) error {
	a.locator = l
	return l.perform(ctx, a.op, func(ctx context.Context) error {
		ctx, cancel := l.page.actionContext(ctx)
		defer cancel()
		return a.run(ctx, try)
	})
}

// change is act for an action. With force, nobody closes an overlay for it.
func (l *Locator) change(ctx context.Context, op string, force bool, try func(context.Context, *spot) error) error {
	return l.attempt(ctx, attempts{op: op, overlays: !force}, try)
}

// gesture is change for what uses the mouse, the keyboard or the focus. A page has one of
// each: of two clicks at the same time, one would get the events of the other.
func (l *Locator) gesture(ctx context.Context, op string, force bool, try func(context.Context, *spot) error) error {
	return l.change(ctx, op, force, inTurn(try))
}

func inTurn(try func(context.Context, *spot) error) func(context.Context, *spot) error {
	return func(ctx context.Context, s *spot) error { return s.takeTurn(ctx, false, try) }
}

// takeTurn runs try with the turn to use the page. A try that cannot start yet gives it
// back while it waits, so that the others go first: one of them may be what it waits for.
// With keep, a try that works leaves the turn to the caller.
func (s *spot) takeTurn(ctx context.Context, keep bool, try func(context.Context, *spot) error) error {
	once := func() error {
		if err := ctx.Err(); err != nil {
			return err // take would also blame an action that is not there
		}
		if s.page.gesture.take(ctx) != nil {
			return &obstacle{reason: "another action on this page has not ended"}
		}
		s.hasTurn = true
		err := try(ctx, s)
		s.hasTurn = false
		if err != nil || !keep {
			s.page.gesture.give()
		}
		return err
	}
	err := once()
	if o, ok := errors.AsType[*obstacle](err); ok && o.wait != nil {
		if err := o.wait(ctx); err != nil {
			if ctx.Err() != nil && isOnlyTheEnd(err) {
				return o // the page has said that much
			}
			return err
		}
		return once()
	}
	return err
}

// focusPause is the time between two tries to take the focus from an element that holds
// on to it. Each try sends events to the page, and none tells when it would work.
const focusPause = 100 * time.Millisecond

// orWait adds to an obstacle what has to come true before another try.
func (s *spot) orWait(err error, states []string, aim *injected.Aim) error {
	if o, ok := errors.AsType[*obstacle](err); ok && !o.final {
		o.wait = func(ctx context.Context) error {
			var r injected.TargetResult
			if err := s.frame.ask(ctx, injected.Target, injected.TargetArgs{Query: s.query(), States: states, Aim: aim}, &r); err != nil {
				return err
			}
			err := s.verdict(r.Result)
			if err == nil && o.state == injected.StateFocused {
				return pause(ctx, focusPause)
			}
			if now, ok := errors.AsType[*obstacle](err); ok {
				switch {
				case now.missing != nil && o.missing != nil:
					return o // it may know why
				case errors.Is(now.kind, ErrCovered) && !slices.Contains(states, injected.StateStable):
					now.kind = ErrNotReady // only the mouse waits for rest, and only it can be covered
				}
			}
			return err
		}
	}
	return err
}

func (a attempts) run(ctx context.Context, try func(context.Context, *spot) error) error {
	if err := a.locator.invalid(a.op); err != nil {
		return err
	}
	c := a.locator.page.context
	c.tellLog(ctx, func() string { return "waiting for " + a.locator.String() })
	told := ""
	var last *obstacle
	var passed *overlay // its function has run for the next try
	for first := true; ; first = false {
		began := time.Now()
		err := a.once(ctx, first, passed, try)
		if err == nil {
			return nil
		}
		passed = nil
		if o, ok := errors.AsType[*overlaid](err); ok {
			c.tellLog(ctx, func() string { return "  the function for an overlay runs" })
			if err = a.locator.page.closeOverlay(ctx, o.by); err == nil {
				passed = o.by
				continue
			}
		}
		if o, ok := errors.AsType[*obstacle](err); ok {
			if o.busy && a.skipBusy {
				o.kind, o.busy = ErrNotReady, false
			}
			if last == nil || o.final || !o.passing() {
				last = o
			}
			if last.reason != told {
				told = last.reason
				c.tellLog(ctx, func() string { return "  " + told })
			}
			if o.final || a.instant && !o.busy || a.quickFrames && errors.Is(o.kind, ErrNotFound) {
				return a.failure(ctx, last, nil)
			}
			err = nil
		} else if ctx.Err() == nil && retriable(err) {
			err = nil
		}
		if err == nil {
			err = a.rest(ctx, last != nil, began)
		}
		if err != nil {
			return a.failure(ctx, last, err)
		}
	}
}

// once makes one try, from the main frame down.
func (a attempts) once(ctx context.Context, first bool, passed *overlay, try func(context.Context, *spot) error) error {
	deadline, _ := ctx.Deadline()
	if first && a.late {
		var cancel context.CancelFunc
		ctx, cancel = lookAnyway(ctx)
		defer cancel()
	}
	p := a.locator.page
	if err := p.settle(ctx); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return &obstacle{kind: ErrNavigation, reason: reasonOf(err)}
		}
		return err
	}
	runHook(p.hooks.beforeAttempt)
	s := &spot{page: p, frame: p.mainFrame(), visible: true, deadline: deadline, instant: a.instant, first: first}
	if a.overlays {
		if err := s.findOverlays(ctx, passed); err != nil {
			return err
		}
	}
	if root := a.locator.root; root != nil {
		if err := s.descend(ctx, root); err != nil {
			return err
		}
	}
	frames, selector := a.locator.hops()
	for _, selector := range frames {
		s.instant = a.instant || a.quickFrames
		if err := s.enter(ctx, selector); err != nil {
			return err
		}
	}
	selector, err := s.owners(ctx, selector)
	if err != nil {
		return err
	}
	s.selector, s.instant, s.locator = selector, a.instant, a.locator.String()
	if by := actionOf(ctx); by != nil {
		by.spot = s
		if typing[a.op] {
			if err := by.tellTyping(ctx, s); err != nil {
				return err
			}
		}
	}
	return try(ctx, s)
}

// typing are the actions that change an element without the mouse.
var typing = map[string]bool{"clear": true, "fill": true, "press": true, "select": true, "type": true, "upload": true}

// lookGrace is how long the first look may go on after the deadline.
const lookGrace = 500 * time.Millisecond

// lookAnyway returns a context for a look that happens even when ctx has no time
// left, as in Playwright. A cancelled ctx still ends it.
func lookAnyway(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > lookGrace {
		return context.WithCancel(ctx)
	}
	look, cancel := context.WithTimeout(context.WithoutCancel(ctx), lookGrace)
	stop := context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.Canceled) {
			cancel()
		}
	})
	return look, func() { stop(); cancel() }
}

// rest waits between two tries. A try that polled in the page has waited enough.
func (a attempts) rest(ctx context.Context, explained bool, began time.Time) error {
	// Another look would be too short to say more than "it moves".
	if deadline, ok := ctx.Deadline(); ok && explained && time.Until(deadline) < 2*roundTrip {
		<-ctx.Done()
	}
	if time.Since(began) < retryPause {
		return pause(ctx, retryPause)
	}
	return ctx.Err()
}

// failure builds the final error from the last obstacle and the error that ended
// the tries, if any.
func (a attempts) failure(ctx context.Context, last *obstacle, err error) error {
	p := a.locator.page
	target := a.locator.String()
	if err != nil && ctx.Err() == nil || errorKind(err) != nil {
		return p.fail(a.op, target, nil, "", err)
	}
	if last == nil {
		last = &obstacle{reason: "the page did not answer"}
	}
	e := &Error{Op: a.op, Target: target, Kind: last.kind, Reason: last.reason, URL: p.URL()}
	if err != nil {
		if !isOnlyTheEnd(err) {
			e.Reason = reasonOf(err) // it names what the page was busy with
		}
		e.Err = endOf(ctx)
	}
	if errors.Is(e.Err, context.Canceled) {
		e.Reason += ", then the caller cancelled"
	}
	if last.cause != nil {
		if e.Err != nil {
			e.Err = fmt.Errorf("%w: %w", e.Err, last.cause)
		} else {
			e.Err = last.cause
		}
	}
	matches := last.matches
	if last.missing != nil && !a.instant && !a.quickFrames && !errors.Is(e.Err, context.Canceled) {
		matches = last.missing.explain(ctx)
	}
	e.Matches = describeMatches(matches, &p.context.secrets)
	return p.withoutSecrets(e)
}

// isOnlyTheEnd reports an error that says nothing but that a context is over.
func isOnlyTheEnd(err error) bool {
	says := reasonOf(err)
	return says == reasonOf(context.DeadlineExceeded) || says == context.Canceled.Error()
}

// endOf is the end of a context with the reason that its owner gave.
func endOf(ctx context.Context) error {
	err, cause := ctx.Err(), context.Cause(ctx)
	if cause == nil || errors.Is(cause, err) {
		return err
	}
	return fmt.Errorf("%w: %w", err, cause)
}

// withoutSecrets removes values that were typed with Secret, see redact. It also
// adds the note about the last click.
func (p *Page) withoutSecrets(e *Error) *Error {
	p.browser.mu.Lock()
	if p.lostClick.document == p.main.current {
		e.Note = p.lostClick.note
	}
	p.browser.mu.Unlock()
	return p.finish(e)
}

// spot is where a try looks: a selector in a frame. It lives as long as the try.
type spot struct {
	page     *Page
	frame    *Frame
	selector string
	locator  string         // as the user wrote it, for messages
	path     []iframe       // the iframes around frame, outermost first
	visible  bool           // all of them are visible
	inert    injected.Inert // nil: all of them take input
	deadline time.Time
	instant  bool
	first    bool      // nothing is known yet of why it could have to wait
	hasTurn  bool      // to use the page: do not keep it waiting
	hydrated *document // its scripts had their time
	found    int64     // the element that the last look of hydrate has found, or 0
	overlays *overlays // to look for first; nil without one, and once the page got input
}

// iframe is an iframe element on the way to a frame.
type iframe struct {
	frame *Frame // that holds the element
	id    int64
}

// leaveLimit is how long an input waits for an iframe that is about to show another
// document. A server that does not answer keeps the old one there.
const leaveLimit = 2 * time.Second

// stays fails when the input belongs to the next document of the frame. One that meets the
// change of a document leaves no proof. in is the document that the input is for.
func (s *spot) stays(ctx context.Context, in *handle) error {
	p := s.page
	if p.navigating() {
		return errContextLost
	}
	short, cancel := context.WithTimeout(ctx, leaveLimit)
	defer cancel()
	gone := false
	err := p.await(short, func() bool {
		gone = !s.frame.shows(in.ctx.js)
		return gone || !s.frame.leaves()
	})
	switch {
	case gone:
		return errContextLost
	case err != nil && short.Err() != nil && ctx.Err() == nil:
		return nil
	}
	return err
}

// budget is how long the next call may poll in the page.
func (s *spot) budget() time.Duration {
	left := time.Until(s.deadline) - roundTrip
	switch {
	case s.instant || left <= 0:
		return 0
	case s.overlays != nil && (s.overlays.elsewhere || s.frame.parent != nil):
		return min(left, overlayLook)
	case !s.visible || s.inert != nil: // only a walk from the top can see a change
		return min(left, 100*time.Millisecond)
	case s.first:
		return min(left, firstLook)
	case left < pollSlice*4/3: // no short slice at the end
		return left
	}
	return pollSlice
}

func (s *spot) query() injected.Query {
	return s.queryFor(s.budget())
}

func (s *spot) queryFor(budget time.Duration) injected.Query {
	ambiguity := 0
	if !s.instant {
		ambiguity = min(injected.AmbiguityMS, int(max(0, time.Until(s.deadline)).Milliseconds()))
	}
	return injected.Query{
		Selector: s.selector, Strict: true, FrameVisible: s.visible, FrameInert: s.inert,
		BudgetMS: int(budget.Milliseconds()), AmbiguityMS: ambiguity, Yield: s.hasTurn, Overlays: s.overlaysHere(),
	}
}

// held is a query for an element of an earlier answer.
func (s *spot) held(id int64, budget time.Duration) injected.Query {
	q := s.queryFor(budget)
	q.Selector, q.ID = "", id
	return q
}

// warmChild sends the script to the only iframe of a document, which is the one that an
// action enters next. It takes 10 ms, and another process can do it at the same time.
func (f *Frame) warmChild(ctx context.Context) {
	var child *Frame
	for _, inner := range f.page.frames() {
		if inner.parent != f {
			continue
		}
		if child != nil {
			return // most of them would get it for nothing
		}
		child = inner
	}
	if child != nil {
		go func() { _, _ = child.adapter(ctx) }() // the action asks again, and reports it
	}
}

// enter moves into the iframe that the selector finds.
func (s *spot) enter(ctx context.Context, selector string) (err error) {
	s.frame.warmChild(ctx)
	if s.selector, err = s.owners(ctx, selector); err != nil {
		return err
	}
	var r injected.ResolveResult
	if err := s.frame.ask(ctx, injected.Resolve, injected.ResolveArgs{Query: s.query(), IFrame: true}, &r); err != nil {
		return err
	}
	if err := s.verdict(r.Result); err != nil {
		if o, ok := errors.AsType[*obstacle](err); ok && o.missing != nil {
			o.reason = "no iframe matches " + describeSelector(selector)
		}
		return err
	}
	el, err := s.element(ctx, r.ID)
	if err != nil {
		return err
	}
	defer el.release()
	inner, err := el.contentFrame(ctx)
	if err != nil {
		return err
	}
	if inner == nil {
		return &obstacle{kind: ErrNotReady, reason: "the iframe has no document yet"}
	}
	s.into(inner, r)
	return nil
}

// into goes into an iframe whose element was found.
func (s *spot) into(inner *Frame, r injected.ResolveResult) {
	if string(r.Inert) == "null" {
		r.Inert = nil
	}
	s.path = append(s.path, iframe{s.frame, r.ID})
	s.frame, s.visible, s.inert = inner, r.Visible, r.Inert
}

// verdict turns the status of an answer into an error, nil for OK.
func (s *spot) verdict(r injected.Result) error {
	if s.overlays != nil {
		if err := s.overlays.seen(s, r); err != nil {
			return err
		}
	}
	o := &obstacle{kind: ErrNotReady, reason: r.Reason, state: r.State}
	switch r.Status {
	case injected.OK:
		return nil
	case injected.Detached:
		return errNoNode
	case injected.Missing:
		if ref, ok := strings.CutPrefix(s.selector, "aria-ref="); ok && !strings.Contains(ref, " >> ") {
			o.kind, o.final = ErrNotFound, true // nothing in the page brings it back
			o.reason = ref + " is not in the last snapshot of its frame: take a new one with AriaForAI"
			return o
		}
		here := *s
		o.kind, o.missing = ErrNotFound, &here
		return s.orWait(o, nil, nil)
	case injected.Ambiguous:
		o.kind, o.final, o.matches = ErrAmbiguous, true, r.Matches
	case injected.Failed:
		o.kind, o.final = ErrInvalid, true
	case injected.Covered:
		o.kind = ErrCovered
	case injected.Unmet:
		o.kind = ErrExpectation
	}
	return o
}

// element returns the node of an earlier answer. Release it after use.
func (s *spot) element(ctx context.Context, id int64) (*handle, error) {
	a, err := s.frame.adapter(ctx)
	if err != nil {
		return nil, err
	}
	h, err := a.callHandle(ctx, injected.Function(injected.Element), id)
	if err == nil && h == nil {
		err = errNoNode
	}
	return h, err
}

// reach waits until the element has the states and returns its node.
func (s *spot) reach(ctx context.Context, states ...string) (*handle, error) {
	id, err := s.wait(ctx, states...)
	if err != nil {
		return nil, err
	}
	return s.element(ctx, id)
}

// wait waits until the element has the states and returns its number.
func (s *spot) wait(ctx context.Context, states ...string) (int64, error) {
	var r injected.TargetResult
	if err := s.frame.ask(ctx, injected.Target, injected.TargetArgs{Query: s.query(), States: states}, &r); err != nil {
		return 0, err
	}
	return r.ID, s.verdict(r.Result)
}

// explainLimit bounds the search for near matches after the time of a step is over.
const explainLimit = time.Second

// explain looks for elements that come close to the selector.
func (s *spot) explain(ctx context.Context) []injected.Match {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), explainLimit)
	defer cancel()
	var r injected.ExplainResult
	if s.frame.ask(ctx, injected.Explain, injected.ExplainArgs{Selector: s.selector}, &r) != nil {
		return nil // the step has its reason, near matches are only a hint
	}
	return r.Matches
}

// documentLimit is how long a try waits for the document of a frame, and for its first answer.
const documentLimit = 2 * time.Second

// adapter returns the injected script of the frame's document.
func (f *Frame) adapter(ctx context.Context) (*handle, error) {
	short, cancel := context.WithTimeout(ctx, documentLimit)
	defer cancel()
	a, err := f.script(short)
	if err == nil || short.Err() == nil || ctx.Err() != nil {
		return a, err
	}
	f.page.browser.mu.Lock()
	there := f.parent == nil || f.worlds[utilityWorld] != nil
	f.page.browser.mu.Unlock()
	if there { // its script computes, or the machine is slow
		return nil, &obstacle{reason: "the page did not answer", busy: true}
	}
	return nil, &obstacle{kind: ErrNotReady, reason: "the frame has no document yet"}
}

func (f *Frame) script(ctx context.Context) (*handle, error) {
	c := f.page.context
	source := c.source()
	if c.pageScript == "" {
		a, err := f.object(ctx, utilityWorld, "adapter", source)
		return a, c.engineError(err)
	}
	for {
		// The two worlds have to be of one document.
		x, err := f.context(ctx, mainWorld)
		if err == nil {
			_, err = x.lazy(ctx, "engines", c.pageScript)
		}
		if err != nil {
			return nil, c.engineError(err)
		}
		a, err := f.object(ctx, utilityWorld, "adapter", source)
		if err != nil {
			return nil, c.engineError(err)
		}
		if now, err := f.context(ctx, mainWorld); err != nil || now == x {
			return a, err
		}
	}
}

// engineError tells that a script of SelectorEngine cannot be read. It is part of a larger
// one, which works without it.
func (c *BrowserContext) engineError(err error) error {
	if e, ok := errors.AsType[*scriptError](err); ok && len(c.cfg.engines) > 0 {
		return &obstacle{kind: ErrInvalid, final: true, reason: "SelectorEngine: " + e.Error()}
	}
	return err
}

// source is the injected script for this context.
func (c *BrowserContext) source() string {
	c.sourceOnce.Do(func() {
		o := injected.Options{
			Browser: string(c.browser.name), TestIDAttribute: c.cfg.testIDAttribute,
			Mobile: c.cfg.page.Mobile, Engines: c.cfg.engines,
		}
		if len(o.Engines) > 0 {
			o.EnginesKey = "saltimbanque-" + rand.Text() // the page cannot guess it
		}
		c.script = injected.Source(o)
		if slices.ContainsFunc(o.Engines, func(e selectorEngine) bool { return e.InPage }) {
			c.pageScript = injected.PageEngines(o.EnginesKey, o.Engines)
		}
	})
	return c.script
}

// abortLimit bounds the last question to a page after the time of a step is over.
const abortLimit = 500 * time.Millisecond

// ask calls a function of the injected script. When ctx ends first, the script
// stops too, so that it does nothing after the action has failed, and out gets
// what its last look has found.
func (f *Frame) ask(ctx context.Context, m injected.Method, args, out any) error {
	a, err := f.adapter(ctx)
	if err != nil {
		return err
	}
	return a.ask(ctx, m, args, out)
}

// ask is frame.ask for one document. It fails with errContextLost when the frame has
// another one now.
func (h *handle) ask(ctx context.Context, m injected.Method, args, out any) error {
	number := h.frame().page.calls.Add(1)
	err := h.call(ctx, injected.Function(m), out, args, number)
	if err == nil || ctx.Err() == nil {
		return err
	}
	last, cancel := context.WithTimeout(context.WithoutCancel(ctx), abortLimit)
	defer cancel()
	var found json.RawMessage
	if h.call(last, injected.Function(injected.Abort), &found, number) == nil && len(found) > 0 && string(found) != "null" {
		return json.Unmarshal(found, out)
	}
	return err
}

// send calls a function of the injected script without waiting for it.
func (h *handle) send(m injected.Method, args any) {
	if list, err := callArguments(h.ctx.js, []any{args}); err == nil {
		h.ctx.js.Post(driver.Call{Source: injected.Function(m), Function: true, This: &h.object, Args: list})
	}
}
