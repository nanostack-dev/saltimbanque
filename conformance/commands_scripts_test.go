package conformance

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// init-script page|context [args=JSON] JS
		"init-script": func(r *runner, a *args) {
			add := r.page.AddInitScript
			if r.onContext(a) {
				add = r.context.AddInitScript
			}
			given, _ := a.option("args").([]any)
			l, err := add(r.ctx, a.rest(), given...)
			check(err)
			r.keep(l)
		},
		"expose": (*runner).expose,
		// remove N takes away what the init-script or expose with this number has made.
		"remove": func(r *runner, a *args) {
			r.mu.Lock()
			l := r.installed[atoi(a.next())]
			r.mu.Unlock()
			l.Stop()
		},
		// new-page [background]
		"new-page": func(r *runner, a *args) {
			var opts []saltimbanque.PageOption
			if a.options().only("background").has("background") {
				opts = append(opts, saltimbanque.Background())
			}
			page, err := r.context.NewPage(r.ctx, opts...)
			check(err)
			r.page = page
			r.tabs = append(r.tabs, page)
		},
	}})
}

// keep notes what remove can take away. Two commands can run at the same time.
func (r *runner) keep(l *saltimbanque.Listener) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.installed = append(r.installed, l)
}

func (r *runner) onContext(a *args) bool {
	switch who := a.next(); who {
	case "page":
		return false
	case "context":
		return true
	default:
		failf("%q is neither page nor context", who)
		return false
	}
}

// expose page|context NAME sum | note | fail TEXT | eval JS
//
// sum adds the arguments, note puts them into the list of events, and eval runs a script in
// the frame that calls.
func (r *runner) expose(a *args) {
	expose := r.page.Expose
	if r.onContext(a) {
		expose = r.context.Expose
	}
	name, what, text := unquote(a.next()), a.next(), unquote(a.rest())
	l, err := expose(r.ctx, name, func(ctx context.Context, call *saltimbanque.Call) (any, error) {
		switch what {
		case "sum":
			sum := 0.0
			for i := range call.Args() {
				var n float64
				if err := call.Arg(i, &n); err != nil {
					return nil, err
				}
				sum += n
			}
			return sum, nil
		case "note":
			list, err := json.Marshal(call.Args())
			r.record(&r.events, name+" "+string(list))
			return nil, err
		case "fail":
			return nil, errors.New(text)
		case "eval":
			var out any
			err := call.Page().Evaluate(ctx, text, &out)
			return out, err
		}
		return nil, errors.New("the case asks for an unknown function: " + what)
	})
	check(err)
	r.keep(l)
}
