package saltimbanque

import (
	"context"
	"errors"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// checkSettle is how long a control may take to show its new state.
const checkSettle = time.Second

// Check ticks a checkbox, a radio button or a switch, if it is not ticked yet.
func (l *Locator) Check(ctx context.Context, opts ...ActionOption) error {
	return l.setChecked(ctx, "check", true, opts)
}

// Uncheck clears a checkbox or a switch, if it is ticked or in the mixed state. It clicks
// once, and fails when that click ticks a mixed one, as browsers do. Check it first then.
func (l *Locator) Uncheck(ctx context.Context, opts ...ActionOption) error {
	return l.setChecked(ctx, "uncheck", false, opts)
}

// SetChecked is Check or Uncheck.
func (l *Locator) SetChecked(ctx context.Context, checked bool, opts ...ActionOption) error {
	if checked {
		return l.Check(ctx, opts...)
	}
	return l.Uncheck(ctx, opts...)
}

func (l *Locator) setChecked(ctx context.Context, op string, want bool, opts []ActionOption) error {
	cfg, err := newActionConfig(op, opts)
	if err != nil {
		return l.invalidOption(op, err)
	}
	g := &pointer{cfg: cfg}
	return l.gesture(ctx, op, cfg.force, func(ctx context.Context, s *spot) error {
		state := injected.ReadChecked
		if !want {
			state = injected.ReadUnchecked
		}
		done, err := s.flag(ctx, state)
		if err != nil || done {
			return err
		}
		if !want {
			radio, err := s.flag(ctx, injected.ReadRadio)
			if err != nil {
				return err
			}
			if radio {
				return &obstacle{kind: ErrInvalid, final: true, reason: "a radio button is cleared only by choosing another one"}
			}
		}
		b := s.page.beginBarrier()
		defer b.end()
		id, err := g.click(ctx, s)
		if err != nil || cfg.trial {
			return err
		}
		return s.becomes(ctx, b, id, want, cfg.noWait)
	})
}

// becomes waits for the new state of a control that was clicked. It never leads to
// a second click, which would undo the first.
func (s *spot) becomes(ctx context.Context, b *navBarrier, id int64, want, noWait bool) error {
	state := injected.StateChecked
	if !want {
		state = injected.StateUnchecked
	}
	budget := min(checkSettle, max(0, time.Until(s.deadline)-roundTrip))
	for _, q := range []injected.Query{s.held(id, budget), s.queryFor(budget)} {
		q.Yield = false // the change is on its way
		var r injected.TargetResult
		err := b.ask(ctx, noWait, func(ctx context.Context) error {
			return s.frame.ask(ctx, injected.Target, injected.TargetArgs{Query: q, States: []string{state}}, &r)
		})
		if errors.Is(err, errInterrupted) {
			return nil // the click leads to another page, and nobody waits for it
		}
		if retriable(err) {
			continue // another document came: look there
		}
		if err != nil {
			return err
		}
		switch r.Status {
		case injected.OK, injected.Missing:
			return nil // missing: ticked, and the page took it away
		case injected.Detached:
			continue // drawn again: look at the new one
		}
		reason := "the click did not change the state: it is still not checked"
		if !want {
			reason = "the click did not clear it: it is " + r.Reason
		}
		return &obstacle{kind: ErrNotApplied, final: true, reason: reason}
	}
	return nil
}
