package saltimbanque

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

var (
	fillStates  = []string{injected.StateVisible, injected.StateEnabled, injected.StateEditable, injected.StateNotInert}
	focusStates = []string{injected.StateVisible, injected.StateEnabled, injected.StateNotInert}
)

// Fill replaces the value of an input, textarea or editable element. It fails with
// ErrNotApplied when the field is empty afterwards, or when old text is left in it. Any
// other text that the page or maxlength makes of the value is accepted, such as
// (415) 555-0100 for 4155550100. Use ToHaveValue to check the exact text.
func (l *Locator) Fill(ctx context.Context, value string, opts ...ActionOption) error {
	return l.fill(ctx, "fill", value, opts)
}

// Clear empties the field.
func (l *Locator) Clear(ctx context.Context, opts ...ActionOption) error {
	return l.fill(ctx, "clear", "", opts)
}

func (l *Locator) fill(ctx context.Context, op, value string, opts []ActionOption) error {
	cfg, err := newActionConfig(op, opts)
	if err != nil {
		return l.invalidOption(op, err)
	}
	return l.gesture(ctx, op, cfg.force, func(ctx context.Context, s *spot) error {
		if err := s.hydrate(ctx, typeListeners, nil); err != nil {
			return err
		}
		if cfg.trial {
			states := fillStates
			if cfg.force {
				states = nil
			}
			_, err := s.wait(ctx, states...)
			return s.orWait(err, states, nil)
		}
		if cfg.secret {
			if err := s.markSecret(ctx, value); err != nil {
				return err
			}
		}
		b := s.page.beginBarrier()
		defer b.end()
		if err := s.fill(ctx, b, value, cfg); err != nil || cfg.noWait {
			return err
		}
		return s.page.afterInput(b.finish(ctx))
	})
}

func (s *spot) markSecret(ctx context.Context, value string) error {
	el, err := s.reach(ctx)
	if err != nil {
		return err
	}
	defer el.release()
	return el.markSecret(ctx, value)
}

// fill sends text only when the page has confirmed that the field has the focus,
// and checks afterwards that the text went there. It never sends the text twice.
func (s *spot) fill(ctx context.Context, b *navBarrier, value string, cfg actionConfig) error {
	var r injected.FillResult
	a, err := s.frame.adapter(ctx)
	if err != nil {
		return err
	}
	if err := a.ask(ctx, injected.Fill, injected.FillArgs{Query: s.query(), Value: value, Force: cfg.force}, &r); err != nil {
		return err
	}
	if r.Status == injected.Covered {
		r.Status = injected.NotReady // no click is involved: a dialog keeps the focus
	}
	if err := s.verdict(r.Result); err != nil {
		return s.orWait(err, fillStates, nil)
	}
	if r.Input == injected.InputNone {
		if r.Kept == injected.KeptExact || r.Kept == injected.KeptChanged {
			return nil
		}
		return s.keeps(ctx, b, a, r.ID, value, cfg.noWait)
	}
	if err := s.stays(ctx, a); err != nil {
		return err
	}
	if r.Input == injected.InputDelete {
		err = s.page.pressKeys(ctx, "Delete", 0)
	} else {
		err = s.page.insertText(ctx, value)
	}
	if err != nil {
		return s.textArrived(ctx, b, a, 0, err)
	}
	return s.keeps(ctx, b, a, r.ID, value, cfg.noWait)
}

// textArrived handles an error that comes when a text or a key was sent. It drops the error
// when the document has said before that it got more than the first ones.
func (s *spot) textArrived(ctx context.Context, b *navBarrier, in *handle, first int, err error) error {
	if errors.Is(err, errInterrupted) {
		// The document is still there. What it has said is on its way.
		_ = s.page.await(ctx, func() bool { return b.told[in.ctx.js].texts > first || !in.frame().shows(in.ctx.js) })
		err = errContextLost
	}
	told, _ := b.heard(in.ctx.js)
	switch {
	case told.texts > first:
		return s.page.afterInput(err)
	case !retriable(err):
		if errors.Is(err, errPageClosed) {
			return err
		}
		return s.page.afterInput(err)
	}
	if next, _ := b.unguarded(ctx, s); next.texts > first {
		return notKept("another document came while the text was on its way, and got it")
	}
	return err
}

func notKept(reason string) error {
	return &obstacle{kind: ErrNotApplied, final: true, reason: reason}
}

// keepLimit is how long an editor may take to show the text it got.
const keepLimit = time.Second

// keeps checks a field after the text was sent. a is the document of the field.
func (s *spot) keeps(ctx context.Context, b *navBarrier, a *handle, id int64, value string, noWait bool) error {
	until := time.Now().Add(min(keepLimit, time.Until(s.deadline)-roundTrip))
	reason := ""
	for {
		var r injected.FilledResult
		err := b.ask(ctx, noWait, func(ctx context.Context) error {
			return a.ask(ctx, injected.Filled, injected.FilledArgs{ID: id, Selector: s.selector}, &r)
		})
		if reason != "" && errors.Is(err, context.DeadlineExceeded) {
			return notKept(reason)
		}
		if err != nil {
			return s.textArrived(ctx, b, a, 0, err)
		}
		if r.Renamed {
			return &obstacle{kind: ErrNotReady, reason: "the field changed before the text came, and the locator does not find it any more"}
		}
		reason = "the field is empty after the text was sent"
		switch r.Kept {
		case injected.KeptExact, injected.KeptChanged:
			return nil
		case injected.KeptEmpty:
			if strings.TrimSpace(value) == "" {
				return nil
			}
		case injected.KeptOld:
			reason = "the field still has its old text or a part of it"
		case injected.KeptJoined:
			reason = "the field has the old and the new text together"
		}
		if r.Locked != "" {
			return &obstacle{kind: ErrNotReady, reason: "when the text came, the field was " + r.Locked}
		}
		if r.Attached && !r.Focused {
			return notKept(fmt.Sprintf("the focus moved to %s while the text was sent, and %s", r.Active, reason))
		}
		if time.Now().After(until) {
			return notKept(reason)
		}
		if err := pause(ctx, retryPause); err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
	}
}

// Press focuses the element and presses a key or a chord.
func (l *Locator) Press(ctx context.Context, key string, opts ...ActionOption) error {
	const op = "press"
	cfg, err := newActionConfig(op, opts)
	chord, unknown := findKeys(key)
	if err = cmp.Or(err, unknown); err != nil {
		return l.invalidOption(op, err)
	}
	return l.gesture(ctx, op, false, func(ctx context.Context, s *spot) error {
		a, _, err := s.focus(ctx, typeListeners, true, changesText(chord))
		if err != nil || cfg.trial {
			return err
		}
		if err := s.stays(ctx, a); err != nil {
			return err
		}
		b := s.page.beginBarrier()
		defer b.end()
		if err := s.page.pressKeys(ctx, key, cfg.delay); err != nil {
			return s.keysArrived(ctx, b, a, 0, cfg.noWait, err)
		}
		if !cfg.noWait {
			err = b.finish(ctx)
		}
		return s.keysArrived(ctx, b, a, 0, cfg.noWait, err)
	})
}

// changesText reports whether a chord writes into a field, or deletes something there.
func changesText(chord []*key) bool {
	last := chord[len(chord)-1]
	for _, k := range chord[:len(chord)-1] {
		if k.key != "Shift" {
			return false
		}
	}
	return last.text != "" && last.key != "Enter" || last.key == "Backspace" || last.key == "Delete"
}

// keysArrived makes sure that the document got the last key, after the first ones. err is
// what happened since then. It costs a question only when the document has said nothing yet.
func (s *spot) keysArrived(ctx context.Context, b *navBarrier, in *handle, first int, noWait bool, err error) error {
	told, _ := b.heard(in.ctx.js)
	if told.texts > first || err != nil && !retriable(err) && !errors.Is(err, errPageClosed) {
		return s.page.afterInput(err)
	}
	if err == nil {
		err = b.ask(ctx, noWait, func(ctx context.Context) error {
			_, err := in.ctx.evaluate(ctx, "0", false)
			return err
		})
	}
	if told, _ := b.heard(in.ctx.js); told.texts > first {
		return nil
	}
	if err == nil {
		if b.newDialog() {
			return &obstacle{kind: ErrNotReady, reason: "a dialog was in the way of the key"}
		}
		return nil // an open list of options takes keys, and the page does not see them
	}
	err = s.textArrived(ctx, b, in, first, err)
	if retriable(err) {
		return notKept("another document came while the text was on its way, and nothing tells which of the two got it")
	}
	return err
}

// PressSequentially focuses the element and types one key at a time. It stops with
// ErrNotApplied when the page moves the focus away, unless a field for one character
// hands it to the next one, as the fields of a code do.
func (l *Locator) PressSequentially(ctx context.Context, text string, opts ...ActionOption) error {
	const op = "type"
	cfg, err := newActionConfig(op, opts)
	if err != nil {
		return l.invalidOption(op, err)
	}
	return l.gesture(ctx, op, false, func(ctx context.Context, s *spot) error {
		if cfg.secret {
			if err := s.markSecret(ctx, text); err != nil {
				return err
			}
		}
		a, id, err := s.focus(ctx, typeListeners, true, true)
		if err != nil || cfg.trial {
			return err
		}
		if err := s.stays(ctx, a); err != nil {
			return err
		}
		b := s.page.beginBarrier()
		defer b.end()
		return s.typeKeys(ctx, b, a, id, text, cfg)
	})
}

// typeKeys sends each key only when the focus is where the text belongs. The page has
// moved it before the last key, or not at all: so no key goes elsewhere unnoticed.
// a is the document of the element.
func (s *spot) typeKeys(ctx context.Context, b *navBarrier, a *handle, id int64, text string, cfg actionConfig) error {
	keys := []rune(strings.ReplaceAll(text, "\r\n", "\n"))
	for i, r := range keys {
		told, _ := b.heard(a.ctx.js)
		err := s.page.typeText(ctx, string(r), cfg.delay)
		if i == len(keys)-1 {
			if err == nil && !cfg.noWait {
				err = b.finish(ctx)
			}
			return s.keysArrived(ctx, b, a, told.texts, cfg.noWait, err)
		}
		if errors.Is(err, errPageClosed) || retriable(err) {
			return notKept(fmt.Sprintf("the page left after %d of %d characters", i+1, len(keys)))
		}
		if err != nil {
			return s.page.afterInput(err)
		}
		var f injected.FocusResult
		args := injected.FocusedArgs{ID: id, Selector: s.selector, Secret: cfg.secret, Settle: i == len(keys)-2}
		err = b.ask(ctx, cfg.noWait, func(ctx context.Context) error { return a.ask(ctx, injected.Focused, args, &f) })
		if retriable(err) || errors.Is(err, errInterrupted) {
			return notKept(fmt.Sprintf("the page navigated after %d of %d characters", i+1, len(keys)))
		}
		if err != nil {
			return err
		}
		if !f.Focused {
			went := "took the focus away"
			if !f.Lost {
				went = "moved the focus to " + f.Active
			}
			return notKept(fmt.Sprintf("the page %s after %d of %d characters", went, i+1, len(keys)))
		}
	}
	return nil
}

// focus gives the focus to the element, or to something in it that has it
// already, and returns its document and its number. An input that had no focus gets the caret at
// its start, as in Playwright. With keys, an element that can never have the focus
// is fine too when no field has it: a page listens for Escape on the document. With types,
// the keys write, so a field that is locked for a moment must be free.
func (s *spot) focus(ctx context.Context, listeners []string, keys, types bool) (*handle, int64, error) {
	if err := s.hydrate(ctx, listeners, nil); err != nil {
		return nil, 0, err
	}
	a, err := s.frame.adapter(ctx)
	if err != nil {
		return nil, 0, err
	}
	var r injected.FocusResult
	args := injected.FocusArgs{Query: s.query(), Caret: injected.CaretStart, AllowWithin: true, AllowNowhere: keys, Types: types}
	if err := a.ask(ctx, injected.Focus, args, &r); err != nil {
		return nil, 0, err
	}
	states := focusStates
	if r.State == injected.StateEditable {
		states = fillStates
	}
	return a, r.ID, s.orWait(s.verdict(r.Result), states, nil)
}

// Focus focuses the element. On an element that can never have the focus it does
// nothing, as in the browser.
func (l *Locator) Focus(ctx context.Context) error {
	return l.gesture(ctx, "focus", false, func(ctx context.Context, s *spot) error {
		_, _, err := s.focus(ctx, nil, false, false)
		if o, ok := errors.AsType[*obstacle](err); ok && o.state == injected.StateFocusable {
			return nil
		}
		return err
	})
}

// Blur takes the focus away from the element.
func (l *Locator) Blur(ctx context.Context) error {
	return l.gesture(ctx, "blur", false, func(ctx context.Context, s *spot) error {
		var r injected.Result
		if err := s.frame.ask(ctx, injected.Blur, s.query(), &r); err != nil {
			return err
		}
		return s.verdict(r)
	})
}
