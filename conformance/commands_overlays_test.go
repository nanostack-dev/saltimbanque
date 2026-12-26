package conformance

import (
	"context"
	"errors"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{
		prefixes: map[string]func(*runner, *args){
			// overlay LOCATOR [stays] [times=N] do COMMAND ...
			//
			// The command runs with the time of the action that waits. {COMMAND; ...} is a list.
			"overlay": func(r *runner, a *args) {
				l := locate(r.at(), a.next())
				var opts []saltimbanque.HandlerOption
				for word := a.next(); word != "do"; word = a.next() {
					times, ok := strings.CutPrefix(word, "times=")
					switch {
					case ok:
						opts = append(opts, saltimbanque.Times(atoi(times)))
					case word == "stays":
						opts = append(opts, saltimbanque.StaysVisible())
					default:
						failf("overlay does not know %q", word)
					}
				}
				list := []string{a.rest()}
				if strings.HasPrefix(list[0], "{") {
					list = strings.Split(strings.Trim(list[0], "{}"), ";")
				}
				handler := func(ctx context.Context, got *saltimbanque.Locator) error {
					if got != l {
						return errors.New("another locator")
					}
					r.mu.Lock()
					r.overlayCalls++
					r.mu.Unlock()
					inner := *r
					inner.ctx = ctx
					for _, command := range list {
						if err := attempt(func() { inner.do(&args{text: strings.TrimSpace(command)}) }); err != nil {
							return err
						}
					}
					return nil
				}
				r.overlayStops = append(r.overlayStops, r.page.AddLocatorHandler(l, handler, opts...))
				a.text = ""
			},
		},
		commands: map[string]func(*runner, *args){
			// overlay-calls N: since the last time
			"overlay-calls": func(r *runner, a *args) {
				r.mu.Lock()
				got := r.overlayCalls
				r.overlayCalls = 0
				r.mu.Unlock()
				equal(got, atoi(a.next()))
			},
			// click-if-visible LOCATOR OTHER clicks the other one
			"click-if-visible": func(r *runner, a *args) {
				l, other := locate(r.at(), a.next()), locate(r.at(), a.next())
				visible, err := l.IsVisible(r.ctx)
				check(err)
				if visible {
					check(other.Click(r.ctx))
				}
			},
			"no-overlays": func(r *runner, _ *args) {
				for _, l := range r.overlayStops {
					l.Stop()
				}
			},
		},
	})
}
