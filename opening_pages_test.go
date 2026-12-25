package saltimbanque

import (
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func TestOpeningPages(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	for range 5 {
		before := len(p.Context().Pages())
		script[any](t, p, "window.open('/title.html'), 0")
		// Asked in this order, a page is never missing from both lists.
		opening := p.Context().OpeningPages()
		if n := len(opening) + len(p.Context().Pages()); n < before+1 {
			t.Fatalf("%d pages, want %d", n, before+1)
		}
		eventually(t, "ready", func() bool { return len(p.Context().OpeningPages()) == 0 })
		equal(t, "pages", len(p.Context().Pages()), before+1)
	}
}

// A dialog that nobody listens to is dismissed, also while a function of OnPage or OnPopup
// uses the page.
func TestDialogInAFunctionOfAPopup(t *testing.T) {
	const opens = "() => { window.open('about:blank').document.write('<button onclick=\"this.textContent = confirm(1)\">b</button>') }"
	for _, name := range []string{"OnPopup", "OnPage"} {
		p := openPage(t)
		text := make(chan string, 1)
		meet := func(popup *Page) {
			b := popup.Locator("button")
			if err := b.Click(within(t, 5*time.Second)); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			got, err := b.TextContent(testContext(t))
			if err != nil {
				t.Error(err)
			}
			text <- got
		}
		if name == "OnPopup" {
			p.OnPopup(meet)
		} else {
			p.Context().OnPage(meet)
		}
		script[any](t, p, opens)
		equal(t, name, <-text, "false")
	}
}

// The opener shows a dialog in the new window at once. The page cannot get ready before the
// answer, so nobody can meet it first.
func TestDialogBeforeThePopupIsReady(t *testing.T) {
	s := startServer(t)
	for _, listen := range []func(*Page){
		func(p *Page) { p.OnPopup(func(*Page) {}) },
		func(p *Page) { p.Context().OnPage(func(*Page) {}) },
	} {
		p := openPage(t)
		openAt(t, p, s.Prefix+"/empty.html")
		listen(p)
		do(t, p.Evaluate(within(t, 3*time.Second), "() => { window.open('/title.html').alert(1) }", nil))
	}
	// A function that wants the dialogs of the page itself still gets the first one.
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	s.Handle("/welcome.html", testserver.Route{Body: `<script>alert('welcome')</script>`})
	heard := make(chan string, 1)
	p.OnPopup(func(popup *Page) {
		popup.OnDialog(func(d *Dialog) error { heard <- d.Message(); return d.Accept() })
	})
	for range 20 {
		script[any](t, p, "() => { window.open('/welcome.html') }")
		select {
		case text := <-heard:
			equal(t, "dialog", text, "welcome")
		case <-time.After(3 * time.Second):
			t.Fatal("nobody heard the dialog")
		}
	}
}
