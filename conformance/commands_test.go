package conformance

import (
	"bytes"
	"context"
	"fmt"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func init() {
	for _, words := range []map[string]func(*runner, *args){
		serverCommands, pageCommands, scriptCommands, actionCommands, readCommands, eventCommands,
	} {
		register(area{commands: words})
	}
}

var serverCommands = map[string]func(*runner, *args){
	// route PATH [status=] [body=] [delay=] [stall] [endless] [destroy] [asset=] [auth=USER:PASSWORD]
	//       ["Header: value"] [breaks=N [cut]] [encoding=gzip|deflate|raw-deflate [damaged]]
	"route": func(r *runner, a *args) {
		path := a.next()
		block := ""
		if a.hasBlock {
			block, a.block, a.hasBlock = a.block, "", false
		}
		o := a.options()
		route := testserver.Route{
			Body: o.get("body") + block, Asset: o.get("asset"), Auth: o.get("auth"), Delay: o.duration("delay"),
			Stall: o.has("stall"), Endless: o.has("endless"), Destroy: o.has("destroy"), Header: map[string]string{},
			Cut: o.has("cut"), Encoding: o.get("encoding"), Damaged: o.has("damaged"),
		}
		if o.has("breaks") {
			route.Breaks = atoi(o.get("breaks"))
		}
		if o.has("status") {
			route.Status = atoi(o.get("status"))
		}
		for _, p := range o {
			if name, value, ok := strings.Cut(p.key, ": "); ok {
				route.Header[name] = value
			}
		}
		r.server.Handle(path, route)
	},
	"redirect":  func(r *runner, a *args) { r.server.Handle(a.next(), testserver.Route{Redirect: a.next()}) },
	"release":   func(r *runner, a *args) { r.server.Release(a.next()) },
	"requested": func(r *runner, a *args) { check(r.server.WaitRequest(r.ctx, a.next())) },
	"requests": func(r *runner, a *args) {
		path := a.next()
		equal(r.server.Requests(path), atoi(a.next()))
	},
}

func atoi(s string) int {
	n, err := strconv.Atoi(s)
	check(err)
	return n
}

func parseSize(s string) (width, height int) {
	w, h, ok := strings.Cut(s, "x")
	if !ok {
		failf("%q is not a size", s)
	}
	return atoi(w), atoi(h)
}

func parsePoint(s string) (x, y float64) {
	left, top, ok := strings.Cut(s, ",")
	if !ok {
		failf("%q is not a point", s)
	}
	return float64(atoi(left)), float64(atoi(top))
}

func equal(got, want any) {
	if !reflect.DeepEqual(got, want) {
		failf("got  %#v\nwant %#v", got, want)
	}
}

type navigate func(context.Context, ...saltimbanque.GotoOption) (*saltimbanque.Response, error)

// navigation takes [until=] [timeout=] [status=N|none] [at=URL] [referer=URL] [keep], where
// keep is for the body.
func (r *runner) navigation(a *args, run navigate) {
	o := a.options().only("until", "timeout", "status", "at", "referer", "keep")
	var opts []saltimbanque.GotoOption
	if o.has("until") {
		opts = append(opts, saltimbanque.Until(saltimbanque.WaitUntil(o.get("until"))))
	}
	if o.has("referer") {
		opts = append(opts, saltimbanque.Referer(o.get("referer")))
	}
	if o.has("keep") { // Playwright always does
		opts = append(opts, saltimbanque.KeepBody())
	}
	ctx, cancel := r.limited(o)
	defer cancel()
	response, err := run(ctx, opts...)
	check(err)
	if response != nil {
		r.saw(response.Request())
	}
	if o.get("status") == "none" {
		if response != nil {
			failf("got a response with status %d, want none", response.Status())
		}
		return
	}
	if (o.has("status") || o.has("at")) && response == nil {
		failf("got no response")
	}
	if o.has("status") {
		equal(response.Status(), atoi(o.get("status")))
	}
	if o.has("at") {
		equal(response.URL(), o.get("at"))
	}
}

var pageCommands = map[string]func(*runner, *args){
	"goto": func(r *runner, a *args) {
		url := a.next()
		if strings.HasPrefix(url, "/") {
			url = r.server.Prefix + url
		}
		r.navigation(a, func(ctx context.Context, opts ...saltimbanque.GotoOption) (*saltimbanque.Response, error) {
			return r.at().Goto(ctx, url, opts...)
		})
	},
	"reload":  func(r *runner, a *args) { r.navigation(a, r.page.Reload) },
	"back":    func(r *runner, a *args) { r.navigation(a, r.page.GoBack) },
	"forward": func(r *runner, a *args) { r.navigation(a, r.page.GoForward) },
	// content [until=] HTML
	"content": func(r *runner, a *args) {
		var opts []saltimbanque.GotoOption
		if until, ok := strings.CutPrefix(a.text, "until="); ok {
			a.text = until
			opts = append(opts, saltimbanque.Until(saltimbanque.WaitUntil(a.next())))
		}
		check(r.at().SetContent(r.ctx, a.rest(), opts...))
	},
	// has-content HTML [shadow]
	"has-content": func(r *runner, a *args) {
		var opts []saltimbanque.ContentOption
		want := unquote(a.next())
		if a.options().only("shadow").has("shadow") {
			opts = append(opts, saltimbanque.IncludeShadow())
		}
		got, err := r.at().Content(r.ctx, opts...)
		check(err)
		equal(got, want)
	},
	"url": func(r *runner, a *args) { equal(r.at().URL(), unquote(a.next())) },
	"title": func(r *runner, a *args) {
		title, err := r.at().Title(r.ctx)
		check(err)
		equal(title, unquote(a.next()))
	},
	// wait-url PATTERN [until=] [timeout=]
	"wait-url": func(r *runner, a *args) {
		want, o := matcher(a.next()), a.options().only("until", "timeout")
		var opts []saltimbanque.GotoOption
		if o.has("until") {
			opts = append(opts, saltimbanque.Until(saltimbanque.WaitUntil(o.get("until"))))
		}
		ctx, cancel := r.limited(o)
		defer cancel()
		check(r.at().WaitForURL(ctx, want, opts...))
	},
	"wait-load": func(r *runner, a *args) {
		check(r.at().WaitForLoadState(r.ctx, saltimbanque.WaitUntil(a.next())))
	},
	"tab": func(r *runner, a *args) { r.page = r.tabs[atoi(a.next())] },
	"close": func(r *runner, a *args) {
		switch what := a.next(); what {
		case "page":
			check(r.page.Close())
		case "context":
			check(r.context.Close())
		case "browser":
			check(r.browser.Close())
		default:
			failf("cannot close %q", what)
		}
	},
	"closed": func(r *runner, a *args) { equal(r.page.Closed(), parseJSON(a.next())) },
	"pages":  func(r *runner, a *args) { equal(len(r.context.Pages()), atoi(a.next())) },
	"crash": func(r *runner, _ *args) {
		ctx, cancel := context.WithTimeout(r.ctx, 2*time.Second)
		defer cancel()
		_, _ = r.page.Goto(ctx, "chrome://crash")
	},
	"screenshot": (*runner).screenshot,
}

// screenshot takes [on=LOCATOR] [full] [mask=LOCATOR] [timeout=] [size=WxH]
// [pixel=X,Y,#rrggbb].
func (r *runner) screenshot(a *args) {
	o := a.options().only("on", "full", "mask", "timeout", "size", "pixel")
	var opts []saltimbanque.ScreenshotOption
	if o.has("full") {
		opts = append(opts, saltimbanque.FullPage())
	}
	if o.has("mask") {
		opts = append(opts, saltimbanque.Mask(locate(r.at(), o.get("mask"))))
	}
	ctx, cancel := r.limited(o)
	defer cancel()
	var data []byte
	var err error
	if o.has("on") {
		data, err = locate(r.at(), o.get("on")).Screenshot(ctx, opts...)
	} else {
		data, err = r.page.Screenshot(ctx, opts...)
	}
	check(err)
	image, err := png.Decode(bytes.NewReader(data))
	check(err)
	size := image.Bounds().Size()
	if o.has("size") {
		equal(fmt.Sprintf("%dx%d", size.X, size.Y), o.get("size"))
	}
	for _, p := range o {
		if p.key != "pixel" {
			continue
		}
		parts := strings.Split(p.value, ",")
		got := color.RGBAModel.Convert(image.At(atoi(parts[0]), atoi(parts[1]))).(color.RGBA)
		if !sameColour(got, parts[2]) {
			failf("pixel %s,%s is #%02x%02x%02x, want %s", parts[0], parts[1], got.R, got.G, got.B, parts[2])
		}
	}
}

// sameColour allows the rounding of colour spaces.
func sameColour(got color.RGBA, want string) bool {
	n, err := strconv.ParseUint(strings.TrimPrefix(want, "#"), 16, 32)
	check(err)
	near := func(a uint8, b uint64) bool { return max(int(a), int(b))-min(int(a), int(b)) <= 2 }
	return near(got.R, n>>16&0xff) && near(got.G, n>>8&0xff) && near(got.B, n&0xff)
}

func (r *runner) evaluate(js string) (out any) {
	check(r.at().Evaluate(r.ctx, js, &out))
	return out
}

func (r *runner) evaluateOn(l *saltimbanque.Locator, js string) (out any) {
	check(l.Evaluate(r.ctx, js, &out))
	return out
}

func (r *runner) soonEqual(want any, get func() any) {
	r.soon(func() error {
		return attempt(func() { equal(get(), want) })
	})
}

var scriptCommands = map[string]func(*runner, *args){
	"eval": func(r *runner, a *args) { check(r.at().Evaluate(r.ctx, a.rest(), nil)) },
	"want": func(r *runner, a *args) {
		want := parseJSON(a.next())
		equal(r.evaluate(a.rest()), want)
	},
	"soon": func(r *runner, a *args) {
		want, js := parseJSON(a.next()), a.rest()
		r.soonEqual(want, func() any { return r.evaluate(js) })
	},
	"eval-on": func(r *runner, a *args) {
		l := locate(r.at(), a.next())
		check(l.Evaluate(r.ctx, a.rest(), nil))
	},
	"want-on": func(r *runner, a *args) {
		l, want := locate(r.at(), a.next()), parseJSON(a.next())
		equal(r.evaluateOn(l, a.rest()), want)
	},
	"soon-on": func(r *runner, a *args) {
		l, want, js := locate(r.at(), a.next()), parseJSON(a.next()), a.rest()
		r.soonEqual(want, func() any { return r.evaluateOn(l, js) })
	},
	"each": func(r *runner, a *args) {
		l, want, js := locate(r.at(), a.next()), parseJSON(a.next()), a.rest()
		all, err := l.All(r.ctx)
		check(err)
		got := []any{}
		for _, one := range all {
			got = append(got, r.evaluateOn(one, js))
		}
		equal(got, want)
	},
	"frames": func(r *runner, a *args) { r.drawn(atoi(a.next())) },
	"sleep": func(_ *runner, a *args) {
		d, err := time.ParseDuration(a.next())
		check(err)
		time.Sleep(d)
	},
}

func actionOptions(o options) []saltimbanque.ActionOption {
	var opts []saltimbanque.ActionOption
	if o.has("force") {
		opts = append(opts, saltimbanque.Force())
	}
	if o.has("trial") {
		opts = append(opts, saltimbanque.Trial())
	}
	if o.has("modifiers") {
		opts = append(opts, saltimbanque.Modifiers(strings.Split(o.get("modifiers"), "+")...))
	}
	return opts
}

// on makes a command of an action without a value.
func on(run func(*saltimbanque.Locator, context.Context, ...saltimbanque.ActionOption) error) func(*runner, *args) {
	return func(r *runner, a *args) {
		l := locate(r.at(), a.next())
		o := a.options().only("timeout", "force", "trial", "modifiers")
		ctx, cancel := r.limited(o)
		defer cancel()
		check(run(l, ctx, actionOptions(o)...))
	}
}

// with makes a command of an action that takes a text.
func with(run func(*saltimbanque.Locator, context.Context, string, ...saltimbanque.ActionOption) error) func(*runner, *args) {
	return func(r *runner, a *args) {
		l, value := locate(r.at(), a.next()), unquote(a.next())
		o := a.options().only("timeout", "force")
		ctx, cancel := r.limited(o)
		defer cancel()
		check(run(l, ctx, value, actionOptions(o)...))
	}
}

var actionCommands = map[string]func(*runner, *args){
	"click":   on((*saltimbanque.Locator).Click),
	"hover":   on((*saltimbanque.Locator).Hover),
	"clear":   on((*saltimbanque.Locator).Clear),
	"check":   on((*saltimbanque.Locator).Check),
	"uncheck": on((*saltimbanque.Locator).Uncheck),
	"fill":    with((*saltimbanque.Locator).Fill),
	"type":    with((*saltimbanque.Locator).PressSequentially),
	"press":   with((*saltimbanque.Locator).Press),
	"focus":   func(r *runner, a *args) { check(locate(r.at(), a.next()).Focus(r.ctx)) },
	"scroll":  func(r *runner, a *args) { check(locate(r.at(), a.next()).ScrollIntoViewIfNeeded(r.ctx)) },
	"key":     func(r *runner, a *args) { check(r.page.Keyboard().Press(r.ctx, unquote(a.next()))) },
	"keys":    func(r *runner, a *args) { check(r.page.Keyboard().Type(r.ctx, unquote(a.next()))) },
	"mouse": func(r *runner, a *args) {
		if what := a.next(); what != "move" {
			failf("unknown mouse command %q", what)
		}
		x, y := atoi(a.next()), atoi(a.next())
		check(r.page.Mouse().Move(r.ctx, float64(x), float64(y)))
	},
	// drag LOCATOR TARGET [from=X,Y] [at=X,Y] [timeout=]
	"drag": func(r *runner, a *args) {
		l, target := locate(r.at(), a.next()), locate(r.at(), a.next())
		o := a.options().only("from", "at", "timeout")
		var opts []saltimbanque.ActionOption
		if o.has("from") {
			opts = append(opts, saltimbanque.From(parsePoint(o.get("from"))))
		}
		if o.has("at") {
			opts = append(opts, saltimbanque.At(parsePoint(o.get("at"))))
		}
		ctx, cancel := r.limited(o)
		defer cancel()
		check(l.DragTo(ctx, target, opts...))
	},
	// select LOCATOR label=|value=|index= [force] [returns=JSON] [timeout=]
	"select": func(r *runner, a *args) {
		l := locate(r.at(), a.next())
		o := a.options().only("label", "value", "index", "force", "returns", "timeout")
		var args []saltimbanque.SelectArg
		for _, p := range o {
			switch p.key {
			case "label":
				args = append(args, saltimbanque.Label(p.value))
			case "value":
				args = append(args, saltimbanque.Value(p.value))
			case "index":
				args = append(args, saltimbanque.Index(atoi(p.value)))
			case "force":
				args = append(args, saltimbanque.Force())
			}
		}
		ctx, cancel := r.limited(o)
		defer cancel()
		got, err := l.SelectOption(ctx, args...)
		check(err)
		if o.has("returns") {
			equal(got, matcher(o.get("returns")))
		}
	},
	// upload LOCATOR [path=ASSET] | [name= mime= body=] [timeout=]
	"upload": func(r *runner, a *args) {
		l := locate(r.at(), a.next())
		o := a.options().only("path", "name", "mime", "body", "timeout")
		ctx, cancel := r.limited(o)
		defer cancel()
		check(l.SetInputFiles(ctx, r.files(o)...))
	},
	"waitfor": func(r *runner, a *args) {
		l, state := locate(r.at(), a.next()), a.next()
		ctx, cancel := r.limited(a.options().only("timeout"))
		defer cancel()
		check(l.WaitFor(ctx, saltimbanque.State(state)))
	},
	"expect": (*runner).expect,
}

type expectation func(*saltimbanque.Expectation, context.Context) error

var states = map[string]expectation{
	"visible":     (*saltimbanque.Expectation).ToBeVisible,
	"hidden":      (*saltimbanque.Expectation).ToBeHidden,
	"attached":    (*saltimbanque.Expectation).ToBeAttached,
	"in-viewport": func(e *saltimbanque.Expectation, ctx context.Context) error { return e.ToBeInViewport(ctx) },
	"enabled":     (*saltimbanque.Expectation).ToBeEnabled,
	"disabled":    (*saltimbanque.Expectation).ToBeDisabled,
	"editable":    (*saltimbanque.Expectation).ToBeEditable,
	"checked":     (*saltimbanque.Expectation).ToBeChecked,
	"focused":     (*saltimbanque.Expectation).ToBeFocused,
	"empty":       (*saltimbanque.Expectation).ToBeEmpty,
}

var values = map[string]func(*saltimbanque.Expectation, context.Context, any) error{
	"text":     bare((*saltimbanque.Expectation).ToHaveText),
	"contains": bare((*saltimbanque.Expectation).ToContainText),
	"value":    (*saltimbanque.Expectation).ToHaveValue,
	"class":    (*saltimbanque.Expectation).ToHaveClass,
	"name":     bare((*saltimbanque.Expectation).ToHaveAccessibleName),
}

// bare is a check without its options, which assert has.
func bare[O any](run func(*saltimbanque.Expectation, context.Context, any, ...O) error) func(*saltimbanque.Expectation, context.Context, any) error {
	return func(e *saltimbanque.Expectation, ctx context.Context, want any) error { return run(e, ctx, want) }
}

// expect LOCATOR [not] MATCHER [VALUE] [timeout=]
func (r *runner) expect(a *args) {
	e := saltimbanque.Expect(locate(r.at(), a.next()))
	name := a.next()
	if name == "not" {
		e = e.Not()
		name = a.next()
	}
	var run func(context.Context) error
	if state := states[name]; state != nil {
		run = func(ctx context.Context) error { return state(e, ctx) }
	} else if name == "count" {
		n := atoi(a.next())
		run = func(ctx context.Context) error { return e.ToHaveCount(ctx, n) }
	} else if value := values[name]; value != nil {
		want := matcher(a.next())
		run = func(ctx context.Context) error { return value(e, ctx, want) }
	} else {
		failf("unknown matcher %q", name)
	}
	ctx, cancel := r.limited(a.options().only("timeout"))
	defer cancel()
	check(run(ctx))
}

// reads makes a command that compares a text of an element.
func reads(get func(*saltimbanque.Locator, context.Context) (string, error)) func(*runner, *args) {
	return func(r *runner, a *args) {
		l, want := locate(r.at(), a.next()), unquote(a.next())
		ctx, cancel := r.limited(a.options().only("timeout"))
		defer cancel()
		got, err := get(l, ctx)
		check(err)
		equal(got, want)
	}
}

// is makes a command that compares a state of an element.
func is(get func(*saltimbanque.Locator, context.Context) (bool, error)) func(*runner, *args) {
	return func(r *runner, a *args) {
		got, err := get(locate(r.at(), a.next()), r.ctx)
		check(err)
		equal(got, parseJSON(a.next()))
	}
}

var readCommands = map[string]func(*runner, *args){
	"text":       reads((*saltimbanque.Locator).TextContent),
	"inner-text": reads((*saltimbanque.Locator).InnerText),
	"value":      reads((*saltimbanque.Locator).InputValue),
	"visible":    is((*saltimbanque.Locator).IsVisible),
	"hidden":     is((*saltimbanque.Locator).IsHidden),
	"checked":    is((*saltimbanque.Locator).IsChecked),
	"attr": func(r *runner, a *args) {
		got, ok, err := locate(r.at(), a.next()).GetAttribute(r.ctx, a.next())
		check(err)
		if !ok {
			failf("no such attribute")
		}
		equal(got, unquote(a.next()))
	},
	"count": func(r *runner, a *args) {
		n, err := locate(r.at(), a.next()).Count(r.ctx)
		check(err)
		equal(n, atoi(a.next()))
	},
	"visibility-table": (*runner).visibilityTable,
}

// visibilityTable compares IsVisible with the attributes of a Cypress page.
// For the labels in the list the opposite is right.
func (r *runner) visibilityTable(a *args) {
	_, err := r.page.Goto(r.ctx, r.server.Prefix+a.next())
	check(err)
	exceptions := matcher(a.next()).([]string)
	var rows [][2]string
	check(r.page.Evaluate(r.ctx, `() => {
		document.head.appendChild(document.createElement('style')).textContent = '.test-section { display: block !important }';
		return [...document.querySelectorAll('.testCase')].map(e =>
			[e.getAttribute('cy-label'), e.getAttribute('cy-expect') || e.getAttribute('cy-modern-expect')]);
	}`, &rows))
	if len(rows) == 0 {
		failf("no elements")
	}
	cases := r.page.Locator(".testCase")
	var wrong []string
	for i, row := range rows {
		visible, err := cases.Nth(i).IsVisible(r.ctx)
		check(err)
		want := (row[1] == "visible") != slices.Contains(exceptions, row[0])
		if visible != want {
			wrong = append(wrong, fmt.Sprintf("%s: visible is %v", row[0], visible))
		}
	}
	if wrong != nil {
		failf("%d of %d:\n%s", len(wrong), len(rows), strings.Join(wrong, "\n"))
	}
}

var eventCommands = map[string]func(*runner, *args){
	// dialog accept [TEXT] | dismiss | hold | release
	"dialog": func(r *runner, a *args) {
		mode := a.next()
		if mode == "release" {
			close(r.hold)
			return
		}
		r.mu.Lock()
		first := r.dialogMode == ""
		r.dialogMode, r.dialogText = mode, nil
		if !a.empty() {
			r.dialogText = []string{unquote(a.next())}
		}
		r.mu.Unlock()
		if first {
			r.page.OnDialog(r.onDialog)
		}
	},
	"dialogs": func(r *runner, a *args) {
		equal(r.recorded(&r.dialogs), matcher(a.next()))
	},
	"soon-dialogs": func(r *runner, a *args) {
		r.soonEqual(matcher(a.next()), func() any { return r.recorded(&r.dialogs) })
	},
	"console": func(r *runner, a *args) {
		r.soonEqual(matcher(a.next()), func() any { return r.recorded(&r.console) })
	},
	"page-errors": func(r *runner, a *args) {
		equal(r.recorded(&r.pageErrors), matcher(a.next()))
	},
	"soon-page-errors": func(r *runner, a *args) {
		text := unquote(a.next())
		r.soon(func() error {
			got := r.recorded(&r.pageErrors)
			if len(got) == 1 && strings.Contains(got[0], text) {
				return nil
			}
			return fmt.Errorf("page errors %q, want one with %q", got, text)
		})
	},
	// downloaded [name=] [url=] [body=] [save=PATH]
	"downloaded": func(r *runner, a *args) {
		o := a.options().only("name", "url", "body", "save")
		d := r.download
		if o.has("name") {
			equal(d.SuggestedName(), o.get("name"))
		}
		if o.has("url") {
			equal(d.URL(), o.get("url"))
		}
		if o.has("save") {
			path := filepath.Join(r.t.TempDir(), filepath.FromSlash(o.get("save")))
			for range 2 { // the second time over the first file
				check(d.SaveAs(r.ctx, path))
				data, err := os.ReadFile(path)
				check(err)
				equal(string(data), o.get("body"))
			}
		}
		file, err := d.Open(r.ctx)
		check(err)
		defer func() { _ = file.Close() }()
		data, err := io.ReadAll(file)
		check(err)
		if o.has("body") {
			equal(string(data), o.get("body"))
		} else if len(data) == 0 {
			failf("the file is empty")
		}
	},
	"delete-download":  func(r *runner, _ *args) { check(r.download.Delete(r.ctx)) },
	"cancel-download":  func(r *runner, _ *args) { r.download.Cancel() },
	"download-failure": func(r *runner, _ *args) { check(r.download.Failure(r.ctx)) },
}

func (r *runner) onDialog(d *saltimbanque.Dialog) error {
	asked := d.Type() + ": " + d.Message()
	if d.DefaultValue() != "" {
		asked += " [" + d.DefaultValue() + "]"
	}
	r.record(&r.dialogs, asked)
	r.mu.Lock()
	mode, text := r.dialogMode, r.dialogText
	r.mu.Unlock()
	switch mode {
	case "accept":
		return d.Accept(text...)
	case "hold":
		select {
		case <-r.hold:
		case <-r.ctx.Done():
		}
	}
	return d.Dismiss()
}

// files reads path=ASSET, or name= mime= body=.
func (r *runner) files(o options) []saltimbanque.File {
	var files []saltimbanque.File
	for _, p := range o {
		if p.key == "path" {
			files = append(files, saltimbanque.File{Path: r.assetFile(p.value)})
		}
	}
	if o.has("name") {
		files = append(files, saltimbanque.File{
			Name: o.get("name"), MIMEType: o.get("mime"), Body: strings.NewReader(o.get("body")),
		})
	}
	return files
}
