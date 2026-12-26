package conformance

import (
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// handle NAME [on=ELEMENT] [of=NAME] JS keeps the result of a script under a name
		"handle": func(r *runner, a *args) {
			name := a.next()
			evaluate := r.at().EvaluateHandle
			if on, ok := a.word("on"); ok {
				evaluate = locate(r.at(), on).EvaluateHandle
			}
			if of, ok := a.word("of"); ok {
				evaluate = r.handle(of).EvaluateHandle
			}
			h, err := evaluate(r.ctx, a.rest())
			check(err)
			r.name(name, h)
		},
		"release-handle": func(r *runner, a *args) { r.handle(a.next()).Release() },
		// want-with NAMES VALUE JS runs a script that gets handles
		"want-with": func(r *runner, a *args) {
			given, want := r.handles(a.next()), parseJSON(a.next())
			var got any
			check(r.at().Evaluate(r.ctx, a.rest(), &got, given...))
			equal(got, want)
		},
		// want-of NAME VALUE JS runs a script on a handle
		"want-of": func(r *runner, a *args) {
			h, want := r.handle(a.next()), parseJSON(a.next())
			var got any
			check(h.Evaluate(r.ctx, a.rest(), &got))
			equal(got, want)
		},
		"json-of": func(r *runner, a *args) {
			var got any
			check(r.handle(a.next()).JSON(r.ctx, &got))
			equal(got, parseJSON(a.next()))
		},
		// property NAME OF PROPERTY
		"property": func(r *runner, a *args) {
			name, of := a.next(), r.handle(a.next())
			h, err := of.Property(r.ctx, a.next())
			check(err)
			r.name(name, h)
		},
		// properties OF VALUE, where VALUE has all of them
		"properties": func(r *runner, a *args) {
			all, err := r.handle(a.next()).Properties(r.ctx)
			check(err)
			got := map[string]any{}
			for name, h := range all {
				var value any
				check(h.JSON(r.ctx, &value))
				got[name] = value
				h.Release()
			}
			equal(got, parseJSON(a.next()))
		},
		// dispatch ELEMENT TYPE [JSON]
		"dispatch": func(r *runner, a *args) {
			l, typ := locate(r.at(), a.next()), a.next()
			var init map[string]any
			if !a.empty() {
				init = parseJSON(a.next()).(map[string]any)
			}
			check(l.DispatchEvent(r.ctx, typ, init))
		},
		// dispatch-with ELEMENT TYPE FIELD NAME gives an event a handle as a field
		"dispatch-with": func(r *runner, a *args) {
			l, typ, field := locate(r.at(), a.next()), a.next(), a.next()
			check(l.DispatchEvent(r.ctx, typ, map[string]any{field: r.handle(a.next())}))
		},
		// wait-function [timeout=] [on=ELEMENT] [with=NAMES] [args=JSON] [gives=JSON] JS
		"wait-function": func(r *runner, a *args) {
			var o options
			if limit, ok := a.word("timeout"); ok {
				o = options{{"timeout", limit}}
			}
			ctx, cancel := r.limited(o)
			defer cancel()
			wait := r.at().WaitForFunction
			if on, ok := a.word("on"); ok {
				wait = locate(r.at(), on).WaitForFunction
			}
			var given []any
			if names, ok := a.word("with"); ok {
				given = r.handles(names)
			}
			if list, ok := a.option("args").([]any); ok {
				given = append(given, list...)
			}
			if !strings.HasPrefix(a.text, "gives=") {
				check(wait(ctx, a.rest(), nil, given...))
				return
			}
			want := a.option("gives")
			var got any
			check(wait(ctx, a.rest(), &got, given...))
			equal(got, want)
		},
		"script-tag":      func(r *runner, a *args) { check(r.at().AddScriptTag(r.ctx, r.tag(a))) },
		"style-tag":       func(r *runner, a *args) { check(r.at().AddStyleTag(r.ctx, r.tag(a))) },
		"collect-garbage": func(r *runner, _ *args) { check(r.page.RequestGC(r.ctx)) },
	}})
}

// tag reads [module] url|path|content TEXT.
func (r *runner) tag(a *args) (t saltimbanque.Tag) {
	what := a.next()
	if what == "module" {
		t.Type, what = what, a.next()
	}
	switch text := a.rest(); what {
	case "url":
		t.URL = text
	case "path":
		t.Path = r.assetFile(text)
	case "content":
		t.Content = text
	default:
		failf("%q is no kind of tag", what)
	}
	return t
}

// word takes the value of an option that comes before a script.
func (a *args) word(name string) (string, bool) {
	if !strings.HasPrefix(a.text, name+"=") {
		return "", false
	}
	return unquote(strings.TrimPrefix(a.next(), name+"=")), true
}

func (r *runner) name(name string, h *saltimbanque.JSHandle) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.kept == nil {
		r.kept = map[string]*saltimbanque.JSHandle{}
	}
	r.kept[name] = h
}

func (r *runner) handle(name string) *saltimbanque.JSHandle {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.kept[name] == nil {
		failf("there is no handle %q", name)
	}
	return r.kept[name]
}

func (r *runner) handles(names string) []any {
	var list []any
	for name := range strings.SplitSeq(names, ",") {
		list = append(list, r.handle(name))
	}
	return list
}
