package saltimbanque

import (
	"context"
	"errors"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// framedAt opens a page at an address of the server, by itself or in an iframe.
func framedAt(t *testing.T, srv *testserver.Server, site, path string, opts ...ContextOption) (p *Page, in Finder, frame func() *Frame) {
	t.Helper()
	p = isolatedPage(t, append(opts, HydrationGrace(0), Timeouts(5*time.Second, 5*time.Second))...)
	if site == "" {
		openAt(t, p, srv.Prefix+path)
		return p, p, p.mainFrame
	}
	srv.Handle("/around.html", testserver.Route{Body: `<!doctype html><body style="margin:0"><iframe id=f style="border:0;width:300px;height:200px" src="` + site + path + `"></iframe>`})
	openAt(t, p, srv.Prefix+"/around.html")
	return p, p.FrameLocator("#f"), func() *Frame { return p.frames()[1] }
}

// inEachPlace runs a test for a page, for an iframe, and for one with a process of its own.
func inEachPlace(t *testing.T, test func(t *testing.T, srv *testserver.Server, site string)) {
	t.Helper()
	for name, site := range map[string]func(*testserver.Server) string{
		"page":                      func(*testserver.Server) string { return "" },
		"iframe":                    func(s *testserver.Server) string { return s.Prefix },
		"iframe in its own process": func(s *testserver.Server) string { return s.Cross },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := startServer(t)
			test(t, srv, site(srv))
		})
	}
}

// replaceDocument goes to /next.html and waits until it is drawn.
func replaceDocument(t *testing.T, f *Frame) {
	t.Helper()
	do(t, f.evalFunc(testContext(t), mainWorld, "() => { setTimeout(() => location.href = '/next.html') }", nil))
	do(t, f.await(testContext(t), func() bool { return strings.HasSuffix(f.url, "/next.html") && f.loaded }))
	do(t, f.eval(testContext(t), utilityWorld, "new Promise(done => requestAnimationFrame(() => requestAnimationFrame(() => done())))", nil))
}

const toldPage = `<!doctype html><body style="margin:0"><script>const tell = what => navigator.sendBeacon('/' + what)</script>`

// The document leaves by itself just before the press. What gets the press then is not the
// element that was measured.
func TestDocumentLeavesBeforeThePress(t *testing.T) {
	for name, press := range waysToPress {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testDocumentLeavesBeforeThePress(t, press)
		})
	}
}

var waysToPress = map[string]func(context.Context, *Locator) error{
	"at once":  func(ctx context.Context, l *Locator) error { return l.Click(ctx) },
	"slowly":   func(ctx context.Context, l *Locator) error { return l.Click(ctx, Delay(20*time.Millisecond)) },
	"in steps": func(ctx context.Context, l *Locator) error { return l.Click(ctx, Steps(3)) },
	"a tap":    func(ctx context.Context, l *Locator) error { return l.Tap(ctx) },
}

func testDocumentLeavesBeforeThePress(t *testing.T, press func(context.Context, *Locator) error) {
	inEachPlace(t, func(t *testing.T, srv *testserver.Server, site string) {
		srv.Handle("/first.html", testserver.Route{Body: toldPage + `<button id=b onclick="tell('old')">save</button>`})
		for _, c := range []struct{ name, next, clicked, reason string }{
			{"nothing is there", `<button id=b style="margin-top:100px" onclick="tell('saved')">save</button>`, "/saved", ""},
			{"the same element is there", `<button id=b onclick="tell('saved')">save</button>`, "/saved", ""},
			{"another element is there", `<button onclick="tell('deleted')">delete</button><p><button id=b onclick="tell('saved')">save</button>`, "/deleted", `another document came before the input, and <button onclick="tell('deleted')">delete</button> got the press`},
		} {
			srv.Handle("/next.html", testserver.Route{Body: toldPage + c.next})
			p, in, frame := framedAt(t, srv, site, "/first.html", Touch())
			p.hooks.beforeInput = func() {
				p.hooks.beforeInput = nil
				replaceDocument(t, frame())
			}
			before := srv.Requests(c.clicked)
			err := press(testContext(t), in.Locator("#b"))
			if c.reason != "" {
				errorHas(t, err, c.reason)
			} else if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			eventually(t, c.name, func() bool { return srv.Requests(c.clicked) > before })
			equal(t, c.name, srv.Requests(c.clicked)-before, 1)
		}
	})
}

// The touch of a tap finds the next document while it is still empty, and the click, which the
// browser makes later, finds the button there. Another try would be a second click.
func TestTapWhoseClickComesToTheNextDocument(t *testing.T) {
	inEachPlace(t, func(t *testing.T, srv *testserver.Server, site string) {
		srv.Handle("/first.html", testserver.Route{Body: toldPage + `<button id=b onclick="tell('old')">save</button>`})
		for _, c := range []struct{ next, reason string }{
			{`<button id=b onclick="tell('clicked')">save</button>`, ""},
			{`<button onclick="tell('clicked')">delete</button>`, `another document came before the input, and <button onclick="tell('clicked')">delete</button> got the press`},
		} {
			srv.Handle("/next.html", testserver.Route{Body: toldPage + `<script>addEventListener('pointerup', () => { document.body.innerHTML = ` + strconv.Quote(c.next) + `; }, { once: true })</script>`})
			_, in, frame := framedAt(t, srv, site, "/first.html", Touch())
			p := frame().page
			p.hooks.beforeInput = func() {
				p.hooks.beforeInput = nil
				replaceDocument(t, frame())
			}
			before := srv.Requests("/clicked")
			err := in.Locator("#b").Tap(testContext(t))
			if c.reason == "" {
				do(t, err)
			} else {
				errorHas(t, err, c.reason)
			}
			script[any](t, p, "new Promise(done => setTimeout(() => done(0), 200))") // for a second click
			equal(t, "clicks", srv.Requests("/clicked")-before, 1)
		}
	})
}

// A click that is reported has happened, once, also when the document leaves by itself while
// the press is on its way. When nothing can tell, the click fails and says so. A document that
// leaves while Delay holds the button has got the press.
func TestClicksInADocumentThatReloads(t *testing.T) {
	testPressesInADocumentThatReloads(t, 280, func(ctx context.Context, l *Locator, n int) (whole bool, err error) {
		if n%2 == 1 {
			return false, l.Click(ctx, Delay(1+rand.N(60*time.Millisecond)))
		}
		return true, l.Click(ctx)
	})
}

// The browser makes the click of a tap after the touch, so the document can leave between them.
// A touch waits for the next picture, so it needs more time than a click.
func TestTapsInADocumentThatReloads(t *testing.T) {
	testPressesInADocumentThatReloads(t, 600, func(ctx context.Context, l *Locator, _ int) (whole bool, err error) { return false, l.Tap(ctx) }, Touch())
}

// A guard in an iframe that has seen nothing: another frame got the press, or the document of the
// iframe is about to be replaced and heard nothing any more. Only the first is a cover.
func TestSilentGuardOfADocumentThatLeaves(t *testing.T) {
	srv := startServer(t)
	srv.Handle("/first.html", testserver.Route{Body: "first"})
	srv.Handle("/next.html", testserver.Route{Body: "next", Stall: true})
	p, _, frame := framedAt(t, srv, srv.Prefix, "/first.html")
	f, ctx := frame(), testContext(t)
	a, err := f.adapter(ctx)
	do(t, err)
	b := p.beginBarrier()
	defer b.end()
	replaced := func() bool {
		left, err := b.replaced(ctx, f, a.ctx.js)
		do(t, err)
		return left
	}
	equal(t, "replaced, when nothing leaves", replaced(), false)

	do(t, f.evalFunc(ctx, mainWorld, "() => { setTimeout(() => location.href = '/next.html') }", nil))
	do(t, p.await(ctx, func() bool { return f.pending != nil }))
	other := driver.World(nil)
	p.browser.mu.Lock()
	b.told[other] = told{frame: p.main, stray: true}
	p.browser.mu.Unlock()
	equal(t, "replaced, when another frame has the press", replaced(), false)

	p.browser.mu.Lock()
	delete(b.told, other)
	p.browser.mu.Unlock()
	time.AfterFunc(50*time.Millisecond, func() { srv.Release("/next.html") })
	equal(t, "replaced, when another document comes", replaced(), true)
}

// The browser never lets go of a finger that is on an iframe when the document there leaves. Each
// tap after that has no pointer events, in the whole page, until we free the finger. The page
// must see nothing of that.
func TestTapAfterADocumentLeftUnderTheFinger(t *testing.T) {
	const listens = `<script>
		top.got = top.got || [];
		for (const type of ['pointerdown', 'touchstart', 'pointermove', 'touchmove', 'pointercancel', 'touchcancel', 'pointerup', 'touchend', 'scroll', 'click'])
			addEventListener(type, e => top.got.push(type + (type === 'pointerdown' && !e.isPrimary ? ' of a second finger' : '')), true);
	</script>`
	for name, style := range map[string]string{"a page": "", "a page that forbids to scroll": "touch-action:none", "a modal": "modal"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := startServer(t)
			srv.Handle("/in.html", testserver.Route{Body: `<!doctype html><body style="margin:0;` + style + `">` + listens + `<button style="margin:20px">save</button>`})
			frame := `<iframe id=f style="border:0;width:300px;height:200px" src="/in.html"></iframe>`
			if style == "modal" {
				frame = `<dialog id=d>` + frame + `</dialog><script>d.showModal()</script>`
			}
			srv.Handle("/around.html", testserver.Route{Body: `<!doctype html><body style="margin:0;` + style + `">` + listens + frame + `<button id=out>out</button><div style="height:3000px"></div>`})
			p := isolatedPage(t, Touch(), HydrationGrace(0))
			openAt(t, p, srv.Prefix+"/around.html")
			button := p.FrameLocator("#f").Locator("button")
			got := func() string {
				return script[string](t, p, "() => { const all = got.join(); got = []; return all }")
			}
			do(t, button.Tap(testContext(t)))
			whole := got()
			equal(t, "a tap", whole, "pointerdown,touchstart,pointerup,touchend,click")

			box, err := button.BoundingBox(testContext(t))
			do(t, err)
			s, err := p.Chromium().NewSession(testContext(t))
			do(t, err)
			touch := func(kind string, points ...map[string]any) {
				do(t, s.Send(testContext(t), "Input.dispatchTouchEvent", map[string]any{"type": kind, "touchPoints": append([]map[string]any{}, points...)}, nil))
			}
			touch("touchStart", map[string]any{"x": box.X + 5, "y": box.Y + 5})
			do(t, p.Evaluate(testContext(t), "() => new Promise(done => { f.onload = () => done(); f.contentWindow.location.reload() })", nil))
			touch("touchEnd")
			got()

			for range 2 {
				do(t, button.Tap(testContext(t)))
				equal(t, "a tap after it", got(), whole)
			}
			equal(t, "how far the page has scrolled", script[float64](t, p, "scrollY + f.contentWindow.scrollY"), 0)
			equal(t, "what is left in the page", script[int](t, p, "document.querySelectorAll('[popover]').length"), 0)
		})
	}
}

// press reports whether its success stands for a click, and not only for a press.
func testPressesInADocumentThatReloads(t *testing.T, lifeMS int, press func(ctx context.Context, l *Locator, n int) (whole bool, err error), opts ...ContextOption) {
	inEachPlace(t, func(t *testing.T, srv *testserver.Server, site string) {
		srv.Handle("/reloads.html", testserver.Route{Body: toldPage + `<p id=p></p><script>
			setTimeout(() => { p.innerHTML = "<button id=b onpointerdown=press() onclick=clicked() style=margin:20px>save</button>"; }, 30);
			// The click of a tap can come to a button that has not had the touch.
			let down = false;
			const press = () => { down = true; tell('pressed'); };
			const clicked = () => { if (!down) tell('pressed'); down = false; tell('clicked'); };
			setTimeout(() => location.reload(), ` + strconv.Itoa(lifeMS) + `)</script>`})
		_, in, _ := framedAt(t, srv, site, "/reloads.html", opts...)
		before, pressed, clicks, presses, unknown := srv.Requests("/clicked"), srv.Requests("/pressed"), 0, 0, 0
		for n := range 30 {
			time.Sleep(rand.N(time.Duration(lifeMS/4) * time.Millisecond)) // each press starts at another moment of the document
			switch whole, err := press(testContext(t), in.Locator("#b"), n); {
			case err == nil && whole:
				clicks++
			case err == nil:
				presses++
			case errors.Is(err, context.DeadlineExceeded): // on a busy machine the browser can forget to answer
				unknown++
			default:
				errorHas(t, err, "another document came before the input, and")
				unknown++
			}
		}
		eventually(t, "every click arrives", func() bool { return srv.Requests("/clicked")-before >= clicks })
		eventually(t, "every press arrives", func() bool { return srv.Requests("/pressed")-pressed >= clicks+presses })
		if n := srv.Requests("/clicked") - before; n > clicks+presses+unknown {
			t.Errorf("%d clicks arrived, but %d were reported and %d are unknown", n, clicks+presses, unknown)
		}
		t.Logf("%d of 30 are unknown", unknown)
		if clicks+presses == 0 {
			t.Error("not one was reported, so this proves nothing")
		}
	})
}

func TestDocumentLeavesBeforeHoverAndCheck(t *testing.T) {
	inEachPlace(t, func(t *testing.T, srv *testserver.Server, site string) {
		srv.Handle("/first.html", testserver.Route{Body: toldPage + `<div id=a>a</div><input id=c type=checkbox>`})
		srv.Handle("/next.html", testserver.Route{Body: toldPage + `<div id=a style="margin-top:80px" onmouseenter="tell('hovered')">a</div><input id=c type=checkbox onclick="tell('checked')">`})
		before := map[string]int{"/hovered": srv.Requests("/hovered"), "/checked": srv.Requests("/checked")}
		for name, act := range map[string]func(*Locator) error{
			"/hovered": func(l *Locator) error { return l.Locator("#a").Hover(testContext(t)) },
			"/checked": func(l *Locator) error { return l.Locator("#c").Check(testContext(t)) },
		} {
			p, in, frame := framedAt(t, srv, site, "/first.html")
			p.hooks.beforeInput = func() {
				p.hooks.beforeInput = nil
				replaceDocument(t, frame())
			}
			do(t, act(in.Locator("body")))
			eventually(t, name, func() bool { return srv.Requests(name) > before[name] })
		}
		equal(t, "checks", srv.Requests("/checked")-before["/checked"], 1)
	})
}

// A page that closes because of the press has handled it. One that closed before has not.
func TestPageClosesDuringAClick(t *testing.T) {
	p := openPage(t)
	for _, c := range []struct {
		name  string
		early bool
	}{{"by the click", false}, {"by itself", true}} {
		content(t, p, `<button onclick="const w = window.open('about:blank', ''); w.document.write('<button onclick=window.close()>ok</button>')">open</button>`)
		popup, err := p.Popup(testContext(t), func(ctx context.Context) error { return p.Locator("button").Click(ctx) })
		if err != nil {
			t.Fatal(err)
		}
		if c.early {
			popup.hooks.beforeInput = func() {
				popup.hooks.beforeInput = nil
				script[any](t, popup, "() => { close() }")
				<-popup.goneCh
			}
		}
		err = popup.Locator("button").Click(testContext(t))
		if c.early {
			failsWith(t, err, ErrClosed, "the page was closed")
		} else {
			do(t, err)
		}
	}
}

// waysToSend are the actions whose events come from a script.
var waysToSend = map[string]func(*testing.T, *Locator) error{
	"DispatchEvent": func(t *testing.T, l *Locator) error { return l.DispatchEvent(testContext(t), "drop", nil) },
	"Drop": func(t *testing.T, l *Locator) error {
		return l.Drop(testContext(t), DropData{Text: map[string]string{"text/plain": "x"}})
	},
}

// The document leaves by itself just before the event.
func TestDocumentLeavesBeforeTheEvent(t *testing.T) {
	inEachPlace(t, func(t *testing.T, srv *testserver.Server, site string) {
		srv.Handle("/first.html", testserver.Route{Body: "<button>b</button>"})
		srv.Handle("/next.html", testserver.Route{Body: "<button>b</button>"})
		for name, send := range waysToSend {
			p, in, frame := framedAt(t, srv, site, "/first.html")
			p.hooks.beforeInput = func() {
				p.hooks.beforeInput = nil
				replaceDocument(t, frame())
			}
			t.Log(name)
			failsWith(t, send(t, in.Locator("button")), ErrNotApplied, "another document came before the event")
		}
	})
}

// An event that removes its own iframe has done its work.
func TestEventThatRemovesItsFrame(t *testing.T) {
	p := openPage(t)
	for _, send := range waysToSend {
		fresh(t, p, `<iframe srcdoc="<button ondragover='event.preventDefault()' ondrop='frameElement.remove()'>b</button>"></iframe>`)
		do(t, send(t, p.FrameLocator("iframe").Locator("button")))
	}
}

// Go names an element by a number. That of an old document must not name one of the next.
func TestNumbersOfElementsAreNotUsedAgain(t *testing.T) {
	srv := startServer(t)
	srv.Handle("/a.html", testserver.Route{Body: `<input>`})
	p := openPage(t)
	seen := map[int64]bool{}
	for range 5 {
		openAt(t, p, srv.Prefix+"/a.html")
		var r injected.ResolveResult
		q := injected.Query{Selector: "css=input", BudgetMS: 1000, FrameVisible: true}
		do(t, p.mainFrame().ask(testContext(t), injected.Resolve, injected.ResolveArgs{Query: q}, &r))
		if r.ID == 0 || seen[r.ID] {
			t.Fatalf("%d was used before: %v", r.ID, seen)
		}
		seen[r.ID] = true
	}
}

// The mouse on its way to the element makes the page leave. The click belongs to the next
// document, and it happens once. When no document comes, it belongs to this one.
func TestPageLeavesWhenTheMouseComes(t *testing.T) {
	inEachPlace(t, func(t *testing.T, srv *testserver.Server, site string) {
		srv.Handle("/nothing", testserver.Route{Status: 204})
		srv.Handle("/next.html", testserver.Route{Body: toldPage + `<button id=b onclick="tell('next')">save</button>`, Delay: 200 * time.Millisecond})
		for address, want := range map[string]string{"/next.html": "/next", "/nothing": "/first"} {
			srv.Handle("/first.html", testserver.Route{Body: toldPage + `<button id=b onclick="tell('first')">save</button>
				<script>b.onmousemove = () => { location.href = '` + address + `' }</script>`})
			_, in, _ := framedAt(t, srv, site, "/first.html")
			before := map[string]int{"/first": srv.Requests("/first"), "/next": srv.Requests("/next")}
			do(t, in.Locator("#b").Click(testContext(t)))
			eventually(t, "the click arrives", func() bool { return srv.Requests(want) > before[want] })
			equal(t, address, srv.Requests("/first")-before["/first"]+srv.Requests("/next")-before["/next"], 1)
		}
	})
}
