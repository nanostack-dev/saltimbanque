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
	p := openPage(t)
	defer p.OnDialog(func(*Dialog) error { time.Sleep(60 * time.Millisecond); return nil }).Stop()
	for at := 1; ; at++ {
		fresh(t, p, `<div id=a>a</div><div id=b>b</div><script>window.log = [];
			for (const type of ['mousedown', 'mouseup']) document.addEventListener(type, e => log.push(type + ' ' + e.target.id), true)</script>`)
		n := 0
		p.hooks.beforeInput = func() {
			if n++; n == at {
				seq := p.dialogSeq
				script[any](t, p, "() => { setTimeout(alert, 0) }")
				eventually(t, "the dialog", func() bool { p.browser.mu.Lock(); defer p.browser.mu.Unlock(); return p.dialogSeq != seq })
			}
		}
		err := p.Locator("#a").DragTo(testContext(t), p.Locator("#b"))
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
	inEachPlace(t, func(t *testing.T, srv *testserver.Server, site string) {
		srv.Handle("/drag.html", testserver.Route{Body: toldPage + `<div id=a>a</div><div id=b onmouseup="tell('dropped')">b</div>`})
		srv.Handle("/next.html", testserver.Route{Body: toldPage + `<div id=a>a</div><div id=b onmouseup="tell('dropped')">b</div>`})
		for _, at := range []int{6, 12} { // on the way, and just before the release
			p, in, frame := framedAt(t, srv, site, "/drag.html")
			n := 0
			p.hooks.beforeInput = func() {
				if n++; n == at {
					replaceDocument(t, frame())
				}
			}
			failsWith(t, in.Locator("#a").DragTo(testContext(t), in.Locator("#b")), ErrNotApplied, "another document came during the drag")
		}
	})
}
