package conformance

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{
		prefixes: map[string]func(*runner, *args){
			// in FRAME CMD runs a command in a frame, see frameOf.
			"in": func(r *runner, a *args) {
				inner := *r
				inner.frame = r.frameOf(a.next())
				inner.do(a)
			},
		},
		commands: map[string]func(*runner, *args){
			// frame-tree JSON
			//
			// One line for each frame, with its path and its name, and two spaces for each
			// frame around it. Children are sorted.
			"frame-tree": func(r *runner, a *args) {
				equal(r.frameTree(r.page.MainFrame(), ""), matcher(a.next()))
			},
			// keep-frame NAME FRAME
			"keep-frame": func(r *runner, a *args) {
				name := a.next()
				r.frames[name] = r.frameOf(a.next())
			},
			// frame FRAME JSON
			"frame": func(r *runner, a *args) {
				f, want := r.frameOf(a.next()), parseJSON(a.next()).(map[string]any)
				got := map[string]any{}
				for field := range want {
					got[field] = r.frameField(f, field)
				}
				equal(got, want)
			},
			// request-frame PATH FRAME
			"request-frame": func(r *runner, a *args) {
				q := r.requested(a.next())
				if want := r.frameOf(a.next()); q.Frame() != want {
					failf("the request is from another frame: %v", q.Frame())
				}
			},
		},
		events: map[string]func(*runner, eventFunctions, say) *listener{
			"frame-attached": func(_ *runner, e eventFunctions, say say) *listener {
				return e.frameAttached(func(f *saltimbanque.Frame) { say(f.Page()) })
			},
			"frame-navigated": func(r *runner, e eventFunctions, say say) *listener {
				return e.frameNavigated(func(f *saltimbanque.Frame) { say(f.Page(), r.path(f.URL())) })
			},
			"frame-detached": func(_ *runner, e eventFunctions, say say) *listener {
				return e.frameDetached(func(f *saltimbanque.Frame) { say(f.Page(), strconv.FormatBool(f.Detached())) })
			},
		},
	})
}

// frameOf finds a frame by its number in Frames, by the name of keep-frame, or by its own.
func (r *runner) frameOf(word string) *saltimbanque.Frame {
	if n, err := strconv.Atoi(word); err == nil {
		var f *saltimbanque.Frame
		r.soon(func() error {
			return attempt(func() {
				all := r.page.Frames()
				if n >= len(all) {
					failf("there are only %d frames", len(all))
				}
				f = all[n]
			})
		})
		return f
	}
	f := r.frames[word]
	if f == nil {
		f = r.page.Frame(word)
	}
	if f == nil {
		failf("no frame %q", word)
	}
	return f
}

func (r *runner) frameTree(f *saltimbanque.Frame, indent string) []string {
	line := indent + r.path(f.URL())
	if f.Name() != "" {
		line += " (" + f.Name() + ")"
	}
	var below [][]string
	for _, child := range f.ChildFrames() {
		below = append(below, r.frameTree(child, indent+"  "))
	}
	slices.SortFunc(below, func(a, b []string) int { return strings.Compare(a[0], b[0]) })
	return append([]string{line}, slices.Concat(below...)...)
}

func (r *runner) frameField(f *saltimbanque.Frame, field string) any {
	switch field {
	case "name":
		return f.Name()
	case "url":
		return r.path(f.URL())
	case "detached":
		return f.Detached()
	case "parent":
		if f.ParentFrame() == nil {
			return nil
		}
		return r.path(f.ParentFrame().URL())
	case "children":
		return float64(len(f.ChildFrames()))
	case "page":
		return f.Page() == r.page
	case "main":
		return f == r.page.MainFrame()
	case "owner":
		if f.Owner() == nil {
			return nil
		}
		return r.evaluateOn(f.Owner(), "e => e.name || e.id")
	}
	failf("a frame has no field %q", field)
	return nil
}
