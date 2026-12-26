package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// Clock is the time that the pages of a context see: Date, timers, animation frames and
// performance. All pages have the same, also those that open later. Workers keep the real
// time, and so do the waits of this package.
//
// Install it before the page sets the timers that the test is about: a timer that is older
// than the clock stays a real one. The other methods install the clock when nobody did.
//
//	if err := page.Clock().Install(ctx, time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)); err != nil {
//		return err
//	}
//	if _, err := page.Goto(ctx, "/session"); err != nil {
//		return err
//	}
//	return page.Clock().FastForward(ctx, 30*time.Minute)
//
//saltimbanquetest:wrap
type Clock struct{ context *BrowserContext }

// Clock returns the clock that the pages of the context see.
func (c *BrowserContext) Clock() *Clock { return &Clock{c} }

// Clock returns the clock of the context of the page: its other pages see it too.
func (p *Page) Clock() *Clock { return p.context.Clock() }

// Install puts the clock in place. Time runs on from at, or from now.
func (c *Clock) Install(ctx context.Context, at ...time.Time) error {
	if len(at) > 1 {
		return c.context.fail("install the clock", "", fmt.Errorf("%w: it starts at one time, not at %d", ErrInvalid, len(at)))
	}
	return c.set(ctx, "install the clock", "install", append(at, time.Now())[0])
}

// SetFixedTime makes Date stand still at t, while timers run as before.
func (c *Clock) SetFixedTime(ctx context.Context, t time.Time) error {
	return c.set(ctx, "set the fixed time", "setFixedTime", t)
}

// SetSystemTime sets Date to t, as a person does who corrects a watch. No timer runs for it.
func (c *Clock) SetSystemTime(ctx context.Context, t time.Time) error {
	return c.set(ctx, "set the system time", "setSystemTime", t)
}

// FastForward jumps ahead, as when a laptop was closed: each timer that is due runs once.
func (c *Clock) FastForward(ctx context.Context, d time.Duration) error {
	return c.move(ctx, "fast forward", "fastForward", d)
}

// RunFor lets the time pass at once: every timer runs as often as it is due. An exception in
// one of them is the error, after all have run.
func (c *Clock) RunFor(ctx context.Context, d time.Duration) error {
	return c.move(ctx, "run the clock", "runFor", d)
}

// PauseAt jumps ahead to t, as FastForward does, and stops the time there. FastForward and
// RunFor still move it.
func (c *Clock) PauseAt(ctx context.Context, t time.Time) error {
	return c.set(ctx, "pause the clock", "pauseAt", t)
}

// Resume lets the time run again after PauseAt.
func (c *Clock) Resume(ctx context.Context) error {
	return c.call(ctx, "resume the clock", "resume", 0)
}

// Started returns the time at which the clock began, and false while the pages have the real
// time.
func (c *Clock) Started() (time.Time, bool) {
	c.context.browser.mu.Lock()
	defer c.context.browser.mu.Unlock()
	s := &c.context.clock
	return time.UnixMilli(s.time.Origin).UTC(), s.calls > 0
}

// maxTime is the last time that a Date of JavaScript can have, in milliseconds.
const maxTime = 8_640_000_000_000_000

func (c *Clock) set(ctx context.Context, op, method string, t time.Time) error {
	ms := t.UnixMilli()
	if ms < -maxTime || ms > maxTime {
		return c.context.fail(op, "", fmt.Errorf("%w: a page has no date for %s", ErrInvalid, t))
	}
	return c.call(ctx, op, method, ms)
}

func (c *Clock) move(ctx context.Context, op, method string, d time.Duration) error {
	if d < 0 {
		return c.context.fail(op, d.String(), fmt.Errorf("%w: time goes on: SetSystemTime can set it back", ErrInvalid))
	}
	return c.call(ctx, op+" "+d.String(), method, d.Milliseconds())
}

// clockState is what the pages have. turn makes the calls run one after another: a call that
// has it may read the rest. browserState.mu guards the changes.
type clockState struct {
	turn  turn
	calls int
	time  injected.ClockTime
	last  int // the number of the script with the time
}

// call does what a call does to the time of the pages, with the arithmetic of the clock in
// them. So a new document gets one time, and not a list of all calls.
func (s *clockState) call(method string, value, now int64) error {
	t := &s.time
	if s.calls == 0 {
		start := value
		if method == "fastForward" || method == "runFor" || method == "resume" {
			start = now
		}
		*t = injected.ClockTime{At: now, Origin: start, Now: start}
	}
	pass := func(ms int64) {
		t.Ticks += ms
		if !t.Fixed {
			t.Now += ms
		}
	}
	if !t.Paused {
		pass(now - t.At)
	}
	t.At = now
	switch method {
	case "install", "setSystemTime":
		t.Now, t.Fixed = value, false
	case "setFixedTime":
		t.Now, t.Fixed = value, true
	case "fastForward", "runFor":
		pass(value)
	case "pauseAt":
		if value < t.Now {
			return fmt.Errorf("%w: %s is in the past: the pages have %s already", ErrInvalid, showTime(value), showTime(t.Now))
		}
		t.Ticks += value - t.Now
		t.Now, t.Fixed, t.Paused = value, false, true
	case "resume":
		t.Paused = false
	}
	return nil
}

func showTime(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano) }

// call changes the clock of all documents, those that come later first: a document that opens
// meanwhile has the new time either way.
func (c *Clock) call(ctx context.Context, op, method string, value int64) error {
	bc := c.context
	return bc.do(ctx, op, "", func(ctx context.Context) error {
		s := &bc.clock
		if err := s.turn.take(ctx); err != nil {
			return err
		}
		defer s.turn.give()
		next := *s
		if err := next.call(method, value, time.Now().UnixMilli()); err != nil {
			return err
		}
		next.calls++
		engine, start := injected.Clock(string(bc.browser.name)), injected.ClockStart(next.calls, next.time)
		remove := func() {}
		if s.calls == 0 {
			var err error
			if remove, err = install(ctx, bc, driver.InitScript{Source: engine}, nil); err != nil {
				return err
			}
		}
		if _, err := install(ctx, bc, driver.InitScript{Source: start}, nil); err != nil {
			remove()
			return err
		}
		bc.browser.mu.Lock()
		next.last = bc.replaceStart(s.last, start)
		s.calls, s.time, s.last = next.calls, next.time, next.last // others wait for the turn meanwhile
		bc.browser.mu.Unlock()
		defer func() {
			bc.browser.mu.Lock()
			s.time.At = time.Now().UnixMilli() // the real time does not count while timers run
			bc.browser.mu.Unlock()
		}()
		return bc.eachDocument(ctx, func(ctx context.Context, x *execContext) error {
			v, err := x.callFunction(ctx, nil, injected.ClockCall, false, []any{s.calls, method, value})
			var there bool
			if err == nil {
				err = decodeResult(v, &there)
			}
			if err == nil && !there {
				_, err = x.evaluate(ctx, engine+start, false)
			}
			return err
		})
	})
}

// replaceStart drops the script with the time before this one, and returns the number of the
// new one. The old one stays when scripts came between: they would run before the new time.
// browserState.mu is held.
func (c *BrowserContext) replaceStart(last int, start string) int {
	list := c.scripts.list
	number := list[slices.IndexFunc(list, func(s driver.InitScript) bool { return s.Source == start })].Number
	between := func(s driver.InitScript) bool { return last < s.Number && s.Number < number }
	if slices.ContainsFunc(list, between) || slices.ContainsFunc(c.pages, func(p *Page) bool { return slices.ContainsFunc(p.scripts.list, between) }) {
		return number
	}
	if old := slices.IndexFunc(list, func(s driver.InitScript) bool { return s.Number == last }); old >= 0 {
		c.scripts.list = slices.Delete(slices.Clone(list), old, old+1) // the driver reads the old list
		c.sendScripts(nil)
	}
	return number
}

// eachDocument runs fn in the world of the page of every document that can answer, at the same
// time. It returns the first exception. A document that goes away meanwhile is no error.
func (c *BrowserContext) eachDocument(ctx context.Context, fn func(context.Context, *execContext) error) error {
	var worlds []*execContext
	c.browser.mu.Lock()
	for _, p := range c.pages {
		if p.hidden || p.dialog != nil {
			continue
		}
		for _, x := range p.mainWorlds() {
			if x.frame.pending == nil {
				worlds = append(worlds, x)
			}
		}
	}
	c.browser.mu.Unlock()
	answers := make(chan error, len(worlds))
	for _, x := range worlds {
		go func() { answers <- fn(ctx, x) }()
	}
	var first error
	for range worlds {
		err := <-answers
		if _, thrown := errors.AsType[*scriptError](err); first == nil && (thrown || ctx.Err() != nil) {
			first = err
		}
	}
	return first
}
