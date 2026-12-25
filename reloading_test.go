package saltimbanque

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// framedAt opens a page at an address of the server, by itself or in an iframe.
func framedAt(t *testing.T, srv *testserver.Server, site, path string) (p *Page, in Finder, frame func() *Frame) {
	t.Helper()
	p = isolatedPage(t, HydrationGrace(0), Timeouts(5*time.Second, 5*time.Second))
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
	srv := startServer(t)
	for _, c := range []struct{ name, site string }{{"page", ""}, {"iframe", srv.Prefix}, {"iframe in its own process", srv.Cross}} {
		t.Run(c.name, func(t *testing.T) { test(t, srv, c.site) })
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
	inEachPlace(t, func(t *testing.T, srv *testserver.Server, site string) {
		srv.Handle("/first.html", testserver.Route{Body: toldPage + `<button id=b onclick="tell('old')">save</button>`})
		for _, c := range []struct{ name, next, clicked, reason string }{
			{"nothing is there", `<button id=b style="margin-top:100px" onclick="tell('saved')">save</button>`, "/saved", ""},
			{"the same element is there", `<button id=b onclick="tell('saved')">save</button>`, "/saved", ""},
			{"another element is there", `<button onclick="tell('deleted')">delete</button><p><button id=b onclick="tell('saved')">save</button>`, "/deleted", `another document came while the mouse was on its way, and <button onclick="tell('deleted')">delete</button> got the press`},
		} {
			srv.Handle("/next.html", testserver.Route{Body: toldPage + c.next})
			p, in, frame := framedAt(t, srv, site, "/first.html")
			p.hooks.beforeInput = func() {
				p.hooks.beforeInput = nil
				replaceDocument(t, frame())
			}
			before := srv.Requests(c.clicked)
			err := in.Locator("#b").Click(testContext(t))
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

// A click that is reported has happened, once, also when the document leaves by itself while
// the press is on its way. When nothing can tell, the click fails and says so.
func TestClicksInADocumentThatReloads(t *testing.T) {
	inEachPlace(t, func(t *testing.T, srv *testserver.Server, site string) {
		srv.Handle("/reloads.html", testserver.Route{Body: toldPage + `<p id=p></p><script>
			setTimeout(() => { p.innerHTML = "<button id=b onclick=tell('clicked') style=margin:20px>save</button>"; }, 30);
			setTimeout(() => location.reload(), 280)</script>`})
		_, in, _ := framedAt(t, srv, site, "/reloads.html")
		before, reported, unknown := srv.Requests("/clicked"), 0, 0
		for range 30 {
			time.Sleep(rand.N(60 * time.Millisecond)) // each click starts at another moment of the document
			switch err := in.Locator("#b").Click(testContext(t)); {
			case err == nil:
				reported++
			case errors.Is(err, context.DeadlineExceeded): // on a busy machine the browser can forget to answer
				unknown++
			default:
				errorHas(t, err, "another document came while the mouse was on its way, and")
				unknown++
			}
		}
		eventually(t, "every click arrives", func() bool { return srv.Requests("/clicked")-before >= reported })
		if n := srv.Requests("/clicked") - before; n > reported+unknown {
			t.Errorf("%d clicks arrived, but %d were reported and %d are unknown", n, reported, unknown)
		}
		t.Logf("%d of 30 clicks are unknown", unknown)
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

// The document leaves by itself just before the event.
func TestDocumentLeavesBeforeTheEvent(t *testing.T) {
	inEachPlace(t, func(t *testing.T, srv *testserver.Server, site string) {
		srv.Handle("/first.html", testserver.Route{Body: "<button>b</button>"})
		srv.Handle("/next.html", testserver.Route{Body: "<button>b</button>"})
		p, in, frame := framedAt(t, srv, site, "/first.html")
		p.hooks.beforeInput = func() {
			p.hooks.beforeInput = nil
			replaceDocument(t, frame())
		}
		failsWith(t, in.Locator("button").DispatchEvent(testContext(t), "click", nil), ErrNotApplied, "another document came before the event")
	})
}

// An event that removes its own iframe has done its work.
func TestEventThatRemovesItsFrame(t *testing.T) {
	p := openPage(t)
	fresh(t, p, `<iframe srcdoc="<button onclick='frameElement.remove()'>b</button>"></iframe>`)
	do(t, p.FrameLocator("iframe").Locator("button").DispatchEvent(testContext(t), "click", nil))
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
