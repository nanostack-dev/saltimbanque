package conformance

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{
		commands: map[string]func(*runner, *args){
			// drag-by LOCATOR X,Y [from=X,Y]
			"drag-by": func(r *runner, a *args) {
				l := locate(r.at(), a.next())
				dx, dy := parsePoint(a.next())
				check(l.DragBy(r.ctx, dx, dy, gestureOptions(a.options().only("from"))...))
			},
			// drag-steps LOCATOR TARGET N
			"drag-steps": func(r *runner, a *args) {
				l, target := locate(r.at(), a.next()), locate(r.at(), a.next())
				check(l.DragTo(r.ctx, target, saltimbanque.Steps(atoi(a.next()))))
			},
			// act click|dblclick|tap|hover|check|uncheck|select-text LOCATOR [option ...]
			"act": func(r *runner, a *args) {
				run := gestures[a.next()]
				l, o := locate(r.at(), a.next()), a.options()
				ctx, cancel := r.limited(o)
				defer cancel()
				check(run(l, ctx, gestureOptions(o)...))
			},
			// press-slowly LOCATOR KEY DURATION
			"press-slowly": func(r *runner, a *args) {
				l, key := locate(r.at(), a.next()), unquote(a.next())
				check(l.Press(r.ctx, key, saltimbanque.Delay(parseDuration(a.next()))))
			},
			// type-slowly LOCATOR TEXT DURATION
			"type-slowly": func(r *runner, a *args) {
				l, text := locate(r.at(), a.next()), unquote(a.next())
				check(l.PressSequentially(r.ctx, text, saltimbanque.Delay(parseDuration(a.next()))))
			},
			"set-checked": func(r *runner, a *args) {
				check(locate(r.at(), a.next()).SetChecked(r.ctx, a.next() == "true"))
			},
			// drop LOCATOR [file=NAME:TYPE:BODY] [path=ASSET] [text=TYPE:TEXT] [at=X,Y] [trial] [timeout=]
			"drop": func(r *runner, a *args) {
				l, o := locate(r.at(), a.next()), a.options()
				data := saltimbanque.DropData{Text: map[string]string{}}
				for _, p := range o {
					first, rest, _ := strings.Cut(p.value, ":")
					switch p.key {
					case "file":
						typ, body, _ := strings.Cut(rest, ":")
						data.Files = append(data.Files, saltimbanque.File{Name: first, MIMEType: typ, Body: strings.NewReader(body)})
					case "path":
						data.Files = append(data.Files, saltimbanque.File{Path: r.assetFile(p.value)})
					case "text":
						data.Text[first] = rest
					}
				}
				ctx, cancel := r.limited(o)
				defer cancel()
				check(l.Drop(ctx, data, gestureOptions(o)...))
			},
			// pick LOCATOR [{"option": "", "label": "", "value": "", "index": 0}, ...] [returns=JSON] [timeout=]
			"pick": func(r *runner, a *args) {
				l := locate(r.at(), a.next())
				var choices []saltimbanque.Choice
				check(json.Unmarshal([]byte(a.next()), &choices))
				var list []saltimbanque.SelectArg
				for _, c := range choices {
					list = append(list, c)
				}
				o := a.options().only("returns", "timeout")
				ctx, cancel := r.limited(o)
				defer cancel()
				got, err := l.SelectOption(ctx, list...)
				check(err)
				if o.has("returns") {
					equal(got, matcher(o.get("returns")))
				}
			},
			// want-all LOCATOR JSON JS, where JS takes an array of elements
			"want-all": func(r *runner, a *args) {
				l, want := locate(r.at(), a.next()), parseJSON(a.next())
				var got any
				check(l.EvaluateAll(r.ctx, a.rest(), &got))
				equal(got, want)
			},
			"texts": func(r *runner, a *args) {
				got, err := locate(r.at(), a.next()).AllTextContents(r.ctx)
				check(err)
				equal(got, matcher(a.next()))
			},

			"key-down": func(r *runner, a *args) { check(r.page.Keyboard().Down(r.ctx, unquote(a.next()))) },
			"key-up":   func(r *runner, a *args) { check(r.page.Keyboard().Up(r.ctx, unquote(a.next()))) },
			"insert":   func(r *runner, a *args) { check(r.page.Keyboard().InsertText(r.ctx, unquote(a.next()))) },
			// mouse-move X,Y [steps=N]
			"mouse-move": func(r *runner, a *args) {
				x, y := parsePoint(a.next())
				check(r.page.Mouse().Move(r.ctx, x, y, gestureOptions(a.options().only("steps"))...))
			},
			// mouse-down and mouse-up take [button=] [count=], the clicks also [delay=]
			"mouse-down": func(r *runner, a *args) { check(r.page.Mouse().Down(r.ctx, gestureOptions(a.options())...)) },
			"mouse-up":   func(r *runner, a *args) { check(r.page.Mouse().Up(r.ctx, gestureOptions(a.options())...)) },
			"mouse-click": func(r *runner, a *args) {
				x, y := parsePoint(a.next())
				check(r.page.Mouse().Click(r.ctx, x, y, gestureOptions(a.options())...))
			},
			"mouse-dblclick": func(r *runner, a *args) {
				x, y := parsePoint(a.next())
				check(r.page.Mouse().DblClick(r.ctx, x, y, gestureOptions(a.options())...))
			},
			"touch-tap": func(r *runner, a *args) {
				x, y := parsePoint(a.next())
				check(r.page.Touchscreen().Tap(r.ctx, x, y))
			},
		},
	})
}

var gestures = map[string]func(*saltimbanque.Locator, context.Context, ...saltimbanque.ActionOption) error{
	"click":       (*saltimbanque.Locator).Click,
	"dblclick":    (*saltimbanque.Locator).DblClick,
	"tap":         (*saltimbanque.Locator).Tap,
	"hover":       (*saltimbanque.Locator).Hover,
	"check":       (*saltimbanque.Locator).Check,
	"uncheck":     (*saltimbanque.Locator).Uncheck,
	"select-text": (*saltimbanque.Locator).SelectText,
}

func parseDuration(s string) time.Duration {
	d, err := time.ParseDuration(s)
	check(err)
	return d
}

// gestureOptions reads [from=X,Y] [at=X,Y] [button=] [count=N] [delay=] [steps=N] [noscroll]
// [nowait] [force] [trial] [modifiers=A+B].
func gestureOptions(o options) []saltimbanque.ActionOption {
	opts := actionOptions(o)
	for _, p := range o {
		switch p.key {
		case "from":
			opts = append(opts, saltimbanque.From(parsePoint(p.value)))
		case "at":
			opts = append(opts, saltimbanque.At(parsePoint(p.value)))
		case "button":
			opts = append(opts, saltimbanque.Button(p.value))
		case "count":
			opts = append(opts, saltimbanque.ClickCount(atoi(p.value)))
		case "delay":
			opts = append(opts, saltimbanque.Delay(parseDuration(p.value)))
		case "steps":
			opts = append(opts, saltimbanque.Steps(atoi(p.value)))
		case "noscroll":
			opts = append(opts, saltimbanque.NoScroll())
		case "nowait":
			opts = append(opts, saltimbanque.NoWait())
		}
	}
	return opts
}
