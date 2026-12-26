package conformance

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{
		commands: map[string]func(*runner, *args){
			// hear-workers page|service notes each worker that starts, what it writes and its end;
			// with "running", the service workers that run already
			"hear-workers": func(r *runner, a *args) {
				switch what := a.next(); what {
				case "page":
					r.page.OnWorker(r.meetWorker)
				case "service":
					r.context.Chromium().OnServiceWorker(r.meetWorker)
				case "running":
					list, err := r.context.Chromium().ServiceWorkers(r.ctx)
					check(err)
					for _, w := range list {
						r.meetWorker(w)
					}
				default:
					failf("no workers of a %q", what)
				}
			},
			// worker N eval JS | want VALUE JS | soon VALUE JS | handle NAME JS
			"worker": func(r *runner, a *args) {
				n := atoi(a.next())
				var w *saltimbanque.Worker
				r.soon(func() error {
					r.mu.Lock()
					defer r.mu.Unlock()
					if n >= len(r.workers) {
						return fmt.Errorf("only %d workers have started", len(r.workers))
					}
					w = r.workers[n]
					return nil
				})
				evaluate := func(js string) (out any) {
					check(w.Evaluate(r.ctx, js, &out))
					return out
				}
				switch what := a.next(); what {
				case "eval":
					check(w.Evaluate(r.ctx, a.rest(), nil))
				case "want":
					want := parseJSON(a.next())
					equal(evaluate(a.rest()), want)
				case "soon":
					want, js := parseJSON(a.next()), a.rest()
					r.soonEqual(want, func() any { return evaluate(js) })
				case "handle":
					name := a.next()
					h, err := w.EvaluateHandle(r.ctx, a.rest())
					check(err)
					r.name(name, h)
				default:
					failf("a worker cannot %q", what)
				}
			},
			// workers VALUE compares the addresses of those that run now
			"workers": func(r *runner, a *args) {
				want := parseJSON(a.next())
				r.soonEqual(want, func() any { return r.addresses(r.page.Workers()) })
			},
			"service-workers": func(r *runner, a *args) {
				want := parseJSON(a.next())
				r.soonEqual(want, func() any {
					list, err := r.context.Chromium().ServiceWorkers(r.ctx)
					check(err)
					return r.addresses(list)
				})
			},
			// requested-by PATH LIST has all who sent a request that was told of, in any order
			"requested-by": func(r *runner, a *args) {
				path, want := a.next(), parseJSON(a.next())
				r.soonEqual(want, func() any {
					r.mu.Lock()
					defer r.mu.Unlock()
					var by []string
					for _, q := range r.requests {
						if r.path(q.URL()) == path {
							by = append(by, r.asker(q))
						}
					}
					slices.Sort(by)
					all := []any{}
					for _, who := range by {
						all = append(all, who)
					}
					return all
				})
			},
			// next-message NAME JS keeps the arguments of the message that the script causes as the
			// handles NAME0, NAME1 and so on
			"next-message": func(r *runner, a *args) {
				name := a.next()
				m, err := saltimbanque.Next(r.ctx, r.page.OnConsole, func(ctx context.Context) error {
					return r.at().Evaluate(ctx, a.rest(), nil)
				}, nil)
				check(err)
				for i, h := range m.Args() {
					r.name(fmt.Sprintf("%s%d", name, i), h)
				}
			},
		},
		events: map[string]func(*runner, eventFunctions, say) *listener{
			// request-worker tells which worker has sent a request
			"request-worker": func(r *runner, e eventFunctions, say say) *listener {
				return e.request(func(q *saltimbanque.Request) {
					r.saw(q)
					say(q.Page(), r.path(q.URL()), r.asker(q))
				})
			},
			"message-worker": func(r *runner, e eventFunctions, say say) *listener {
				return e.console(func(m saltimbanque.ConsoleMessage) {
					by := "page"
					if m.Worker != nil {
						by = r.addresses([]*saltimbanque.Worker{m.Worker})[0].(string)
					}
					say(m.Page, m.Text, by)
				})
			},
		},
	})
}

// asker returns the address of the service worker that sent a request, or "page".
func (r *runner) asker(q *saltimbanque.Request) string {
	if w := q.ServiceWorker(); w != nil {
		return r.addresses([]*saltimbanque.Worker{w})[0].(string)
	}
	return "page"
}

func (r *runner) meetWorker(w *saltimbanque.Worker) {
	at := r.addresses([]*saltimbanque.Worker{w})[0].(string)
	r.record(&r.events, "started "+at)
	w.OnConsole(func(m saltimbanque.ConsoleMessage) { r.record(&r.events, "wrote "+m.Text) })
	w.OnClose(func(*saltimbanque.Worker) { r.record(&r.events, "ended "+at) })
	r.mu.Lock()
	defer r.mu.Unlock()
	r.workers = append(r.workers, w)
}

func (r *runner) addresses(list []*saltimbanque.Worker) []any {
	all := []any{}
	for _, w := range list {
		at := r.path(w.URL())
		if strings.HasPrefix(at, "blob:") {
			at = "blob" // the rest is random
		}
		if rest, ok := strings.CutPrefix(at, "chrome-extension://"); ok {
			_, at, _ = strings.Cut(rest, "/")
		}
		all = append(all, at)
	}
	return all
}
