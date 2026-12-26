package conformance

import (
	"context"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	engine := func(text string, opts ...saltimbanque.EngineOption) saltimbanque.ContextOption {
		name, js, _ := strings.Cut(text, "=")
		return saltimbanque.SelectorEngine(name, js, opts...)
	}
	register(area{
		options: map[string]func(string) saltimbanque.ContextOption{
			"onlyvisible": func(string) saltimbanque.ContextOption { return saltimbanque.OnlyVisible() },
			// engine='NAME={ queryAll(root, body) { ... } }', and pageengine for the page's own world
			"engine": func(text string) saltimbanque.ContextOption { return engine(text) },
			"pageengine": func(text string) saltimbanque.ContextOption {
				return engine(text, saltimbanque.InPageWorld())
			},
		},
		commands: map[string]func(*runner, *args){
			// normalized LOCATOR LOCATOR: the page makes the second of the first
			"normalized": func(r *runner, a *args) {
				l := locate(r.at(), a.next())
				want := locate(r.page, a.next())
				got, err := l.Normalize(r.ctx)
				check(err)
				equal(got.String(), want.String())
			},
			// highlight NAME LOCATOR [CSS], and unhighlight NAME
			"highlight": func(r *runner, a *args) {
				name, l := a.next(), locate(r.at(), a.next())
				var css []string
				if !a.empty() {
					css = append(css, unquote(a.next()))
				}
				mark, err := l.Highlight(r.ctx, css...)
				check(err)
				if r.highlights == nil {
					r.highlights = map[string]*saltimbanque.Listener{}
				}
				r.highlights[name] = mark
			},
			"unhighlight":     func(r *runner, a *args) { r.highlights[a.next()].Stop() },
			"hide-highlights": func(r *runner, _ *args) { check(r.page.HideHighlights(r.ctx)) },
			// soon-picture ... waits until the command picture passes
			"soon-picture": func(r *runner, a *args) {
				text := a.rest()
				ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
				defer cancel()
				check(saltimbanque.Eventually(ctx, func(context.Context) error {
					return attempt(func() { r.picture(&args{text: text}) })
				}))
			},
		},
	})
}
