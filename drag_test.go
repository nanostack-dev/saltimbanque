package saltimbanque

import (
	"fmt"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// The browser drops the input of a page with an open dialog. Whatever it drops, the page
// sees one whole drag.
func TestDialogsDuringADrag(t *testing.T) {
	for name, drag := range drags {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testDialogsDuringADrag(t, drag)
		})
	}
}

// drags are the two ways to drag #a, which is 40 px high, onto #b under it.
var drags = map[string]func(t *testing.T, in Finder) error{
	"DragTo": func(t *testing.T, in Finder) error {
		return in.Locator("#a").DragTo(testContext(t), in.Locator("#b"))
	},
	"DragBy": func(t *testing.T, in Finder) error { return in.Locator("#a").DragBy(testContext(t), 0, 40) },
}

func testDialogsDuringADrag(t *testing.T, drag func(*testing.T, Finder) error) {
	p := openPage(t)
	defer p.OnDialog(func(*Dialog) error { time.Sleep(60 * time.Millisecond); return nil }).Stop()
	for at := 1; ; at++ {
		fresh(t, p, `<style>div { height: 40px }</style><div id=a>a</div><div id=b>b</div><script>window.log = [];
			for (const type of ['mousedown', 'mouseup']) document.addEventListener(type, e => log.push(type + ' ' + e.target.id), true)</script>`)
		n := 0
		p.hooks.beforeInput = func() {
			if n++; n == at {
				seq := p.dialogSeq
				script[any](t, p, "() => { setTimeout(alert, 0) }")
				eventually(t, "the dialog", func() bool { p.browser.mu.Lock(); defer p.browser.mu.Unlock(); return p.dialogSeq != seq })
			}
		}
		err := drag(t, p)
		p.hooks.beforeInput = nil
		if err != nil {
			t.Errorf("input %d: %v", at, err)
		}
		equal(t, fmt.Sprint("a dialog before input ", at), script[string](t, p, "log.join()"), "mousedown a,mouseup b")
		if n < at {
			return
		}
	}
}

// The document leaves by itself before the drop.
func TestDocumentLeavesBeforeTheDrop(t *testing.T) {
	for name, drag := range drags {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testDocumentLeavesBeforeTheDrop(t, drag)
		})
	}
}

func testDocumentLeavesBeforeTheDrop(t *testing.T, drag func(*testing.T, Finder) error) {
	const page = toldPage + `<style>div { height: 40px }</style><div id=a>a</div><div id=b onmouseup="tell('dropped')">b</div>`
	inEachPlace(t, func(t *testing.T, srv *testserver.Server, site string) {
		srv.Handle("/drag.html", testserver.Route{Body: page})
		srv.Handle("/next.html", testserver.Route{Body: page})
		for _, at := range []int{6, 10, 11} { // on the way, before the release, and when it is on its way
			p, in, frame := framedAt(t, srv, site, "/drag.html")
			n := 0
			p.hooks.beforeInput = func() {
				if n++; n == at {
					replaceDocument(t, frame())
				}
			}
			failsWith(t, drag(t, in), ErrNotApplied, "another document came during the drag")
			if n < 10 {
				t.Errorf("only %d inputs", n)
			}
		}
	})
}

// A navigation that comes to nothing leaves the document, and what is dragged in it.
func TestNavigationThatFailsDuringADrag(t *testing.T) {
	for name, drag := range drags {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := startServer(t)
			srv.Handle("/nothing", testserver.Route{Status: 204, Delay: 400 * time.Millisecond})
			p := isolatedPage(t, HydrationGrace(0), Timeouts(5*time.Second, 5*time.Second))
			openAt(t, p, srv.Prefix+"/empty.html")
			for _, at := range []int{6, 10} {
				do(t, p.SetContent(testContext(t), `<style>div { height: 40px }</style><div id=a>a</div><div id=b>b</div><script>window.log = [];
					for (const type of ['mousedown', 'mouseup']) document.addEventListener(type, e => log.push(type + ' ' + e.target.id), true)</script>`))
				n := 0
				p.hooks.beforeInput = func() {
					if n++; n == at {
						script[any](t, p, "() => { setTimeout(() => location.href = '/nothing') }")
						eventually(t, "the navigation", p.navigating)
					}
				}
				do(t, drag(t, p))
				equal(t, fmt.Sprint("a navigation at input ", at), script[string](t, p, "log.join()"), "mousedown a,mouseup b")
			}
		})
	}
}
