package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func do(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// within gives one call its own limit.
func within(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(testContext(t), d)
	t.Cleanup(cancel)
	return ctx
}

func failsWith(t *testing.T, err error, kind error, parts ...string) {
	t.Helper()
	if !errors.Is(err, kind) {
		t.Fatalf("got %v, want %v", err, kind)
	}
	errorHas(t, err, parts...)
}

// fresh shows the content in a new window, without the globals of the test before.
func fresh(t *testing.T, p *Page, html string) {
	t.Helper()
	openAt(t, p, "about:blank")
	content(t, p, html)
}

// A search by role in a page of 3,000 buttons takes 25 ms, so a click may make no more
// than it needs: one for the first look, and one in the task that arms the guard.
//
// A slow machine can make a click look again, so the best of five attempts counts.
func TestSearchesOfAnAction(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector makes the page and the program too slow for an exact count")
	}
	srv := startServer(t)
	p := openPage(t, HydrationGrace(time.Minute)) // its scripts could still add listeners
	srv.Handle("/listens.html", testserver.Route{Body: `<!doctype html><div id=root><button>go</button><input></div>
		<script>root.onclick = root.oninput = () => {};</script>`})
	openAt(t, p, srv.Prefix+"/listens.html")
	do(t, p.Locator("button").Click(testContext(t))) // loads our script
	searches := func(js string) (n int) {
		do(t, p.mainFrame().eval(testContext(t), utilityWorld, js, &n))
		return n
	}
	searches(`(() => {
		const all = Document.prototype.querySelectorAll;
		globalThis.searches = 0;
		Document.prototype.querySelectorAll = function(css) { searches += /^(button|input)$/.test(css); return all.call(this, css); };
		return 0;
	})()`)
	for _, c := range []struct {
		name string
		act  func(context.Context) error
		want int
	}{
		{"click", func(ctx context.Context) error { return p.Locator("button").Click(ctx) }, 2},
		{"fill", func(ctx context.Context) error { return p.Locator("input").Fill(ctx, "x") }, 2},
	} {
		var counts []int
		for range 5 { // a slow machine makes one more, when the first is older than 50 ms
			searches("searches = 0")
			do(t, c.act(testContext(t)))
			counts = append(counts, searches("searches"))
		}
		equal(t, "searches of "+c.name, slices.Min(counts), c.want)
	}
}

// A server-rendered button whose script comes late, like a framework that
// attaches one listener to the root of its part of the page.
func TestHydration(t *testing.T) {
	srv := startServer(t)
	p := openPage(t, Timeouts(5*time.Second, 5*time.Second))
	const root = `const root = document.getElementById('root'); root.addEventListener('%s', e => { if (e.target.id === '%s') window.hits = (window.hits || 0) + 1; });`
	page := func(tag string) testserver.Route {
		return testserver.Route{Body: `<!doctype html><div id=root><section><button id=b>go</button><input id=i></section></div>` + tag}
	}
	t.Run("a late async script", func(t *testing.T) {
		for _, c := range []struct {
			event, id string
			act       func(ctx context.Context) error
		}{
			{"click", "b", func(ctx context.Context) error { return p.GetByRole("button").Click(ctx) }},
			{"input", "i", func(ctx context.Context) error { return p.Locator("#i").Fill(ctx, "x") }},
			{"keydown", "i", func(ctx context.Context) error { return p.Locator("#i").Press(ctx, "a") }},
			{"mouseover", "b", func(ctx context.Context) error { return p.Locator("#b").Hover(ctx) }},
		} {
			srv.Handle("/late.js", testserver.Route{Delay: 700 * time.Millisecond, Body: fmt.Sprintf(root, c.event, c.id), Header: map[string]string{"Content-Type": "text/javascript"}})
			srv.Handle("/ssr.html", page(`<script async src=/late.js></script>`))
			openAt(t, p, srv.Prefix+"/ssr.html", Until(Commit))
			do(t, c.act(testContext(t)))
			equal(t, c.event, script[int](t, p, "window.hits || 0"), 1)
		}
	})
	t.Run("a script added after load", func(t *testing.T) {
		srv.Handle("/late.js", testserver.Route{Delay: 300 * time.Millisecond, Body: fmt.Sprintf(root, "click", "b"), Header: map[string]string{"Content-Type": "text/javascript"}})
		srv.Handle("/ssr.html", page(`<script>addEventListener('load', () => setTimeout(() => { document.head.append(Object.assign(document.createElement('script'), {src: '/late.js'})); }, 100));</script>`))
		openAt(t, p, srv.Prefix+"/ssr.html")
		do(t, p.Locator("#b").Click(testContext(t)))
		equal(t, "clicks", script[int](t, p, "window.hits || 0"), 1)
	})
	t.Run("an analytics listener on the document does not count", func(t *testing.T) {
		srv.Handle("/late.js", testserver.Route{Delay: 400 * time.Millisecond, Body: fmt.Sprintf(root, "click", "b"), Header: map[string]string{"Content-Type": "text/javascript"}})
		srv.Handle("/ssr.html", page(`<script>document.addEventListener('click', () => {}); document.body.addEventListener('click', () => {});</script><script async src=/late.js></script>`))
		openAt(t, p, srv.Prefix+"/ssr.html", Until(DOMContentLoaded))
		do(t, p.Locator("#b").Click(testContext(t)))
		equal(t, "clicks", script[int](t, p, "window.hits || 0"), 1)
	})
	took := func(act func(context.Context) error) time.Duration {
		began := time.Now()
		do(t, act(testContext(t)))
		return time.Since(began)
	}
	click := func(ctx context.Context) error { return p.Locator("#b").Click(ctx) }
	// atOnce wants one of some tries without the wait of 500 ms: a busy machine makes others slow.
	atOnce := func(t *testing.T, what string, before func(), act func(context.Context) error) {
		t.Helper()
		best := time.Hour
		for i := 0; i < 5 && best > 300*time.Millisecond; i++ {
			before()
			best = min(best, took(act))
		}
		if best > 300*time.Millisecond {
			t.Errorf("%s took %s", what, best)
		}
	}
	t.Run("a page without listeners waits once", func(t *testing.T) {
		srv.Handle("/plain.html", page(`<script>window.x = 1</script><a href="#x">jump</a><a href="/plain.html">self</a>`))
		open := func() { openAt(t, p, srv.Prefix+"/plain.html") }
		atOnce(t, "a link", open, func(ctx context.Context) error { return p.Locator("a").Last().Hover(ctx) })
		if d := took(click); d < 100*time.Millisecond {
			t.Errorf("the first click took %s, want about 500ms", d)
		}
		atOnce(t, "a later click", func() {}, click)
	})
	// MDN lists its search results so. A link works without a script.
	t.Run("an option that is filled by a link", func(t *testing.T) {
		srv.Handle("/plain.html", page(`<script>window.x = 1</script><ul><li role=option><a href="/title.html" style="display: block"><b>jump</b></a></li></ul>`))
		open := func() { openAt(t, p, srv.Prefix+"/plain.html") }
		atOnce(t, "the click", open, func(ctx context.Context) error { return p.GetByRole("option").Click(ctx) })
		equal(t, "address", p.URL(), srv.Prefix+"/title.html")
	})
	t.Run("a link that does not get the click", func(t *testing.T) {
		srv.Handle("/late.js", testserver.Route{Delay: 400 * time.Millisecond, Body: fmt.Sprintf(root, "click", "b"), Header: map[string]string{"Content-Type": "text/javascript"}})
		for _, row := range []string{`<a href="/title.html">jump</a> and a text`, `<a href="/title.html">jump</a>`} {
			srv.Handle("/ssr.html", testserver.Route{Body: `<!doctype html><div id=root><p id=b>` + row + `</p></div><script async src=/late.js></script>`})
			openAt(t, p, srv.Prefix+"/ssr.html", Until(DOMContentLoaded))
			do(t, p.Locator("#b").Click(testContext(t)))
			equal(t, "clicks on "+row, script[int](t, p, "window.hits || 0"), 1)
		}
	})
	t.Run("a page without scripts does not wait", func(t *testing.T) {
		srv.Handle("/plain.html", page(`<script type="application/ld+json">{}</script>`))
		atOnce(t, "the click", func() { openAt(t, p, srv.Prefix+"/plain.html") }, click)
	})
	t.Run("a script that never comes", func(t *testing.T) {
		srv.Handle("/stall.js", testserver.Route{Stall: true})
		srv.Handle("/plain.html", page(`<script async src=/stall.js></script>`))
		quick := pageOf(t, p.browser, HydrationGrace(100*time.Millisecond))
		openAt(t, quick, srv.Prefix+"/plain.html", Until(DOMContentLoaded))
		began := time.Now()
		do(t, quick.Locator("#b").Click(testContext(t)))
		if d := time.Since(began); d > 1500*time.Millisecond {
			t.Errorf("the click took %s, want 10 times the grace at most", d)
		}
		srv.Release("/stall.js")
	})
	t.Run("turned off", func(t *testing.T) {
		srv.Handle("/plain.html", page(`<script>window.x = 1</script>`))
		off := pageOf(t, p.browser, HydrationGrace(0))
		atOnce(t, "the click", func() { openAt(t, off, srv.Prefix+"/plain.html") }, func(ctx context.Context) error { return off.Locator("#b").Click(ctx) })
	})
}

// The bar of tabs on github.com fades its ends while it is scrolled. Where all tabs fit,
// that animation is running but never goes on: a click watched it for half a second.
func TestScrollDrivenAnimation(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	for _, width := range []int{100, 3000} { // of the content: it fits, or not
		html := fmt.Sprintf(`<style>@keyframes fade { from { opacity: 0.5 } to { opacity: 1 } }
			nav { width: 400px; overflow-x: auto; animation: fade linear; animation-timeline: scroll(self inline) }</style>
			<nav><div style="width: %dpx"><button id=b onclick="window.hits = (window.hits || 0) + 1">go</button></div></nav>`, width)
		const limit = 300 * time.Millisecond
		took := time.Hour
		for tries := 0; tries < 5 && took > limit; tries++ { // each with a bar that is not scrolled yet
			fresh(t, p, html)
			equal(t, "animations", script[int](t, p, "document.querySelector('nav').getAnimations().length"), 1)
			took = min(took, quickest(time.Hour, func() { do(t, p.Locator("#b").Click(testContext(t))) }))
			equal(t, "clicks", script[int](t, p, "window.hits"), 1)
		}
		if took > limit {
			t.Errorf("the click took %s with content of %d px", took, width)
		}
	}
}

func TestClickDetails(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	log := func(t *testing.T) []string { return script[[]string](t, p, "window.log") }
	const record = `<script>window.log = []; const note = e => log.push(e.type + ':' + e.button + ':' + e.detail + (e.shiftKey ? ':shift' : ''));</script>`
	t.Run("buttons, counts and modifiers", func(t *testing.T) {
		fresh(t, p, `<button id=b>b</button>`+record+`<script>for (const type of ['click', 'dblclick', 'auxclick', 'contextmenu']) b.addEventListener(type, note)</script>`)
		b := p.Locator("#b")
		do(t, b.DblClick(testContext(t)))
		do(t, b.Click(testContext(t), Button("right")))
		do(t, b.Click(testContext(t), Button("middle")))
		do(t, b.Click(testContext(t), ClickCount(3), Modifiers("Shift")))
		do(t, b.Click(testContext(t)))
		want := []string{
			"click:0:1", "click:0:2", "dblclick:0:2", "contextmenu:2:0", "auxclick:2:1", "auxclick:1:1",
			"click:0:1:shift", "click:0:2:shift", "dblclick:0:2:shift", "click:0:3:shift", "click:0:1",
		}
		got := log(t)
		// Where the context menu opens depends on the system: on press or on release.
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("got  %v\nwant %v", got, want)
		}
	})
	t.Run("position", func(t *testing.T) {
		fresh(t, p, `<div id=d style="border:5px solid;width:100px;height:100px;margin:20px" onclick="window.at=[event.offsetX,event.offsetY]"></div>`)
		do(t, p.Locator("#d").Click(testContext(t), At(7, 9)))
		equal(t, "offset", fmt.Sprint(script[[]float64](t, p, "at")), "[7 9]")
	})
	t.Run("a cover that leaves when the mouse moves on it", func(t *testing.T) {
		fresh(t, p, `<button id=b onclick="window.hit=1" style="position:absolute;top:0;left:0;width:100px;height:40px">b</button>
			<div onmousemove="this.remove()" style="position:absolute;inset:0"></div>`)
		do(t, p.Locator("#b").Click(within(t, 3*time.Second)))
		equal(t, "hit", script[int](t, p, "window.hit || 0"), 1)
	})
	t.Run("trial and force", func(t *testing.T) {
		fresh(t, p, `<button id=b onclick="window.hit=1">b</button><button id=d disabled>d</button>`)
		do(t, p.Locator("#b").Click(testContext(t), Trial()))
		do(t, p.Locator("#b").Click(testContext(t), Trial(), Force()))
		equal(t, "hit", script[int](t, p, "window.hit || 0"), 0)
		do(t, p.Locator("#d").Click(testContext(t), Force()))
		failsWith(t, p.Locator("#d").Click(within(t, 300*time.Millisecond), Trial()), ErrNotReady, "disabled")
		do(t, p.Locator("#b").Click(testContext(t), Force()))
		equal(t, "hit", script[int](t, p, "window.hit || 0"), 1)
	})
	t.Run("a click that closes its page", func(t *testing.T) {
		fresh(t, p, `<button onclick="window.open('')">open</button>`)
		popup, err := p.Popup(testContext(t), func(ctx context.Context) error { return p.Locator("button").Click(ctx) })
		do(t, err)
		fresh(t, popup, `<button onclick="window.close()">close</button>`)
		do(t, popup.Locator("button").Click(testContext(t)))
		eventually(t, "the popup is closed", popup.Closed)
		failsWith(t, popup.Locator("button").Click(testContext(t)), ErrClosed)
	})
	t.Run("an iframe that opens on the first click gets the second one", func(t *testing.T) {
		fresh(t, p, `<style>iframe{position:fixed;inset:0;width:100%;height:100%;border:0;display:none}</style>
			<button id=b onclick="window.hits=(window.hits||0)+1;f.style.display='block'">b</button><iframe id=f srcdoc="<body>"></iframe>`)
		failsWith(t, p.Locator("#b").DblClick(testContext(t)), ErrCovered, "another frame")
		equal(t, "hits", script[int](t, p, "window.hits"), 1)
	})
	t.Run("many clicks", func(t *testing.T) {
		fresh(t, p, `<button id=b onclick="window.hits=(window.hits||0)+1">b</button>`)
		do(t, p.Locator("#b").Click(testContext(t), ClickCount(40)))
		equal(t, "hits", script[int](t, p, "window.hits"), 40)
	})
	t.Run("no wait still checks the click", func(t *testing.T) {
		fresh(t, p, `<button id=b onmousemove="this.style.marginLeft='200px'" onclick="window.hit=1">b</button>`)
		do(t, p.Locator("#b").Click(testContext(t), NoWait()))
		equal(t, "hit", script[int](t, p, "window.hit || 0"), 1)
	})
	t.Run("a handler that does not end, and a server that does not answer", func(t *testing.T) {
		srv := startServer(t)
		srv.Handle("/stall.html", testserver.Route{Stall: true})
		fresh(t, p, `<div id=cover style="position:fixed;inset:0"></div><button id=b>b</button><a href="`+srv.Prefix+`/stall.html">a</a>
			<script>setTimeout(() => cover.remove(), 100); b.onclick = () => { for (const end = performance.now() + 1000; performance.now() < end;); }</script>`)
		err := p.Locator("#b").Click(within(t, 700*time.Millisecond))
		failsWith(t, err, context.DeadlineExceeded, "did not finish handling the input")
		err = p.Locator("a").Click(within(t, 2*time.Second))
		failsWith(t, err, ErrNavigation, "the server does not answer (timed out)")
		failsWith(t, p.Locator("a").Click(within(t, 300*time.Millisecond)), ErrNavigation, "stall")
		srv.Release("/stall.html")
	})
	t.Run("options that make no sense", func(t *testing.T) {
		fresh(t, p, `<button id=b>b</button>`)
		b := p.Locator("#b")
		failsWith(t, b.Click(testContext(t), Button("fourth")), ErrInvalid, "fourth")
		failsWith(t, b.Click(testContext(t), Modifiers("Hyper")), ErrInvalid, "Hyper")
		failsWith(t, b.Fill(testContext(t), "x", ClickCount(2)), ErrInvalid, "ClickCount does not work with fill")
		failsWith(t, b.Hover(testContext(t), Button("right")), ErrInvalid, "Button")
		failsWith(t, b.WaitFor(testContext(t), "ready"), ErrInvalid, "ready")
		failsWith(t, p.Locator("css=a[").Click(testContext(t)), ErrInvalid)
		failsWith(t, p.GetByText(RE(`a`)).Locator("").Click(testContext(t)), ErrInvalid, "empty")
	})
}

// The page changes at the worst moments: between the check and the press.
func TestClickRaces(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	atPress := func(t *testing.T, fn func()) {
		once := false
		p.hooks.beforePress = func() {
			if !once {
				once = true
				fn()
			}
		}
		t.Cleanup(func() { p.hooks = testHooks{} })
	}
	run := func(js string) func() {
		return func() {
			if err := p.Evaluate(context.Background(), js, nil); err != nil {
				t.Error(err)
			}
		}
	}
	const page = `<button id=b onclick="window.hits=(window.hits||0)+1">b</button><button id=other onclick="window.stray=1">o</button>`
	for _, c := range []struct{ name, js string }{
		{"moved", `b.style.marginLeft = '300px'`},
		{"covered for a moment", `(() => { const d = document.createElement('div'); d.style = 'position:fixed;inset:0'; document.body.append(d); setTimeout(() => d.remove(), 300); })()`},
		{"replaced", `b.outerHTML = b.outerHTML`},
		{"pushed away", `b.before(other)`},
	} {
		t.Run(c.name, func(t *testing.T) {
			fresh(t, p, page)
			atPress(t, run(c.js))
			do(t, p.Locator("#b").Click(testContext(t)))
			equal(t, "hits", script[int](t, p, "window.hits || 0"), 1)
			equal(t, "stray", script[int](t, p, "window.stray || 0"), 0)
		})
	}
	t.Run("nothing can tell what became of the press", func(t *testing.T) {
		fresh(t, p, page)
		atPress(t, func() {
			for guard := range int64(5) { // a new document counts its guards from 1
				p.mainFrame().tellForTest(t, injected.StopGuard, injected.StopArgs{Guard: guard, Drop: true})
			}
		})
		failsWith(t, p.Locator("#b").Click(testContext(t)), ErrNotApplied, "its guard is gone")
	})
	t.Run("navigated", func(t *testing.T) {
		srv := startServer(t)
		srv.Handle("/a.html", testserver.Route{Body: page})
		openAt(t, p, srv.Prefix+"/a.html")
		atPress(t, func() { openAt(t, p, srv.Prefix+"/a.html?2") })
		do(t, p.Locator("#b").Click(testContext(t)))
		equal(t, "hits", script[int](t, p, "window.hits || 0"), 1)
	})
	t.Run("cancelled", func(t *testing.T) {
		fresh(t, p, page+`<script>b.disabled = true</script>`)
		const limit = 600 * time.Millisecond
		if d := quickest(limit, func() {
			ctx, cancel := context.WithCancelCause(testContext(t))
			time.AfterFunc(200*time.Millisecond, func() { cancel(errors.New("enough")) })
			failsWith(t, p.Locator("#b").Click(ctx), context.Canceled, "disabled", "cancelled")
		}); d > limit {
			t.Errorf("it ended after %s", d)
		}
		// The poll in the page must not arm a guard or fill a field any more.
		run(`b.disabled = false`)()
		time.Sleep(200 * time.Millisecond)
		do(t, p.Mouse().Click(testContext(t), 5, 300))
		equal(t, "hits", script[int](t, p, "window.hits || 0"), 0)
	})
	t.Run("a cancelled fill changes nothing later", func(t *testing.T) {
		fresh(t, p, `<input id=i type=date disabled>`)
		ctx, cancel := context.WithTimeout(testContext(t), 200*time.Millisecond)
		defer cancel()
		failsWith(t, p.Locator("#i").Fill(ctx, "2024-01-02"), ErrNotReady, "disabled")
		run(`i.disabled = false`)()
		time.Sleep(200 * time.Millisecond)
		equal(t, "value", script[string](t, p, "i.value"), "")
	})
	t.Run("after a failure nothing is pressed or guarded", func(t *testing.T) {
		fresh(t, p, page+`<script>window.moves=[]; document.addEventListener('mousemove', e => moves.push(e.buttons + ':' + e.shiftKey))</script>`)
		atPress(t, run(`(() => { const d = document.createElement('div'); d.style = 'position:fixed;inset:0'; document.body.append(d); })()`))
		failsWith(t, p.Locator("#b").Click(within(t, 500*time.Millisecond), Modifiers("Shift")), ErrCovered, "covered by <div>")
		run(`moves.length = 0`)()
		do(t, p.Mouse().Move(testContext(t), 400, 300))
		// A move of the click that ran out of time can still arrive.
		equal(t, "moves", fmt.Sprint(slices.Compact(script[[]string](t, p, "moves"))), "[0:false]")
	})
}

func (f *Frame) tellForTest(t *testing.T, m injected.Method, args any) {
	t.Helper()
	var r injected.Result
	do(t, f.ask(testContext(t), m, args, &r))
}

// A list that is sorted again and uses its rows by index. The row under the mouse shows
// another name at any moment of the click.
func TestRowsThatAreUsedAgain(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	t.Parallel()
	p := openPage(t)
	content(t, p, `<ul id=u></ul><script>
		const names = ['ada', 'bob', 'cid', 'dan', 'eve'];
		window.wrong = []; window.right = 0;
		u.innerHTML = names.map(() => '<li><span></span> <button>delete</button></li>').join('');
		for (const li of u.children)
			li.lastChild.onclick = () => { const name = li.firstChild.textContent; name === 'cid' ? right++ : wrong.push(name) };
		const draw = () => [...u.children].forEach((li, i) => { li.firstChild.textContent = names[i] });
		draw();
		setInterval(() => { names.push(names.shift()); draw() }, 50)</script>`)
	const clicks = 100
	for range clicks {
		do(t, p.Locator("li", HasText("cid")).GetByRole("button").Click(testContext(t)))
	}
	equal(t, "wrong rows", strings.Join(script[[]string](t, p, "wrong"), " "), "")
	equal(t, "right rows", script[int](t, p, "right"), clicks)
}

// Two goroutines that use the same page. A page has one mouse and one focus.
func TestTwoActionsAtOnce(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	content(t, p, `<button id=a onclick="n++">a</button><button id=b onclick="n++">b</button><input id=i><input id=j>
		<div id=d style="width:50px;height:50px;background:red"></div><div id=z style="width:200px;height:50px;background:blue"></div>
		<script>window.n = 0; window.drops = 0; window.held = false; window.shifted = 0;
			d.onmousedown = () => held = true; z.onmouseup = () => { if (held) drops++; held = false };
			b.addEventListener('click', e => shifted += e.shiftKey)</script>`)
	const rounds = 40
	acts := []func(ctx context.Context, i int) error{
		func(ctx context.Context, _ int) error { return p.Locator("#a").Click(ctx, Modifiers("Shift")) },
		func(ctx context.Context, _ int) error { return p.Locator("#b").Click(ctx) },
		func(ctx context.Context, i int) error { return p.Locator("#i").Fill(ctx, fmt.Sprint("i", i)) },
		func(ctx context.Context, i int) error { return p.Locator("#j").Fill(ctx, fmt.Sprint("j", i)) },
		func(ctx context.Context, i int) error {
			if i%10 != 0 {
				return nil
			}
			return p.Locator("#d").DragTo(ctx, p.Locator("#z"))
		},
	}
	failed := make(chan error, len(acts))
	for _, act := range acts {
		go func() {
			var err error
			for i := 0; i < rounds && err == nil; i++ {
				err = act(testContext(t), i)
			}
			failed <- err
		}()
	}
	for range acts {
		if err := <-failed; err != nil {
			t.Error(err)
		}
	}
	equal(t, "clicks", script[int](t, p, "n"), 2*rounds)
	equal(t, "clicks with Shift", script[int](t, p, "shifted"), 0)
	equal(t, "drops", script[int](t, p, "drops"), rounds/10)
	equal(t, "values", script[string](t, p, "i.value + j.value"), "i39j39")
}

// A goroutine that waits for a cookie banner must not hold up the others.
func TestActionThatWaitsLetsOthersGo(t *testing.T) {
	srv := startServer(t)
	srv.Handle("/stall.js", testserver.Route{Stall: true})
	p := openPage(t)
	click := func(ctx context.Context) error { return p.Locator("#b").Click(ctx) }
	for _, c := range []struct {
		name, html string
		act        func(context.Context) error
	}{
		{"missing", ``, click},
		{"disabled", `<button id=b disabled>b</button>`, click},
		{"hidden", `<button id=b style="display:none">b</button>`, click},
		{"covered", `<button id=b>b</button><div style="position:fixed;inset:0">wait</div>`, click},
		{"no scripts yet", `<button id=b>b</button><script async src="/stall.js"></script>`, click},
		{"locked field", `<input id=b readonly>`, func(ctx context.Context) error { return p.Locator("#b").Fill(ctx, "x") }},
		{"no focus", `<input id=b disabled>`, func(ctx context.Context) error { return p.Locator("#b").Press(ctx, "a") }},
		{"no checkbox", `<input id=b type=checkbox disabled>`, func(ctx context.Context) error { return p.Locator("#b").Check(ctx) }},
		{"drag", `<button id=b disabled>b</button>`, func(ctx context.Context) error { return p.Locator("#none").DragTo(ctx, p.Locator("#b")) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv.Handle("/a.html", testserver.Route{Body: `<!doctype html><input id=i oninput="">` + c.html})
			openAt(t, p, srv.Prefix+"/a.html", Until(DOMContentLoaded))
			ctx, cancel := context.WithCancel(testContext(t))
			ended := make(chan error, 1)
			calls := p.calls.Load()
			go func() { ended <- c.act(ctx) }()
			eventually(t, "the other action looks", func() bool { return p.calls.Load() > calls })
			for i := range 10 {
				do(t, p.Locator("#i").Fill(within(t, 5*time.Second), fmt.Sprint(i)))
			}
			cancel()
			failsWith(t, <-ended, context.Canceled)
		})
	}
}

// Whatever delays the verdict of the guard, only the verdict proves a click.
func TestNothingButTheGuardProvesAClick(t *testing.T) {
	srv := startServer(t)
	srv.Handle("/204", testserver.Route{Status: 204})
	srv.Handle("/file", testserver.Route{Header: map[string]string{"Content-Type": "application/octet-stream"}, Body: "content"})
	p := openPage(t)
	for _, js := range []string{"alert('hi')", "location.href = '/204'", "location.href = '/file'", "location.href = 'mailto:a@b.c'"} {
		for _, cover := range []string{"div", "iframe"} {
			openAt(t, p, srv.Prefix+"/empty.html")
			script[any](t, p, `(js, cover) => {
				document.body.innerHTML = '<button id=b style="position:absolute;left:100px;top:100px">Pay</button>';
				window.n = 0; b.onclick = () => n++;
				window.addEventListener('mousemove', () => {
					document.body.insertAdjacentHTML('beforeend', '<' + cover + ' id=cover style="position:fixed;inset:0;width:100%;height:100%"></' + cover + '>'); eval(js);
				}, { once: true });
			}`, js, cover)
			failsWith(t, p.Locator("#b").Click(within(t, time.Second)), ErrCovered)
			equal(t, js+" "+cover, script[int](t, p, "n"), 0)
		}
	}
	t.Run("an iframe with a dialog gets one press", func(t *testing.T) {
		fresh(t, p, `<button id=b>b</button><iframe id=f style="position:fixed;inset:0;display:none" srcdoc="<body style='height:100vh' onpointerdown='parent.n++; alert()'>"></iframe>
			<script>window.n = 0; addEventListener('mousemove', () => { f.style.display = 'block' })</script>`)
		failsWith(t, p.Locator("#b").Click(within(t, time.Second)), ErrCovered, "covered by <iframe")
		equal(t, "presses", script[int](t, p, "n"), 1)
	})
	t.Run("disabled before the press", func(t *testing.T) {
		fresh(t, p, `<button id=b>b</button><script>window.log = []; for (const e of ['pointerdown', 'click']) b.addEventListener(e, () => log.push(e))</script>`)
		p.hooks.beforePress = func() {
			p.hooks.beforePress = nil
			script[any](t, p, "() => { b.disabled = true; setTimeout(() => { b.disabled = false }, 100) }")
		}
		do(t, p.Locator("#b").Click(testContext(t)))
		equal(t, "events", script[string](t, p, "log.join()"), "pointerdown,click")
	})
	t.Run("an iframe in its place", func(t *testing.T) {
		fresh(t, p, `<button id=b>b</button><script>addEventListener('mousemove', () => {
			b.outerHTML = '<iframe style="position:absolute;left:0;top:0"></iframe>'; }, { once: true })</script>`)
		failsWith(t, p.Locator("#b").Click(within(t, time.Second)), ErrNotFound)
	})
}

func TestDialogsDuringClicks(t *testing.T) {
	p := openPage(t)
	const page = `<button id=b>b</button><script>window.log = []; b.onclick = () => log.push('click'); b.ondblclick = () => log.push('dbl')</script>`
	log := func() string { return script[string](t, p, "log.join()") }
	t.Run("the click goes on", func(t *testing.T) {
		for _, on := range []string{"mousedown", "click"} {
			fresh(t, p, page+`<script>b.addEventListener('`+on+`', () => alert(1), { once: true })</script>`)
			do(t, p.Locator("#b").DblClick(testContext(t)))
			equal(t, on, log(), "click,click,dbl")
		}
	})
	openDialog := func() {
		seq := p.dialogSeq
		script[any](t, p, "() => { setTimeout(alert, 0) }")
		eventually(t, "the dialog", func() bool { p.browser.mu.Lock(); defer p.browser.mu.Unlock(); return p.dialogSeq != seq })
	}
	t.Run("an open dialog takes the press", func(t *testing.T) {
		defer p.OnDialog(func(*Dialog) error { time.Sleep(100 * time.Millisecond); return nil }).Stop()
		for _, count := range []int{1, 3} {
			fresh(t, p, page)
			p.hooks.beforePress = func() {
				p.hooks.beforePress = nil
				openDialog()
			}
			do(t, p.Locator("#b").Click(testContext(t), ClickCount(count)))
			equal(t, "clicks", strings.Count(log(), "click"), count)
		}
		// A drag moves twice and presses then.
		for input, want := range []string{"enter", "enter,down", "enter,down", "enter,down"} {
			fresh(t, p, `<button id=b>b</button><p id=z>z</p><script>window.log = []; b.onmouseenter = () => log.push('enter'); b.onmousedown = () => log.push('down')</script>`)
			n := 0
			p.hooks.beforeInput = func() {
				if n++; n == max(input, 1) {
					openDialog()
				}
			}
			if input == 0 {
				do(t, p.Locator("#b").Hover(testContext(t)))
			} else {
				do(t, p.Locator("#b").DragTo(testContext(t), p.Locator("#z")))
			}
			p.hooks.beforeInput = nil
			equal(t, fmt.Sprint("input ", input), log(), want)
		}
	})
	t.Run("at a random moment", func(t *testing.T) {
		if testing.Short() {
			t.Skip("slow")
		}
		for i := range 40 {
			fresh(t, p, page+`<script>b.addEventListener('mousedown', () => setTimeout(() => { alert(); log.push('told') }, 0), { once: true })</script>`)
			do(t, p.Locator("#b").Click(testContext(t), ClickCount(3)))
			eventually(t, "the dialog is closed", func() bool { return strings.Contains(log(), "told") })
			equal(t, fmt.Sprint("round ", i), strings.Count(log(), "click"), 3)
		}
	})
}

func TestIframesUnderHeadersAndTransforms(t *testing.T) {
	t.Parallel()
	srv := startServer(t)
	srv.Handle("/inner.html", testserver.Route{Body: `<body style="margin:0"><button id=b style="position:absolute;top:40px;left:30px;width:60px;height:20px" onclick="window.hit=1">b</button><div style="height:900px"></div>`})
	p := isolatedPage(t)
	for _, site := range []struct{ name, origin string }{{"same site", srv.Prefix}, {"other site", srv.Cross}} {
		t.Run(site.name, func(t *testing.T) {
			srv.Handle("/outer.html", testserver.Route{Body: `<body style="margin:0"><div style="position:fixed;top:0;left:0;right:0;height:400px;background:red;z-index:1">header</div>
				<div style="height:1500px"></div><iframe style="border:10px solid;padding:5px;width:300px;height:200px;transform:rotate(10deg) scale(.8)" src="` + site.origin + `/inner.html"></iframe><div style="height:1500px"></div>`})
			openAt(t, p, srv.Prefix+"/outer.html")
			// Scrolled so that the header covers the iframe.
			script[any](t, p, `scrollTo(0, 1400)`)
			b := p.FrameLocator("iframe").Locator("#b")
			do(t, b.Click(within(t, 10*time.Second)))
			var hit int
			do(t, b.Evaluate(testContext(t), "() => window.hit || 0", &hit))
			equal(t, "hit", hit, 1)

			box, err := b.BoundingBox(testContext(t))
			do(t, err)
			at := script[string](t, p, `(b => document.elementFromPoint(b.X + b.Width / 2, b.Y + b.Height / 2).localName)(`+fmt.Sprintf("{X:%f,Y:%f,Width:%f,Height:%f}", box.X, box.Y, box.Width, box.Height)+`)`)
			equal(t, "element at the box", at, "iframe")
		})
	}
	t.Run("perspective", func(t *testing.T) {
		srv.Handle("/outer.html", testserver.Route{Body: `<body style="margin:0"><div style="perspective:800px;width:400px;margin:100px"><iframe style="width:300px;height:200px;transform:rotateY(40deg)" src="` + srv.Cross + `/inner.html"></iframe>`})
		openAt(t, p, srv.Prefix+"/outer.html")
		failsWith(t, p.FrameLocator("iframe").Locator("#b").Click(within(t, time.Second)), ErrNotReady, "perspective")
	})
}

// Chromium draws no frames for an iframe of another site that is out of view, so an
// animation there never goes on.
func TestIframeOutOfViewIsAnimated(t *testing.T) {
	srv := startServer(t)
	srv.Handle("/inner.html", testserver.Route{Body: `<style>@keyframes glow{50%{opacity:.5}}</style><button id=b style="animation:glow 1s infinite" onclick="this.textContent = 'hit'">b</button>`})
	srv.Handle("/outer.html", testserver.Route{Body: `<div style="height:3000px"></div><iframe src="` + srv.Cross + `/inner.html"></iframe>`})
	p := isolatedPage(t)
	openAt(t, p, srv.Prefix+"/outer.html")
	b := p.FrameLocator("iframe").Locator("#b")
	do(t, b.Click(within(t, 5*time.Second)))
	do(t, Expect(b).ToHaveText(testContext(t), "hit"))
}

func TestFillProof(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	t.Run("a thief takes the focus before the text", func(t *testing.T) {
		fresh(t, p, `<input id=a value=old><input id=b>`)
		p.hooks.beforeText = func() {
			if err := p.Evaluate(context.Background(), `b.focus()`, nil); err != nil {
				t.Error(err)
			}
		}
		defer func() { p.hooks = testHooks{} }()
		err := p.Locator("#a").Fill(testContext(t), "hunter2")
		failsWith(t, err, ErrNotApplied, `the focus moved to <input id="b"/>`)
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error shows the value: %v", err)
		}
	})
	t.Run("the field had the text already and another one gets it", func(t *testing.T) {
		fresh(t, p, `<input id=a value=same><input id=b>`)
		p.hooks.beforeText = func() {
			if err := p.Evaluate(context.Background(), `b.focus()`, nil); err != nil {
				t.Error(err)
			}
		}
		defer func() { p.hooks = testHooks{} }()
		failsWith(t, p.Locator("#a").Fill(testContext(t), "same"), ErrNotApplied, `the focus moved to <input id="b"/>`)
	})
	for _, c := range []struct{ name, page, value, want string }{
		{"mask", `<input id=a oninput="this.value=this.value.replace(/\D/g,'')">`, "(1) 2", "12"},
		{"maxlength", `<input id=a maxlength=3>`, "hello", "hel"},
		{"next field gets the focus", `<input id=a oninput="b.focus()"><input id=b>`, "7", "7"},
		{"the field is drawn again", `<div id=r><input id=a oninput="const v=this.value;setTimeout(()=>{r.innerHTML='<input id=a>';r.firstChild.value=v})"></div>`, "abc", "abc"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fresh(t, p, c.page)
			do(t, p.Locator("#a").Fill(testContext(t), c.value))
			eventually(t, "the value is there", func() bool { return script[string](t, p, "document.getElementById('a').value") == c.want })
		})
	}
	t.Run("an editor learns its selection from the event", func(t *testing.T) {
		// Like Draft.js: its own copy of the selection says where the text goes.
		const editor = `<div id=e contenteditable>old text</div><script>
			let from = 0, to = 0;
			document.addEventListener('selectionchange', () => { const s = getSelection(); if (s.rangeCount) { const r = s.getRangeAt(0); from = r.startOffset; to = r.endContainer === e ? e.textContent.length : r.endOffset; } });
			e.addEventListener('beforeinput', event => {
				event.preventDefault();
				const text = e.textContent;
				e.textContent = text.slice(0, from) + event.data + text.slice(to);
			});</script>`
		for range 20 {
			fresh(t, p, editor)
			do(t, p.Locator("#e").Fill(testContext(t), "brand new"))
			equal(t, "text", script[string](t, p, "e.textContent"), "brand new")
		}
	})
	t.Run("the text goes beside the old one", func(t *testing.T) {
		fresh(t, p, `<input id=a value=old onbeforeinput="event.preventDefault();this.value=event.data+this.value">`)
		failsWith(t, p.Locator("#a").Fill(testContext(t), "new "), ErrNotApplied, "the old and the new text together")
	})
	t.Run("the reason stays when the time is short", func(t *testing.T) {
		fresh(t, p, `<input id=a value=old oninput="this.value='old'">`)
		failsWith(t, p.Locator("#a").Fill(within(t, 500*time.Millisecond), "new"), ErrNotApplied, "still has its old text")
	})
	t.Run("a form that goes on by itself after the last digit", func(t *testing.T) {
		fresh(t, p, `<div id=r><input id=a oninput="if(this.value.length===6)r.textContent='welcome'"></div>`)
		do(t, p.Locator("#a").Fill(testContext(t), "123456"))
		srv := startServer(t)
		srv.Handle("/code.html", testserver.Route{Body: `<input id=a oninput="location.href='/code.html?2'">`})
		openAt(t, p, srv.Prefix+"/code.html")
		do(t, p.Locator("#a").Fill(testContext(t), "123456"))
	})
	t.Run("the focus moves inside the target", func(t *testing.T) {
		const card = `<div id=card><input id=number oninput="if(this.value.length===4)code.focus()"><input id=code></div><script>number.focus()</script>`
		values := func() string { return script[string](t, p, "number.value + '|' + code.value") }
		fresh(t, p, card)
		do(t, p.Locator("#card").PressSequentially(testContext(t), "4242123"))
		equal(t, "values", values(), "4242|123")
		fresh(t, p, card)
		failsWith(t, p.Locator("#card").PressSequentially(testContext(t), "4242123", Secret()), ErrNotApplied, `moved the focus to <input id="code"/> after 4 of 7`)
		equal(t, "values", values(), "4242|")
	})
	t.Run("the page loads again in the middle of the text", func(t *testing.T) {
		srv := startServer(t)
		srv.Handle("/again.html", testserver.Route{Body: `<input id=a autofocus oninput="if(!location.search)location.href='/again.html?2'">`})
		openAt(t, p, srv.Prefix+"/again.html")
		failsWith(t, p.Locator("#a").PressSequentially(testContext(t), strings.Repeat("abcdefghij", 30)), ErrNotApplied, "the page navigated after")
	})
	t.Run("a timer moves the focus", func(t *testing.T) {
		fresh(t, p, `<div id=code><input maxlength=1><input maxlength=1><input maxlength=1></div>
			<script>code.oninput = e => { const next = e.target.nextElementSibling; if (next) setTimeout(() => next.focus()) }</script>`)
		do(t, p.Locator("#code input").First().PressSequentially(testContext(t), "123"))
		equal(t, "code", script[string](t, p, "[...code.children].map(i => i.value).join('')"), "123")
		fresh(t, p, `<input id=a oninput="if(this.value.length===3)setTimeout(()=>b.focus())"><input id=b>`)
		failsWith(t, p.Locator("#a").PressSequentially(testContext(t), "1234"), ErrNotApplied, "moved the focus to <input id=\"b\"/>")
	})
	t.Run("the page refuses the text", func(t *testing.T) {
		fresh(t, p, `<input id=a oninput="this.value=''">`)
		failsWith(t, p.Locator("#a").Fill(testContext(t), "hunter2"), ErrNotApplied, "empty")
	})
	t.Run("no value in any error", func(t *testing.T) {
		fresh(t, p, `<input id=n type=number><input id=d type=date><p id=mirror></p><input id=s oninput="mirror.textContent=this.value"><div id=box>x</div>`)
		for _, l := range []*Locator{p.Locator("#n"), p.Locator("#d"), p.Locator("#box")} {
			err := l.Fill(within(t, 500*time.Millisecond), "hunter2")
			if err == nil || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("%v", err)
			}
		}
		do(t, p.Locator("#s").Fill(testContext(t), "hunter2", Secret()))
		for _, err := range []error{
			Expect(p.Locator("#s")).ToHaveValue(within(t, 100*time.Millisecond), "other"),
			Expect(p.Locator("#s")).ToHaveValue(within(t, 100*time.Millisecond), "x"),
			Expect(p.Locator("#s")).Not().ToHaveValue(within(t, 100*time.Millisecond), "hunter2"),
			Expect(p.Locator("#mirror")).ToHaveText(within(t, 100*time.Millisecond), "other"),
			Expect(p.Locator("#mirror")).Not().ToHaveText(within(t, 100*time.Millisecond), "hunter2"),
			p.GetByRole("button", Name("hunter")).Click(within(t, 100*time.Millisecond)),
		} {
			if err == nil || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("%v", err)
			}
		}
	})
	t.Run("clear and type", func(t *testing.T) {
		fresh(t, p, `<input id=a value=abc><div id=e contenteditable>some <b>text</b></div>`)
		do(t, p.Locator("#a").Clear(testContext(t)))
		do(t, p.Locator("#e").Clear(testContext(t)))
		equal(t, "values", script[string](t, p, "a.value + '|' + e.innerText.trim()"), "|")
		do(t, p.Locator("#a").PressSequentially(testContext(t), "héllo 😀"))
		equal(t, "typed", script[string](t, p, "a.value"), "héllo 😀")
	})
}

// A form that saves when the focus leaves a field locks its fields for that time.
func TestFillWaitsForLockedField(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	const page = `<fieldset id=f style="border:0"><input id=a><input id=b oninput="n++"></fieldset><script>window.n = 0;
		window.lock = (e, what) => { e[what] = true; setTimeout(() => { e[what] = false }, 150) }</script>`
	for _, lock := range []string{"lock(b, 'disabled')", "lock(f, 'disabled')", "lock(b, 'readOnly')"} {
		fresh(t, p, page+`<script>a.onblur = () => `+lock+`</script>`)
		do(t, p.Locator("#a").Fill(testContext(t), "one"))
		do(t, p.Locator("#b").Fill(testContext(t), "two"))
		equal(t, lock, script[string](t, p, "b.value + n"), "two1")

		// The lock can also come after the last look, before the text.
		fresh(t, p, page+`<script>b.value = 'old'</script>`)
		p.hooks.beforeText = func() {
			p.hooks.beforeText = nil
			script[any](t, p, "() => { "+lock+" }")
		}
		do(t, p.Locator("#b").Fill(testContext(t), "two"))
		equal(t, lock+" late", script[string](t, p, "b.value + n"), "two1")
	}
	// With Force nobody waits for the lock.
	fresh(t, p, page+`<script>b.readOnly = true</script>`)
	failsWith(t, p.Locator("#b").Fill(testContext(t), "two", Force()), ErrNotApplied, "empty")
	// A field that took the text and is empty again got it. It must not come twice.
	fresh(t, p, page+`<script>b.oninput = () => { n++; b.value = ''; lock(b, 'disabled') }</script>`)
	failsWith(t, p.Locator("#b").Fill(testContext(t), "two"), ErrNotApplied, "empty")
	equal(t, "texts", script[int](t, p, "n"), 1)
}

// The first look finds the element disabled, and then a dialog comes in front of it.
func TestObstacleThatComesLater(t *testing.T) {
	p := openPage(t)
	content(t, p, `<input id=i><dialog id=d>x</dialog>`)
	const later = "() => { d.close(); i.disabled = true; setTimeout(() => { i.disabled = false; d.showModal() }, 200) }"
	script[any](t, p, later)
	failsWith(t, p.Locator("#i").Click(within(t, time.Second)), ErrCovered, "behind the open dialog")
	script[any](t, p, later)
	failsWith(t, p.Locator("#i").Press(within(t, time.Second), "a"), ErrNotReady, "behind the open dialog")
}

// An action that cannot start yet must not flood the page or the browser with tries.
func TestTriesAreFew(t *testing.T) {
	p := openPage(t)
	content(t, p, `<input id=a onblur="setTimeout(() => a.focus(), 0)"><input id=b onfocus="n++"><input id=c readonly><script>window.n = 0</script>`)
	do(t, p.Locator("#a").Focus(testContext(t)))
	failsWith(t, p.Locator("#b").Fill(within(t, time.Second), "x"), ErrNotReady, "the focus stays on <input id=")
	if n := script[int](t, p, "n"); n > 25 {
		t.Errorf("the field got the focus %d times in a second", n)
	}
	calls := p.calls.Load()
	failsWith(t, p.Locator("#c").Fill(within(t, time.Second), "x", Trial()), ErrNotReady, "read only")
	if n := p.calls.Load() - calls; n > 10 {
		t.Errorf("%d calls in a second", n)
	}
}

func TestTheEndOfTimeBlamesNobody(t *testing.T) {
	t.Parallel()
	s := &spot{page: openPage(t)}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 50 {
		err := s.takeTurn(ctx, false, func(context.Context, *spot) error { return nil })
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}

func TestCheckedStates(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	t.Run("the state comes late", func(t *testing.T) {
		fresh(t, p, `<div id=c role=switch aria-checked=false tabindex=0 onclick="window.n=(window.n||0)+1;setTimeout(()=>this.setAttribute('aria-checked','true'),400)">s</div>`)
		do(t, p.Locator("#c").Check(testContext(t)))
		equal(t, "clicks", script[int](t, p, "n"), 1)
	})
	t.Run("the state never comes", func(t *testing.T) {
		fresh(t, p, `<input id=c type=checkbox onclick="window.n=(window.n||0)+1;event.preventDefault()">`)
		failsWith(t, p.Locator("#c").Check(testContext(t)), ErrNotApplied, "still not checked")
		equal(t, "clicks", script[int](t, p, "n"), 1)
	})
	t.Run("the page takes the control away", func(t *testing.T) {
		fresh(t, p, `<ul><li><input type=checkbox onclick="this.parentNode.remove()">todo</li></ul>`)
		do(t, p.Locator("input").Check(testContext(t)))
	})
	t.Run("the control is drawn again", func(t *testing.T) {
		fresh(t, p, `<div id=r><input id=c type=checkbox></div><script>r.onclick = () => { window.n=(window.n||0)+1; r.innerHTML = '<input id=c type=checkbox checked>'; }</script>`)
		do(t, p.Locator("#c").Check(testContext(t)))
		equal(t, "clicks", script[int](t, p, "n"), 1)
	})
	t.Run("not a checkbox", func(t *testing.T) {
		fresh(t, p, `<p>x</p>`)
		failsWith(t, p.Locator("p").Check(testContext(t)), ErrInvalid)
	})
}

func TestDrag(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	t.Run("native", func(t *testing.T) {
		fresh(t, p, `<div id=a draggable=true style="width:80px;height:40px;background:red">a</div><div style="height:100px"></div><div id=z style="width:200px;height:100px;background:blue"></div>
			<script>window.log=[]; a.ondragstart=e=>{e.dataTransfer.setData('text/plain','cargo');log.push('start')}; a.ondragend=()=>log.push('end');
			z.ondragover=e=>{e.preventDefault();if(log.at(-1)!=='over')log.push('over')}; z.ondrop=e=>{e.preventDefault();log.push('drop '+e.dataTransfer.getData('text/plain'))}</script>`)
		do(t, p.Locator("#a").DragTo(testContext(t), p.Locator("#z")))
		eventually(t, "the drag ends", func() bool {
			return slices.Equal(script[[]string](t, p, "log"), []string{"start", "over", "drop cargo", "end"})
		})
	})
	t.Run("with mouse events, and the target makes room", func(t *testing.T) {
		fresh(t, p, `<style>div{position:absolute;width:60px;height:60px}</style><div id=z style="left:400px;top:200px;background:blue"></div><div id=a style="left:10px;top:10px;background:red"></div>
			<script>let held=false; window.moves=0;
			a.onpointerdown=()=>{held=true};
			onpointermove=e=>{if(!held)return;moves++;a.style.left=e.clientX-30+'px';a.style.top=e.clientY-30+'px';z.style.left='500px'};
			onpointerup=e=>{held=false;const r=z.getBoundingClientRect();window.dropped=e.clientX>r.left&&e.clientX<r.right&&e.clientY>r.top&&e.clientY<r.bottom}</script>`)
		do(t, p.Locator("#a").DragTo(testContext(t), p.Locator("#z")))
		equal(t, "dropped on the target", script[bool](t, p, "dropped"), true)
		if n := script[int](t, p, "moves"); n < 3 {
			t.Errorf("only %d moves", n)
		}
	})
	t.Run("an event that only looks like a native drag", func(t *testing.T) {
		fresh(t, p, `<p id=a>a</p><p id=z>z</p><script>let held = false; window.log = [];
			a.onmousedown = () => { held = true }; a.ondragstart = () => log.push('start');
			onmousemove = () => { if (held && !log.length) a.dispatchEvent(new DragEvent('dragstart', { bubbles: true })) };
			onmouseup = e => { held = false; log.push('drop on ' + e.target.id) }</script>`)
		do(t, p.Locator("#a").DragTo(within(t, 5*time.Second), p.Locator("#z")))
		equal(t, "log", script[string](t, p, "log.join()"), "start,drop on z")
	})
	t.Run("a list that is deaf after each change", func(t *testing.T) {
		// Like SortableJS: a row takes the place of the one that it is over, and then the
		// list ignores everything for 30 ms.
		const list = `<style>li{height:30px;width:100px;background:#ccc}</style><ul id=u></ul><script>
			u.innerHTML = [...'ABCDE'].map(c => '<li id=' + c + ' draggable=true>' + c + '</li>').join('');
			let dragged, deaf = false;
			const over = row => {
				if (deaf || !dragged || !row || row === dragged || row.parentNode !== u) return;
				const rows = [...u.children];
				rows.indexOf(dragged) < rows.indexOf(row) ? row.after(dragged) : row.before(dragged);
				deaf = true; setTimeout(() => deaf = false, 30);
			};
			KIND</script>`
		for _, kind := range []string{
			`u.ondragstart = e => { dragged = e.target; e.dataTransfer.setData('text', 'x') }; u.ondragover = e => { e.preventDefault(); over(e.target) }`,
			`u.onmousedown = e => { e.preventDefault(); dragged = e.target }; u.onmousemove = e => over(e.target); onmouseup = () => dragged = null`,
		} {
			for _, c := range []struct{ from, to, want string }{{"A", "B", "BACDE"}, {"A", "D", "BCDAE"}, {"E", "B", "AEBCD"}} {
				fresh(t, p, strings.Replace(list, "KIND", kind, 1))
				do(t, p.Locator("#"+c.from).DragTo(testContext(t), p.Locator("#"+c.to)))
				equal(t, c.from+" to "+c.to, script[string](t, p, "u.textContent"), c.want)
			}
		}
	})
	t.Run("a missing target leaves no button down", func(t *testing.T) {
		fresh(t, p, `<div id=a>a</div><script>window.up=0;onmouseup=()=>up++</script>`)
		// The start of a drag takes half a second on a Mac that draws slowly, and what the
		// test wants to see is the end of the time after it.
		err := p.Locator("#a").DragTo(within(t, 2*time.Second), p.Locator("#none"))
		failsWith(t, err, ErrNotFound, "#none")
		eventually(t, "the button is released", func() bool { return script[int](t, p, "up") == 1 })
	})
}

// A drag that never began must not let go of what others hold.
func TestDragThatFailsReleasesNothing(t *testing.T) {
	p := openPage(t)
	const page = `<body style="margin:0"><div id=a style="width:50px;height:50px;background:red"></div><div id=z style="width:200px;height:50px;background:blue"></div>
		<script>window.log = []; onmousedown = e => log.push('down ' + e.target.id); onmouseup = e => log.push('up ' + e.target.id)</script>`
	log := func() string { return script[string](t, p, "log.join()") }
	t.Run("of another drag", func(t *testing.T) {
		fresh(t, p, page)
		first := make(chan error, 1)
		go func() { first <- p.Locator("#a").DragTo(testContext(t), p.Locator("#z")) }()
		eventually(t, "the first drag", func() bool { return log() != "" })
		errorHas(t, p.Locator("#a").DragTo(within(t, 30*time.Millisecond), p.Locator("#z")), "another action on this page has not ended")
		do(t, <-first)
		equal(t, "events", log(), "down a,up z")
	})
	t.Run("of the mouse", func(t *testing.T) {
		fresh(t, p, page)
		do(t, p.Mouse().Move(testContext(t), 20, 20))
		do(t, p.Mouse().Down(testContext(t)))
		failsWith(t, p.Locator("#none").DragTo(within(t, 300*time.Millisecond), p.Locator("#z")), ErrNotFound)
		equal(t, "events", log(), "down a")
		do(t, p.Mouse().Up(testContext(t)))
	})
}

func TestUploads(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	dir := t.TempDir()
	for _, name := range []string{"one.txt", "two.txt"} {
		do(t, os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600))
	}
	fresh(t, p, `<input id=f type=file><input id=m type=file multiple><input id=d type=file webkitdirectory><input id=gone type=file onchange="this.value=''">`)
	do(t, p.Locator("#d").SetInputFiles(testContext(t), File{Path: dir}))
	equal(t, "files of the directory", script[int](t, p, "d.files.length"), 2)
	do(t, p.Locator("#gone").SetInputFiles(testContext(t), File{Path: filepath.Join(dir, "one.txt")}))
	do(t, p.Locator("#gone").SetInputFiles(testContext(t), File{Name: "a.json", Body: strings.NewReader("{}")}))
	do(t, p.Locator("#m").SetInputFiles(testContext(t), File{Name: "a.json", Body: strings.NewReader("{}")}, File{Name: "empty"}))
	equal(t, "types", script[string](t, p, "[...m.files].map(f => f.type + f.size).join()"), "application/json2,application/octet-stream0")
	for _, c := range []struct {
		name  string
		files []File
	}{
		{"#f", []File{{Name: "a"}, {Name: "b"}}},
		{"#f", []File{{Path: dir}}},
		{"#d", []File{{Name: "a"}}},
		{"#f", []File{{Path: filepath.Join(dir, "none")}}},
		{"#f", []File{{Path: dir, Body: strings.NewReader("")}}},
		{"#m", []File{{Path: filepath.Join(dir, "one.txt")}, {Name: "a"}}},
		{"#f", []File{{}}},
		{"#f", []File{{Name: "big", Body: zeros{}}}},
	} {
		failsWith(t, p.Locator(c.name).SetInputFiles(testContext(t), c.files...), ErrInvalid)
	}
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

func TestReads(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	fresh(t, p, `<h1 title=t>One <i hidden>two</i></h1><input id=i value=v><input id=r readonly><button disabled>b</button>
		<ul><li>a</li><li>b</li></ul><p id=none style="display:none">x</p><script>h = document.querySelector('h1'); h.addEventListener('ping', e => window.pinged = e.detail)</script>`)
	ctx := testContext(t)
	h := p.Locator("h1")
	text := func(want string) func(string, error) {
		return func(got string, err error) { t.Helper(); do(t, err); equal(t, "text", got, want) }
	}
	flag := func(want bool) func(bool, error) {
		return func(got bool, err error) { t.Helper(); do(t, err); equal(t, "state", got, want) }
	}
	text("One two")(h.TextContent(ctx))
	text("One")(h.InnerText(ctx))
	text(`One <i hidden="">two</i>`)(h.InnerHTML(ctx))
	text("v")(p.Locator("#i").InputValue(ctx))
	text(`- heading "One" [level=1]`)(h.AriaSnapshot(ctx))
	flag(true)(p.Locator("#i").IsEditable(ctx))
	flag(false)(p.Locator("#r").IsEditable(ctx))
	flag(true)(p.Locator("button").IsDisabled(ctx))
	flag(false)(p.Locator("button").IsEnabled(ctx))
	flag(true)(p.Locator("#missing").IsHidden(ctx))
	flag(false)(p.FrameLocator("#missing").Locator("a").IsVisible(ctx))
	value, ok, err := h.GetAttribute(ctx, "title")
	equal(t, "attribute", fmt.Sprint(value, ok, err), "ttrue <nil>")
	value, ok, err = h.GetAttribute(ctx, "nope")
	equal(t, "attribute", fmt.Sprint(value, ok, err), "false <nil>")
	texts, err := p.Locator("li").AllInnerTexts(ctx)
	equal(t, "texts", fmt.Sprint(texts, err), "[a b] <nil>")
	all, err := p.Locator("li").All(ctx)
	do(t, err)
	text("b")(all[1].TextContent(ctx))
	box, err := p.Locator("#none").BoundingBox(ctx)
	if box != nil || err != nil {
		t.Errorf("box of a hidden element: %v, %v", box, err)
	}
	do(t, h.DispatchEvent(ctx, "ping", map[string]any{"detail": 7}))
	equal(t, "event", script[int](t, p, "pinged"), 7)
	var sum int
	do(t, h.Evaluate(ctx, "(el, a, b) => a + b + el.childNodes.length // sum", &sum, 1, 0))
	equal(t, "evaluate", sum, 3)
	errorHas(t, h.Evaluate(ctx, "() => { throw new Error('boom') }", nil), "boom")
	errorHas(t, h.Evaluate(ctx, "e => {{", nil), "SyntaxError")
	failsWith(t, h.Evaluate(ctx, "() => { location.href = 'about:blank?2'; return new Promise(() => {}) }", nil), ErrNavigation, "navigated")
}

func TestNearMatches(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	fresh(t, p, `<button>Sign in</button><a href=#>Save</a><button>Save</button><button>Save</button><iframe id=f></iframe>`)
	failsWith(t, p.GetByRole("button", Name("Sign on")).Click(within(t, 300*time.Millisecond)), ErrNotFound, "no element matches (timed out)", `getByRole("button", Name("Sign in"`)
	if d := quickest(time.Second, func() {
		failsWith(t, p.GetByRole("button", Name("Save")).Click(testContext(t)), ErrAmbiguous, "2 elements match")
	}); d < 250*time.Millisecond || d > time.Second {
		t.Errorf("an ambiguous locator failed after %s, want about 300ms", d)
	}
	failsWith(t, p.FrameLocator("#g").Locator("b").Click(within(t, 300*time.Millisecond)), ErrNotFound, `no iframe matches locator("#g")`)
	failsWith(t, p.FrameLocator("a").Locator("b").Click(testContext(t)), ErrInvalid, "is not an iframe")
}

func TestLocatorMaskAndPicture(t *testing.T) {
	t.Parallel()
	p := openPage(t, Viewport(200, 100))
	fresh(t, p, `<body style="margin:0"><div id=a style="height:50px;background:#00f"></div><div class=m style="width:20px;height:20px;background:#0f0"></div><div class=m style="width:20px;height:20px;background:#0f0"></div>`)
	image, err := p.Screenshot(testContext(t), Mask(p.Locator(".m"), p.FrameLocator("#none").Locator("b"), p.Locator("#a").Locator("i")))
	do(t, err)
	if len(image) == 0 {
		t.Error("no image")
	}
	found, err := p.Locator(".m").handles(testContext(t))
	do(t, err)
	equal(t, "masked elements", len(found), 2)
	_, err = p.Screenshot(testContext(t), Mask(p.Locator("css=a[")))
	failsWith(t, err, ErrInvalid)
	_, err = p.Locator("#a").Screenshot(testContext(t), JPEG(50))
	do(t, err)
	_, err = p.Locator("#a").Screenshot(testContext(t), FullPage())
	failsWith(t, err, ErrInvalid, "FullPage does not work with an element")
}

// On a page that keeps moving things, no click is lost or doubled.
func TestManyClicks(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	t.Parallel()
	p := openPage(t)
	fresh(t, p, `<div id=pad></div><button id=b>b</button><script>window.n=0;b.onclick=()=>n++;
		let i=0;setInterval(()=>{pad.style.height=(++i%7)*9+'px'},40)</script>`)
	b := p.Locator("#b")
	const clicks = 300
	for i := range clicks {
		do(t, b.Click(testContext(t)))
		if n := script[int](t, p, "n"); n != i+1 {
			t.Fatalf("%d clicks after %d", n, i+1)
		}
	}
}

// A worker target that lost its session before it resumed never started.
func TestServiceWorkerStarts(t *testing.T) {
	t.Parallel()
	srv := startServer(t)
	b := launchBrowser(t)
	for range 5 {
		p := pageOf(t, b)
		openAt(t, p, srv.Prefix+"/serviceworkers/fetch/sw.html")
		ctx := within(t, 5*time.Second)
		do(t, p.Evaluate(ctx, "async () => { await window.activationPromise; return 1 }", nil))
	}
}

func TestDownloadCutByCloseOfContext(t *testing.T) {
	t.Parallel()
	srv := startServer(t)
	srv.Handle("/endless", testserver.Route{Header: map[string]string{"Content-Type": "application/octet-stream", "Content-Disposition": "attachment"}, Body: "Hello world", Endless: true})
	for name, end := range map[string]func(*Page) error{
		"context": func(p *Page) error { return p.Context().Close() },
		"browser": func(p *Page) error { return p.browser.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			p := openPage(t)
			openAt(t, p, srv.Prefix+"/empty.html")
			content(t, p, `<a href="`+srv.Prefix+`/endless">d</a>`)
			d, err := p.Download(testContext(t), func(ctx context.Context) error { return p.Locator("a").Click(ctx) })
			do(t, err)
			do(t, end(p))
			_, err = d.Open(within(t, 5*time.Second))
			failsWith(t, err, ErrClosed)
		})
	}
}

// The browser can still write the file of a cut download when it says that the context is gone.
func TestCloseContextWhileFilesAreWritten(t *testing.T) {
	t.Parallel()
	c := openPage(t).Context()
	written := make(chan struct{})
	go func() {
		defer close(written)
		var end time.Time
		for i := 0; end.IsZero() || time.Now().Before(end); i++ {
			_ = os.WriteFile(filepath.Join(c.downloadDir, strconv.Itoa(i%100)), nil, 0o600)
			select {
			case <-c.goneCh:
				if end.IsZero() {
					end = time.Now().Add(50 * time.Millisecond)
				}
			default:
			}
		}
	}()
	do(t, c.Close())
	<-written
	if _, err := os.Stat(c.downloadDir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the directory of the downloads is still there: %v", err)
	}
}

// A locator built on the page means the same inside a frame.
func TestPageLocatorInsideFrame(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	content(t, p, `<b>out</b><iframe srcdoc="<p id=x><b>in</b></p><p id=y>no</p>"></iframe><iframe id=z></iframe>`)
	f := p.FrameLocator("iframe >> nth=0")
	do(t, Expect(f.Locator("p", Has(p.Locator("b")))).ToHaveAttribute(within(t, 2*time.Second), "id", "x"))
	other := p.FrameLocator("#z").Locator("b")
	failsWith(t, f.Locator("p", Has(other)).Click(within(t, time.Second)), ErrInvalid, "another frame")
}

// A page that computes, or a slow machine, has not said that an element is missing or hidden.
func TestReadsOfAPageThatComputes(t *testing.T) {
	t.Parallel()
	const ms = 3000 // more than documentLimit
	for name, read := range map[string]func(context.Context, *Page) (any, error){
		"IsVisible": func(ctx context.Context, p *Page) (any, error) { return p.Locator("h1").IsVisible(ctx) },
		"IsHidden": func(ctx context.Context, p *Page) (any, error) {
			hidden, err := p.Locator("h1").IsHidden(ctx)
			return !hidden, err
		},
		"Count": func(ctx context.Context, p *Page) (any, error) {
			n, err := p.Locator("h1").Count(ctx)
			return n == 1, err
		},
		"EvaluateAll": func(ctx context.Context, p *Page) (found any, err error) {
			err = p.Locator("h1").EvaluateAll(ctx, "list => list.length === 1", &found)
			return found, err
		},
		"Highlight": func(ctx context.Context, p *Page) (any, error) {
			_, err := p.Locator("h1").Highlight(ctx)
			return true, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := openPage(t)
			begin := func() {
				openAt(t, p, "about:blank")
				script[any](t, p, `ms => {
					document.body.innerHTML = '<h1>hi</h1>';
					setTimeout(() => { for (const end = Date.now() + ms; Date.now() < end;); });
				}`, ms)
			}
			begin()
			got, err := read(testContext(t), p)
			do(t, err)
			equal[any](t, "answer", got, true)

			begin()
			if _, err := read(within(t, documentLimit+300*time.Millisecond), p); err != nil { // without one, the page has answered before it computed
				failsWith(t, err, context.DeadlineExceeded, "the page did not answer")
			}
		})
	}
}

// An iframe that never answers does not keep an action in the page from its element, also when an
// overlay could be in it.
func TestOverlayInAnIframeThatComputes(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	s.Handle("/ad", testserver.Route{Header: htmlHeader, Body: `<p>ad</p><script>onload = () => setTimeout(() => { for (;;); }, 500)</script>`})
	p := pageOf(t, launchBrowser(t, WithChromium(ChromiumOptions{Args: []string{"--site-per-process"}})))
	openAt(t, p, s.Prefix+"/empty.html")
	content(t, p, `<button onclick="window.hit = true">x</button><iframe src="`+s.Cross+`/ad"></iframe>`)
	eventually(t, "the iframe is there", func() bool { return len(p.Frames()) == 2 && strings.HasSuffix(p.Frames()[1].URL(), "/ad") })
	time.Sleep(700 * time.Millisecond)
	p.AddLocatorHandler(p.FrameLocator("iframe").Locator("#close"), func(context.Context, *Locator) error { return nil })
	do(t, p.Locator("button").Click(within(t, 20*time.Second)))
	equal(t, "clicked", script[bool](t, p, "window.hit"), true)
}
