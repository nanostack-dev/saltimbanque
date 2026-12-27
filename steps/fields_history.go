package steps

import (
	"context"
	"fmt"

	"github.com/nanostack-dev/saltimbanque/internal/bridge"
)

// The verb go: the buttons Back and Forward of the browser.

// Direction is a way through the history of a page.
type Direction string

// The directions of a step with the verb go.
const (
	Back    Direction = "back"
	Forward Direction = "forward"
)

var historyFields = []field[Step]{
	str("go", "Go to the page before in the history, or to the one after it: back or forward.",
		func(s *Step) *string { return (*string)(&s.Go) }).withEnum(string(Back), string(Forward)),
}

var historyVerbs = []verbSpec{
	{name: Go, options: join([]string{"dialog", "responds"}, pageOptions), do: (*runner).move},
}

// directionWords are for the value of go.
var directionWords = map[string]string{
	"previous": "back", "prev": "back", "backward": "back", "backwards": "back", "goback": "back",
	"next": "forward", "forwards": "forward", "ahead": "forward", "goforward": "forward",
}

func (r *runner) move(ctx context.Context, p page, a *action) error {
	return r.expecting(p, a, r.withDialog(a, func(ctx context.Context) error {
		status, err := p.move(ctx, a.Go)
		return r.arrived(ctx, a, status, err)
	}))(ctx)
}

// arrived is for the end of a step that leaves the page. status is 0 without a new answer of the
// server.
func (r *runner) arrived(ctx context.Context, a *action, status int, err error) error {
	if err != nil && r.refusedToLeave() && ctx.Err() == nil {
		return nil // as the step asks
	}
	if err == nil && status >= 400 {
		r.warn(a.result, fmt.Sprintf("the server answered with status %d", status))
	}
	return err
}

func (e enginePage) move(ctx context.Context, to Direction) (status int, err error) {
	delta := -1
	if to == Forward {
		delta = 1
	}
	return bridge.GoHistory(ctx, e.p, delta)
}
