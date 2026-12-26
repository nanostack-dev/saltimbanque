package saltimbanque

import (
	"context"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// SelectText selects the text of the element, or the content of a field, and gives it the
// focus if it can have it. It takes the option Force.
func (l *Locator) SelectText(ctx context.Context, opts ...ActionOption) error {
	const op = "select text"
	cfg, err := newActionConfig(op, opts)
	if err != nil {
		return l.invalidOption(op, err)
	}
	return l.gesture(ctx, op, cfg.force, func(ctx context.Context, s *spot) error {
		var r injected.Result
		if err := s.frame.ask(ctx, injected.SelectText, injected.SelectTextArgs{Query: s.query(), Force: cfg.force}, &r); err != nil {
			return err
		}
		return s.orWait(s.verdict(r), []string{injected.StateVisible}, nil)
	})
}
