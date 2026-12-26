package saltimbanque

import (
	"context"
	"slices"
	"time"
)

// action is one call of the program that uses a page or a context: a click, a check, a
// navigation. Everything that takes a context goes through perform, so what watches the
// actions sees them all.
type action struct {
	op     string // as Error.Op has it
	target string // as Error.Target has it; perform fills in that of a locator

	context *BrowserContext
	page    *Page    // nil for one of the context
	frame   *Frame   // nil when it is about no frame, or about one that a locator has to find
	locator *Locator // nil without one

	number     int64   // counts the actions of the context that somebody has seen
	parent     *action // the one whose function has made this call, as in Page.Popup
	start, end time.Time
	err        error // what the program gets

	spot  *spot // where the last try has looked for the element
	aimed bool  // observer.aimed has told of it
	shown int64 // the element that watchMarks has shown last, or 1
}

// observer watches the actions of a context. Each function can be nil. The action waits for
// them, so they can use the page, and what is slow goes elsewhere.
type observer struct {
	before func(ctx context.Context, a *action)
	after  func(ctx context.Context, a *action)

	// aimed comes when an element can be hit now: the mouse or a finger is about to go to this
	// point of the main viewport. An action that has to try again aims again.
	aimed func(ctx context.Context, a *action, t *aimed, at point)

	// input comes before the input of a Keyboard, a Mouse or a Touchscreen. The first one has no
	// point.
	input func(ctx context.Context, a *action, at *point)

	// typing comes before each try to change an element without the mouse, as Locator.Fill does.
	// An error ends the try.
	typing func(ctx context.Context, a *action, s *spot) error

	// log gets what the action waits for.
	log func(a *action, text string)
}

// observe adds an observer. It sees the actions that start from now on.
func (c *BrowserContext) observe(o *observer) (stop func()) {
	change := func(edit func([]*observer) []*observer) {
		c.browser.mu.Lock()
		defer c.browser.mu.Unlock()
		list := edit(slices.Clone(c.watching()))
		if len(list) == 0 {
			c.observers.Store(nil)
			return
		}
		c.observers.Store(&list)
	}
	change(func(list []*observer) []*observer { return append(list, o) })
	return func() { change(func(list []*observer) []*observer { return without(list, o) }) }
}

func (c *BrowserContext) watching() []*observer {
	if list := c.observers.Load(); list != nil {
		return *list
	}
	return nil
}

type actionKey struct{}

// actionOf returns the action that ctx belongs to, or nil when nobody watches.
func actionOf(ctx context.Context) *action {
	a, _ := ctx.Value(actionKey{}).(*action)
	return a
}

// perform runs one action and tells those who watch. Without them it costs two looks.
func (c *BrowserContext) perform(ctx context.Context, a action, run func(context.Context) error) error {
	if a.locator != nil {
		a.page = a.locator.page
	}
	if a.page != nil {
		a.page.use()
	}
	if told := c.telling.Load(); told != nil {
		c.awaitWatch(ctx, *told)
	}
	list := c.watching()
	if len(list) == 0 {
		return run(ctx)
	}
	if a.locator != nil {
		a.target = a.locator.String()
	}
	a.context, a.number = c, c.actions.Add(1)
	a.parent = actionOf(ctx)
	inner := context.WithValue(ctx, actionKey{}, &a)
	a.start = time.Now()
	for _, o := range list {
		if o.before != nil {
			o.before(inner, &a)
		}
	}
	a.err = run(inner)
	a.end = time.Now()
	for _, o := range list {
		if o.after != nil {
			o.after(inner, &a)
		}
	}
	return a.err
}

// awaitWatch waits until the browser hears the service workers, or a request that the action
// causes in one of them is missed.
func (c *BrowserContext) awaitWatch(ctx context.Context, told <-chan struct{}) {
	ctx, cancel := withDefaultTimeout(ctx, c.cfg.actionTimeout)
	defer cancel()
	select {
	case <-told:
	case <-c.goneCh:
	case <-ctx.Done(): // the action says so too
	}
}

// tellAim passes on where the mouse goes. ctx is that of the action.
func (p *Page) tellAim(ctx context.Context, t *aimed, at point) {
	a := actionOf(ctx)
	if a == nil {
		return
	}
	a.aimed = true
	for _, o := range p.context.watching() {
		if o.aimed != nil {
			o.aimed(ctx, a, t, at)
		}
	}
}

// tellInput passes on that input comes. ctx is that of the action.
func (p *Page) tellInput(ctx context.Context, at *point) {
	a := actionOf(ctx)
	if a == nil {
		return
	}
	for _, o := range p.context.watching() {
		if o.input != nil {
			o.input(ctx, a, at)
		}
	}
}

// tellTyping passes on where an action looks for its element.
func (a *action) tellTyping(ctx context.Context, s *spot) error {
	for _, o := range a.context.watching() {
		if o.typing != nil {
			if err := o.typing(ctx, a, s); err != nil {
				return err
			}
		}
	}
	return nil
}

// tellLog passes on what the action of ctx waits for. text is not called when nobody listens.
func (c *BrowserContext) tellLog(ctx context.Context, text func() string) {
	list := c.watching()
	if len(list) == 0 {
		return
	}
	a := actionOf(ctx)
	if a == nil {
		return
	}
	for _, o := range list {
		if o.log != nil {
			o.log(a, text())
		}
	}
}

// perform runs an action on the element.
func (l *Locator) perform(ctx context.Context, op string, run func(context.Context) error) error {
	return l.page.context.perform(ctx, action{op: op, locator: l}, run)
}

// around runs an action that contains a function of the program, with the default limit of
// actions. The error of that function goes back as it is.
func (p *Page) around(ctx context.Context, op, target string, run func(context.Context) error) error {
	return p.perform(ctx, op, target, func(ctx context.Context) error {
		ctx, cancel := p.actionContext(ctx)
		defer cancel()
		return run(ctx)
	})
}

func (c *BrowserContext) around(ctx context.Context, op, target string, run func(context.Context) error) error {
	return c.perform(ctx, action{op: op, target: target}, func(ctx context.Context) error {
		ctx, cancel := withDefaultTimeout(ctx, c.cfg.actionTimeout)
		defer cancel()
		return run(ctx)
	})
}

// perform runs an action of a page that builds its errors itself.
func (p *Page) perform(ctx context.Context, op, target string, run func(context.Context) error) error {
	return p.context.perform(ctx, action{op: op, target: target, page: p}, run)
}
