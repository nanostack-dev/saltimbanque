package saltimbanque

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// told is what a document has said about the input since a barrier began. It says it at
// once, so it is known also when the document is gone before anybody can ask.
type told struct {
	presses, clicks, texts        int
	missed, stray, blank, release bool
	tapped                        bool // the click of a tap came without a guard
	closed                        bool // it began to leave by itself, and no press reached its page after that
	leaving                       bool // it was about to be replaced when the first input came
	frame                         *Frame
}

// onTold runs with browserState.mu held.
func (p *Page) onTold(e driver.BindingCalled) {
	in := p.frameIDs[e.Frame]
	if in == nil {
		return
	}
	for b := range p.barriers {
		t := b.told[e.World]
		if t.frame == nil {
			t.frame, t.leaving = in, in.leaves()
		}
		switch e.Text {
		case injected.ToldPress:
			t.presses++
		case injected.ToldClick:
			t.clicks++
		case injected.ToldText:
			t.texts++
		case injected.ToldMiss:
			t.missed = true
		case injected.ToldLeaves:
			t.closed = true
		case injected.ToldStray:
			t.stray = true
		case injected.ToldBlank:
			t.blank = true
		case injected.ToldRelease:
			t.release = true
		case injected.ToldTapped:
			t.tapped = true
		}
		b.told[e.World] = t
	}
}

// leaves reports whether the frame, or one around it, waits for another document.
// browserState.mu is held.
func (f *Frame) leaves() bool {
	for ; f != nil; f = f.parent {
		if f.pending != nil {
			return true
		}
	}
	return false
}

// shows reports whether the frame still has the document of this world. browserState.mu is
// held.
func (f *Frame) shows(w driver.World) bool {
	x := f.worlds[utilityWorld]
	return x != nil && x.js == w
}

// heard returns what one document has said since the barrier began, and whether it has left
// since then.
func (b *navBarrier) heard(w driver.World) (t told, left bool) {
	b.page.browser.mu.Lock()
	defer b.page.browser.mu.Unlock()
	t = b.told[w]
	return t, t.frame != nil && !t.frame.shows(w)
}

// replaced reports whether another document has come to a frame that was silent, or comes now.
// A press that another frame has got says nothing of that document.
func (b *navBarrier) replaced(ctx context.Context, f *Frame, w driver.World) (left bool, err error) {
	p := b.page
	p.inFrames(ctx, true, func(ctx context.Context, x *execContext) (driver.Value, error) {
		return x.evaluate(ctx, "0", false) // see unguarded
	})
	err = p.await(ctx, func() bool {
		for _, t := range b.told {
			if t.frame != f && (t.stray || t.blank) {
				left = false
				return true
			}
		}
		left = !f.shows(w)
		return left || f.pending == nil
	})
	return left, err
}

// released reports whether one of these documents has said that a button was released.
func (b *navBarrier) released(in ...*handle) bool {
	return slices.ContainsFunc(in, func(h *handle) bool {
		t, _ := b.heard(h.ctx.js)
		return t.release
	})
}

// tapEnds waits until a document without a guard has the click of a tap, which comes after the
// touch. A touch that nobody got can have none, so the wait ends.
func (b *navBarrier) tapEnds(ctx context.Context) {
	short, cancel := context.WithTimeout(ctx, tapClickLimit)
	defer cancel()
	_ = b.page.await(short, func() bool {
		for _, t := range b.told {
			if t.tapped {
				return true
			}
		}
		return false
	})
}

const tapClickLimit = 500 * time.Millisecond

// unguarded tells of the input that came to documents without a guard. The error says what
// got the press when that was not the element of the spot.
func (b *navBarrier) unguarded(ctx context.Context, s *spot) (all told, wrong error) {
	p := b.page
	p.inFrames(ctx, true, func(ctx context.Context, x *execContext) (driver.Value, error) {
		return x.evaluate(ctx, "0", false) // what a document has said is here before its answer
	})
	p.browser.mu.Lock()
	documents := maps.Clone(b.told)
	p.browser.mu.Unlock()
	for w, t := range documents {
		all.texts += t.texts
		all.stray, all.blank, all.release = all.stray || t.stray, all.blank || t.blank, all.release || t.release
		all.tapped = all.tapped || t.tapped
		if !t.stray {
			continue
		}
		r := injected.Result{Status: injected.Covered, Reason: "one that has left again got the press"}
		if a, err := t.frame.adapter(ctx); err == nil && a.ctx.js == w {
			_ = a.ask(ctx, injected.Stray, injected.StrayArgs{Selector: s.selector}, &r) // or it leaves now
		}
		if r.Status != injected.OK || t.frame != s.frame {
			wrong = errors.New(r.Reason)
		}
	}
	return all, wrong
}
