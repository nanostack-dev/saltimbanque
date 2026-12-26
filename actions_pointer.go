package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

var (
	clickStates = []string{injected.StateVisible, injected.StateEnabled, injected.StateStable, injected.StateNotInert}
	hoverStates = []string{injected.StateVisible, injected.StateStable}
)

// pointer is one gesture of the mouse or of a finger on an element. It keeps what a try learned
// for the next one.
type pointer struct {
	cfg     actionConfig
	hover   bool
	finger  bool   // a tap
	from    *point // where the mouse was before
	nudged  bool   // the mouse was moved once onto what covers the element
	onCover bool   // and it is still there
	stale   int64  // element that the locator did not find any more when the press came
	scrolls int    // how often the page around an iframe was scrolled
	carries bool   // something is being dragged, and it can cover the target
	dragged *aimed // what it is
	pressed point  // where the button went down for the drag

	// held checks the point where a drag takes hold, before the button goes down.
	held func(ctx context.Context, at point) error
}

// aimed is an element that can be hit now.
type aimed struct {
	spot    *spot
	adapter *handle // of the document that the element is in
	id      int64
	guard   int64 // 0: none
	at      point // in the main viewport
	inFrame point // the same in that of its frame
	finger  bool  // it gets a tap
}

func (l *Locator) invalidOption(op string, err error) error {
	return l.page.fail(op, l.String(), nil, "", err)
}

// Click clicks the middle of the element. Of an inline element it takes the first text
// or child, and it does not press a link or a button inside the element when there is
// another place, so a click on a label ticks its box and follows no link.
//
// Click succeeds when the element got the press. The page may hide, replace, remove or
// disable the element at that moment, and the browser then sends no click event. A menu
// that opens on the press wants exactly that. A list of suggestions that closes when
// its input loses the focus does not: no user can choose from it either. Both look the
// same from here, so it is not an error, but the Note of the next Error tells of it.
func (l *Locator) Click(ctx context.Context, opts ...ActionOption) error {
	return l.click(ctx, "click", 0, opts)
}

// DblClick clicks twice, which makes the page see a double click.
func (l *Locator) DblClick(ctx context.Context, opts ...ActionOption) error {
	return l.click(ctx, "double click", 2, opts)
}

func (l *Locator) click(ctx context.Context, op string, count int, opts []ActionOption) error {
	cfg, err := newActionConfig(op, opts)
	if err != nil {
		return l.invalidOption(op, err)
	}
	if count > 0 {
		cfg.count = count
	}
	g := &pointer{cfg: cfg}
	return l.gesture(ctx, op, cfg.force, func(ctx context.Context, s *spot) error {
		_, err := g.click(ctx, s)
		return err
	})
}

// Hover moves the mouse onto the element.
func (l *Locator) Hover(ctx context.Context, opts ...ActionOption) error {
	cfg, err := newActionConfig("hover", opts)
	if err != nil {
		return l.invalidOption("hover", err)
	}
	g := &pointer{cfg: cfg, hover: true}
	return l.gesture(ctx, "hover", cfg.force, g.moveOnto)
}

// click makes one try and returns the element that got it.
func (g *pointer) click(ctx context.Context, s *spot) (id int64, err error) {
	t, err := g.aim(ctx, s)
	if err != nil {
		return 0, err
	}
	if g.cfg.trial {
		return t.id, nil
	}
	s.page.tellAim(ctx, t, t.at)
	return t.id, g.press(ctx, t)
}

func (g *pointer) moveOnto(ctx context.Context, s *spot) error {
	t, err := g.aim(ctx, s)
	if err != nil || g.cfg.trial {
		return err
	}
	defer t.disarm()
	p := s.page
	p.tellAim(ctx, t, t.at)
	b := p.beginBarrier()
	defer b.end()
	err = p.withModifiers(ctx, g.cfg.modifiers, func() error { return p.moveMouse(ctx, s.frame, t.at) })
	if err != nil {
		return notRouted(err)
	}
	v, err := t.verdict(ctx, false)
	if t.guard != 0 && retriable(err) {
		return g.proven(ctx, t, b)
	}
	if err != nil {
		return ignoreLost(err)
	}
	return missed(v)
}

// aim waits until the element can be hit and arms the guard, which checks in the
// page that the event really reaches the element, and swallows it if it does not.
func (g *pointer) aim(ctx context.Context, s *spot) (*aimed, error) {
	listeners, states, guard := pressListeners, clickStates, injected.GuardMouse
	if g.hover {
		listeners, states, guard = hoverListeners, hoverStates, injected.GuardHover
	}
	if g.finger {
		guard = injected.GuardTouch
	}
	if g.cfg.trial {
		guard = injected.GuardDrag // a hit test without a guard: no event follows
	}
	if g.cfg.force {
		states, guard = nil, injected.GuardNone
	}
	var press *injected.Aim
	if guard == injected.GuardMouse || guard == injected.GuardTouch {
		press = g.aimOf(guard)
	}
	if err := s.hydrate(ctx, listeners, press); err != nil {
		return nil, err
	}
	return g.aimWith(ctx, s, s.query(), states, guard)
}

func (g *pointer) aimOf(guard string) *injected.Aim {
	aim := &injected.Aim{Scroll: injected.ScrollAuto, Guard: guard, Hovered: g.stale}
	if g.cfg.noScroll {
		aim.Scroll = injected.ScrollNone
	}
	if at := g.cfg.position; at != nil {
		aim.Position = &injected.Point{X: at.X, Y: at.Y}
	}
	return aim
}

func (g *pointer) aimWith(ctx context.Context, s *spot, q injected.Query, states []string, guard string) (*aimed, error) {
	if g.from == nil {
		from, err := s.page.pointerAt(ctx)
		if err != nil {
			return nil, err
		}
		g.from = &from
	}
	aim := g.aimOf(guard)
	if g.onCover {
		q.BudgetMS, q.Yield = min(q.BudgetMS, int(nudgeLook.Milliseconds())), false
	}
	a, err := s.frame.adapter(ctx)
	if err != nil {
		return nil, err
	}
	var r injected.TargetResult
	if err := a.ask(ctx, injected.Target, injected.TargetArgs{Query: q, States: states, Aim: aim, Found: s.found}, &r); err != nil {
		return nil, err
	}
	if g.onCover && r.Status != injected.OK {
		if err := g.goBack(ctx, s.page); err != nil {
			return nil, err
		}
	}
	g.onCover = false
	if r.Status == injected.Covered && r.State == "" && !g.nudged && (guard == injected.GuardMouse || guard == injected.GuardHover) {
		g.nudged, g.onCover = true, true
		if err := s.nudge(ctx, point(r.Point)); err != nil {
			return nil, err
		}
	}
	if g.cfg.noScroll && r.State == injected.StateInView {
		r.Reason += ", and NoScroll keeps it there"
	}
	if err := s.verdict(r.Result); err != nil {
		if o, ok := errors.AsType[*obstacle](err); ok && o.missing != nil && g.stale != 0 {
			o.reason += " since the mouse came onto the element, which changed it"
		}
		if g.onCover {
			return nil, err // look again at once, with the mouse there
		}
		var look *injected.Aim // without scrolling: that is for the next try
		if r.Status == injected.Covered && r.State == "" || r.State == injected.StateInView {
			look = &injected.Aim{Position: aim.Position, Scroll: injected.ScrollNone, Guard: injected.GuardDrag}
		}
		return nil, s.orWait(err, states, look)
	}
	t := &aimed{spot: s, adapter: a, id: r.ID, guard: r.Guard, at: point(r.Point), inFrame: point(r.Point), finger: g.finger}
	if err := g.place(ctx, t); err != nil {
		t.disarm()
		return nil, err
	}
	return t, nil
}

// nudgeLook is how long a cover may take to go away when the mouse is on it.
const nudgeLook = 300 * time.Millisecond

// goBack moves the mouse to where it was before the action.
func (g *pointer) goBack(ctx context.Context, p *Page) error {
	return p.moveMouse(ctx, nil, *g.from)
}

// nudge moves the mouse onto what covers the element: some covers go away when the
// mouse moves, and Playwright never moves it there. It does not stay there: a toast
// that is about to close stops its clock for as long as the mouse is on it.
func (s *spot) nudge(ctx context.Context, at point) error {
	m, err := s.frame.mapping(ctx)
	if err == nil {
		err = s.page.moveMouse(ctx, s.frame, m.toMain(at))
	}
	if errors.Is(err, errNotRouted) || errors.Is(err, errNoLayout) || errors.Is(err, errPerspective) {
		return nil
	}
	return err
}

// place converts the point of an element to the main viewport, and checks that nothing in the
// pages around its iframe covers it.
func (g *pointer) place(ctx context.Context, t *aimed) error {
	s := t.spot
	if !s.displaced() {
		return nil
	}
	m, err := s.frame.mapping(ctx)
	if errors.Is(err, errNoLayout) || errors.Is(err, errPerspective) {
		return &obstacle{kind: ErrNotReady, reason: err.Error()}
	}
	if err != nil {
		return err
	}
	t.at = m.toMain(t.at)
	if g.cfg.force || len(s.path) == 0 {
		return nil
	}
	outer, err := s.shows(ctx, t.at)
	if o, ok := errors.AsType[*obstacle](err); ok && !g.cfg.noScroll {
		if err := g.scrollAround(ctx, outer, t.at); err != nil {
			return err
		}
		return o
	}
	return err
}

// displaced reports whether the points of the document are others in the main viewport.
func (s *spot) displaced() bool { return len(s.path) > 0 || s.page.config().page.Mobile }

// shows checks a point of the main viewport against every iframe on the way, and
// returns the first one that does not get it.
func (s *spot) shows(ctx context.Context, at point) (iframe, error) {
	width, height, err := s.page.viewport(ctx)
	if err != nil {
		return iframe{}, err
	}
	if at.X < 0 || at.Y < 0 || at.X >= width || at.Y >= height {
		return s.path[0], &obstacle{kind: ErrNotReady, reason: "outside of the viewport"}
	}
	for _, outer := range s.path {
		m, err := outer.frame.mapping(ctx)
		if err != nil {
			return outer, err
		}
		var r injected.HitTestResult
		args := injected.HitTestArgs{ID: outer.id, Point: injected.Point(m.fromMain(at))}
		if err := outer.frame.ask(ctx, injected.HitTest, args, &r); err != nil {
			return outer, err
		}
		if err := s.verdict(r.Result); err != nil {
			return outer, err
		}
	}
	return iframe{}, nil
}

// scrollToJS scrolls everything around an element until a point is at a part of the
// height and the width of the scroller.
const scrollToJS = `function(x, y, part) {
	const root = document.scrollingElement;
	const { get: parentOf } = Object.getOwnPropertyDescriptor(Node.prototype, 'parentElement'); // a form can hide it
	for (let e = parentOf.call(this); e; e = parentOf.call(e)) {
		if (e !== root && e.scrollHeight <= e.clientHeight && e.scrollWidth <= e.clientWidth)
			continue;
		const box = e === root ? { left: 0, top: 0, width: innerWidth, height: innerHeight } : e.getBoundingClientRect();
		const { scrollLeft, scrollTop } = e;
		e.scrollBy({ left: x - box.left - box.width * part, top: y - box.top - box.height * part, behavior: 'instant' });
		x -= e.scrollLeft - scrollLeft;
		y -= e.scrollTop - scrollTop;
	}
}`

// scrollAround tries another scroll position of the page around an iframe. The
// script in the iframe scrolls by itself, but it cannot see a sticky header there.
func (g *pointer) scrollAround(ctx context.Context, outer iframe, at point) error {
	m, err := outer.frame.mapping(ctx)
	if err != nil {
		return err
	}
	el, err := (&spot{frame: outer.frame}).element(ctx, outer.id)
	if err != nil {
		return err
	}
	defer el.release()
	part := []float64{0.9, 0.5, 0.1}[g.scrolls%3]
	g.scrolls++
	local := m.fromMain(at)
	if err := el.call(ctx, scrollToJS, nil, local.X, local.Y, part); err != nil {
		return err
	}
	return pause(ctx, scrollArrives)
}

// scrollArrives is the time that an iframe with its own process needs to learn that
// the page around it was scrolled. Nothing tells when it has.
const scrollArrives = 100 * time.Millisecond

// press clicks and proves that the element got it. It asks for another try only
// when the guard swallowed the whole gesture, so that no page ever gets two.
func (g *pointer) press(ctx context.Context, t *aimed) error {
	p := t.spot.page
	defer t.disarm()
	runHook(p.hooks.beforePress)
	if err := t.spot.stays(ctx, t.adapter); err != nil {
		return err
	}
	t.remember("")
	guarded := t.guard != 0
	t.spot.overlays = nil // an overlay that comes now must not lead to a second press
	b := p.beginBarrier()
	defer b.end()
	err := p.withModifiers(ctx, g.cfg.modifiers, func() error {
		if err := p.travel(ctx, t.at, g.cfg.steps); err != nil {
			return err
		}
		if t.guard == 0 {
			return g.send(ctx, t, g.cfg.count)
		}
		return g.gestures(ctx, t, b)
	})
	runHook(p.hooks.afterPress)
	if err != nil {
		if _, pressed := errors.AsType[*sentError](err); !pressed {
			return notRouted(err)
		}
		told, left := b.heard(t.adapter.ctx.js)
		switch {
		case !guarded:
		case left && told.clicks >= max(g.cfg.count, 1): // the browser can forget to answer for an iframe that goes
			return nil
		case errors.Is(err, errPageClosed) && told.presses == 0:
			return err
		case retriable(err):
			return g.proven(ctx, t, b)
		}
		return p.afterInput(err)
	}
	if g.cfg.noWait {
		return nil
	}
	return p.afterInput(b.finish(ctx))
}

// send moves the mouse there and clicks, or taps.
func (g *pointer) send(ctx context.Context, t *aimed, count int) error {
	p, f := t.spot.page, t.spot.frame
	if g.finger {
		return p.tapAt(ctx, f, t.at)
	}
	return p.clickAt(ctx, f, t.at, g.cfg.button, count, g.cfg.delay)
}

// gestures sends each click of a double or triple click and proves it.
func (g *pointer) gestures(ctx context.Context, t *aimed, b *navBarrier) error {
	p := t.spot.page
	count := max(g.cfg.count, 1)
	downloads := p.downloadsSoFar()
	for n := 1; n <= count; n++ {
		var err error
		if n == 1 || g.finger {
			err = g.send(ctx, t, 1)
		} else {
			err = p.pressAt(ctx, t.at, g.cfg.button, n, g.cfg.delay)
		}
		if err != nil {
			return err
		}
		v, err := t.outcome(ctx, b, n < count, g.cfg.noWait)
		for err == nil && v != nil && (v.Strayed || v.Held && b.newDialog()) {
			if v.Strayed {
				v, err = g.finish(ctx, t, b, n, n < count)
			} else if err = p.releaseMouse(ctx, g.cfg.button, n); err != nil { // the dialog took the release
				err = &sentError{Err: err}
			} else {
				v, err = t.outcome(ctx, b, n < count, g.cfg.noWait)
			}
		}
		if err != nil {
			return err
		}
		if v == nil { // the element or its whole document went away
			if t.guard != 0 {
				return g.proven(ctx, t, b)
			}
			return nil
		}
		if v.Stale {
			// The mouse itself can be the cause: a button "Following" that reads "Unfollow"
			// under the mouse. The locator finds it again only when the mouse has left.
			g.stale = t.id
			if !g.finger {
				if err := g.goBack(ctx, p); err != nil {
					return err
				}
			}
		}
		if v.Stuck {
			if err := p.freeFinger(ctx, t.spot.frame, t.at); err != nil && !retriable(err) {
				return err
			}
		}
		if v.Missed {
			return missed(*v)
		}
		// The document is there and saw nothing, so a dialog or another document got it.
		if v.Silent && !v.Framed && (!g.cfg.noWait || !b.navigated()) {
			byDialog := b.newDialog()
			switch {
			case byDialog && t.isHit(ctx):
				n-- // send it again
				continue
			case n == 1 && (byDialog || !v.Attached): // an iframe can have taken its place
				return missed(*v)
			case v.Attached:
				if left, err := b.replaced(ctx, t.spot.frame, t.adapter.ctx.js); err != nil {
					return p.afterInput(err)
				} else if left {
					return g.proven(ctx, t, b)
				}
				return &obstacle{kind: ErrCovered, final: true, reason: "the press went to another frame, which came over the element or its iframe"}
			}
		}
		if n == count {
			t.judge(*v)
		}
		if v.Downloads && !g.cfg.noWait {
			p.mainFrame().awaitDownload(ctx, downloads)
		}
	}
	return nil
}

// finish presses again where the element went while the button was down. The page
// does not see that press, only its release. It returns no verdict when the element
// is gone or covered: then the page has what it wanted.
func (g *pointer) finish(ctx context.Context, t *aimed, b *navBarrier, n int, keep bool) (*injected.StopResult, error) {
	s := t.spot
	var r injected.FinishResult
	err := t.adapter.ask(ctx, injected.Finish, injected.FinishArgs{Guard: t.guard}, &r)
	if err != nil {
		return nil, &sentError{Err: err}
	}
	if r.Status != injected.OK {
		t.remember(t.lost("moved the element away"))
		t.disarm()
		return nil, nil
	}
	at := point(r.Point)
	if s.displaced() {
		m, err := s.frame.mapping(ctx)
		if err != nil {
			return nil, &sentError{Err: err}
		}
		at = m.toMain(at)
	}
	t.at = at
	if g.finger {
		err = s.page.tapAt(ctx, nil, at)
	} else {
		err = s.page.pressAt(ctx, at, g.cfg.button, n, 0)
	}
	if err != nil {
		return nil, &sentError{Err: err}
	}
	return t.outcome(ctx, b, keep, g.cfg.noWait)
}

// proven decides about a gesture whose guard is gone with its document. The document said
// at once what reached the element, and a new one says that a press came without a guard.
// Both can be silent: a document that is being replaced still gets input, but the browser
// does not listen to it any more.
func (g *pointer) proven(ctx context.Context, t *aimed, b *navBarrier) error {
	js, count := t.adapter.ctx.js, max(g.cfg.count, 1)
	// The element has often caused the change itself, with the press. Not so when the new
	// document was asked for before.
	done := func(told told) bool { return told.clicks >= count || told.presses > 0 && !told.leaving }
	err := t.spot.page.await(ctx, func() bool {
		// Without a wait for the navigation, the old document is still there.
		return !t.spot.frame.shows(js) || done(b.told[js]) || b.told[js].missed
	})
	if err != nil {
		return err
	}
	const came = "another document came before the input"
	left := &obstacle{kind: ErrNotReady, reason: came}
	told, _ := b.heard(js)
	switch {
	case done(told):
		return nil
	case told.missed, g.hover:
		return left
	}
	next, got := b.unguarded(ctx, t.spot)
	if g.finger && !next.stray {
		b.tapEnds(ctx) // the click can still reach an element that has come after the touch
		next, got = b.unguarded(ctx, t.spot)
	}
	switch {
	case told.presses > 0 && !next.release, got == nil && next.stray && count == 1:
		return nil
	case got != nil && next.stray:
		return &obstacle{kind: ErrCovered, final: true, reason: came + ", and " + got.Error()}
	case g.finger && !next.tapped && (next.blank || next.release): // another try could be a second click
	case next.stray, next.blank, next.release, told.closed:
		return left
	}
	return &obstacle{kind: ErrNotApplied, final: true, reason: came + ", and nothing tells which of the two got the press"}
}

// outcome reads the verdict of the guard. A dialog, or a navigation that the server has
// not answered, holds it back, and proves nothing: the press may have been swallowed
// before. outcome returns nil when the guard is gone with its document.
func (t *aimed) outcome(ctx context.Context, b *navBarrier, keep, noWait bool) (*injected.StopResult, error) {
	guard := *t // the question can outlive this function
	answer := make(chan injected.StopResult, 1)
	ask := func(ctx context.Context) error {
		v, err := guard.verdict(ctx, keep)
		answer <- v
		return err
	}
	var v injected.StopResult
	err := b.ask(ctx, noWait, ask)
	if err == nil {
		v = <-answer
		if v.Silent && !noWait && b.navigated() {
			// A new document may have got the press. This one is gone then.
			if err = b.finish(ctx); err == nil {
				v, err = guard.verdict(ctx, keep)
			}
		}
	}
	switch {
	case errors.Is(err, errInterrupted), retriable(err):
		return nil, nil
	case err != nil && ctx.Err() != nil && b.navigated():
		return nil, &sentError{Err: b.finish(ctx)}
	case err != nil:
		return nil, &sentError{Err: err}
	}
	t.guard = guard.guard
	return &v, nil
}

// isHit reports whether a press at the same point would reach the element now.
func (t *aimed) isHit(ctx context.Context) bool {
	s := *t.spot
	s.path = append(slices.Clip(s.path), iframe{s.frame, t.id})
	_, err := s.shows(ctx, t.at)
	return err == nil
}

// judge takes a note when the last gesture got no click event.
func (t *aimed) judge(v injected.StopResult) {
	if v.Arrived && !v.Clicked && !v.Declined {
		what := "replaced or removed the element"
		if v.Attached {
			what = "hid or covered the element"
		}
		if v.Disabled {
			what = "disabled the element"
		}
		t.remember(t.lost(what))
	}
}

// lostClick is a click that arrived as a press only. Many pages want exactly that,
// so it is not an error, but it explains why a later step may fail.
type lostClick struct {
	document *document
	note     string
}

func (t *aimed) lost(what string) string {
	if t.finger {
		return "the last tap touched " + t.spot.locator + ", but the page " + what + " before the browser sent the click"
	}
	return "the last click pressed " + t.spot.locator + ", but the page " + what + " before the button was released, so it got no click event"
}

func (t *aimed) remember(note string) {
	p := t.spot.page
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	p.lostClick = lostClick{document: p.main.current, note: note}
}

func missed(v injected.StopResult) error {
	switch {
	case v.Silent && !v.Framed:
		return &obstacle{kind: ErrNotReady, reason: "the press did not reach the element: a dialog or another frame was in the way"}
	case !v.Missed:
		return nil
	case v.Cover != "":
		return &obstacle{kind: ErrCovered, reason: v.Reason}
	}
	return &obstacle{kind: ErrNotReady, reason: v.Reason}
}

func notRouted(err error) error {
	if errors.Is(err, errNotRouted) {
		return &obstacle{kind: ErrNotReady, reason: err.Error()}
	}
	return err
}

// ignoreLost drops the errors that a new document causes after the input.
func ignoreLost(err error) error {
	if retriable(err) {
		return nil
	}
	return err
}

// afterInput handles an error that comes when the input was sent. A page that is
// gone because of it has handled it.
func (p *Page) afterInput(err error) error {
	switch {
	case errors.Is(err, errPageClosed):
		return nil
	case errors.Is(err, errDelay):
		return &obstacle{reason: errDelay.Error()}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		reason := "the page did not finish handling the input"
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		if p.dialog != nil {
			reason = fmt.Sprintf("the page shows a dialog (%s) that nobody has answered", p.dialog.opened.Type)
		}
		return &obstacle{reason: reason}
	}
	return ignoreLost(err)
}

// navigating reports whether the main frame is on its way to another document.
func (p *Page) navigating() bool {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	return p.main.pending != nil
}

// finish is wait with an error for the caller of an action.
func (b *navBarrier) finish(ctx context.Context) error {
	err := b.wait(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		return &obstacle{kind: ErrNavigation, reason: reasonOf(err)}
	}
	return err
}

// verdict asks the guard what became of the events, and removes it unless keep is set.
func (t *aimed) verdict(ctx context.Context, keep bool) (injected.StopResult, error) {
	var v injected.StopResult
	if t.guard == 0 {
		return v, nil
	}
	err := t.adapter.ask(ctx, injected.StopGuard, injected.StopArgs{Guard: t.guard, Keep: keep}, &v)
	if err == nil && !keep && !v.Strayed && !v.Silent && !v.Held {
		t.guard = 0
	}
	if err == nil && v.Status == injected.Missing {
		return v, &obstacle{kind: ErrNotApplied, final: true, reason: "nothing tells whether the element got the press: its guard is gone, but the document is not"}
	}
	return v, err
}

// disarm removes the guard, if it is still there, without waiting.
func (t *aimed) disarm() {
	if t.guard == 0 {
		return
	}
	t.adapter.send(injected.StopGuard, injected.StopArgs{Guard: t.guard, Drop: true})
	t.guard = 0
}
