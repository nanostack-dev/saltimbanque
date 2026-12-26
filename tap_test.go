package saltimbanque

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// The click of a tap comes from the browser after the touch. When Tap returns, the page has
// got it, once, also on a page that keeps moving things. A touch waits for the next picture,
// which can take 150 ms, so this page moves less often than that of TestManyClicks.
func TestManyTaps(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	t.Parallel()
	srv := startServer(t)
	srv.Handle("/moves.html", testserver.Route{Body: `<!doctype html><body style="margin:0"><div id=pad></div><button id=b>b</button><script>
		window.n = 0; b.onclick = () => n++; let i = 0;
		setInterval(() => { pad.style.height = (++i % 7) * 9 + 'px' }, 250);
		b.onpointerdown = () => setTimeout(() => { b.style.marginTop = (++i % 4) * 40 + 'px' }, Math.random() * 4)</script>`})
	srv.Handle("/outer.html", testserver.Route{Body: `<!doctype html><body style="margin:0"><iframe id=f style="margin:30px;border:5px solid;width:300px;height:300px" src="` + srv.Cross + `/moves.html"></iframe>`})
	for _, path := range []string{"/moves.html", "/outer.html"} {
		p := isolatedPage(t, Touch())
		openAt(t, p, srv.Prefix+path)
		b := p.Locator("#b")
		if path == "/outer.html" {
			b = p.FrameLocator("#f").Locator("#b")
		}
		for i := range 40 {
			do(t, b.Tap(testContext(t)))
			var n int
			do(t, b.Evaluate(testContext(t), "() => window.n", &n))
			if n != i+1 {
				t.Fatalf("%s: %d clicks after %d taps", path, n, i+1)
			}
		}
	}
}

func TestDialogsDuringTaps(t *testing.T) {
	p := isolatedPage(t, Touch())
	const page = `<button id=b>b</button><script>window.log = []; for (const type of ['pointerdown', 'touchend', 'click']) b.addEventListener(type, () => log.push(type))</script>`
	for _, on := range []string{"pointerdown", "touchstart", "touchend", "mousedown", "click"} {
		fresh(t, p, page+`<script>b.addEventListener('`+on+`', () => alert(1), { once: true })</script>`)
		do(t, p.Locator("#b").Tap(testContext(t)))
		equal(t, on, script[string](t, p, "log.join()"), "pointerdown,touchend,click")
	}
	t.Run("an open dialog takes the touch", func(t *testing.T) {
		defer p.OnDialog(func(*Dialog) error { time.Sleep(100 * time.Millisecond); return nil }).Stop()
		fresh(t, p, page)
		p.hooks.beforePress = func() {
			p.hooks.beforePress = nil
			seq := p.dialogSeq
			script[any](t, p, "() => { setTimeout(alert, 0) }")
			eventually(t, "the dialog", func() bool { p.browser.mu.Lock(); defer p.browser.mu.Unlock(); return p.dialogSeq != seq })
		}
		do(t, p.Locator("#b").Tap(testContext(t)))
		equal(t, "events", script[string](t, p, "log.join()"), "pointerdown,touchend,click")
	})
}

// A tap that leads to no click is no error, but the step that fails because of it says so. A
// page that cancels the touch wants no click.
func TestTapWithoutAClick(t *testing.T) {
	p := isolatedPage(t, Touch())
	missing := func() error { return Expect(p.GetByText("saved")).ToBeVisible(within(t, 200*time.Millisecond)) }
	fresh(t, p, `<button onclick="document.body.append('saved')">save</button><script>
		addEventListener('touchend', () => document.querySelector('button').remove())</script>`)
	do(t, p.GetByRole("button").Tap(testContext(t)))
	errorHas(t, missing(), `note: the last tap touched getByRole("button"), but the page replaced or removed the element before the browser sent the click`)

	fresh(t, p, `<button>save</button><script>addEventListener('touchstart', e => e.preventDefault(), { passive: false })</script>`)
	began := time.Now()
	do(t, p.GetByRole("button").Tap(testContext(t)))
	if d := time.Since(began); d > 5*time.Second {
		t.Errorf("a tap without a click took %v", d)
	}
	if err := missing(); err == nil || strings.Contains(err.Error(), "note:") {
		t.Errorf("after a touch that the page cancelled: %v", err)
	}

	// The guard sees nothing of what an iframe gets after the touch.
	fresh(t, p, `<button style="position:absolute;left:0;top:0;width:90px;height:40px">save</button><script>
		document.querySelector('button').addEventListener('touchend', e => { e.target.outerHTML = '<iframe style="position:absolute;left:0;top:0"></iframe>' })</script>`)
	do(t, p.GetByRole("button").Tap(testContext(t)))
}

func TestTapNeedsATouchScreen(t *testing.T) {
	p := openPage(t)
	fresh(t, p, `<button>b</button>`)
	for name, tap := range map[string]func(context.Context) error{
		"element": func(ctx context.Context) error { return p.Locator("button").Tap(ctx) },
		"point":   func(ctx context.Context) error { return p.Touchscreen().Tap(ctx, 1, 1) },
	} {
		t.Log(name)
		failsWith(t, tap(testContext(t)), ErrInvalid, "the page has no touch screen: open its context with Touch, or with the Device of a phone")
	}
}

// A tap is an act of the user, as a click is: it may open windows, files and downloads.
func TestWhatATapOpens(t *testing.T) {
	srv := startServer(t)
	srv.Handle("/file", testserver.Route{Header: map[string]string{"Content-Disposition": "attachment; filename=a.txt"}, Body: "content"})
	srv.Handle("/start", testserver.Route{Header: htmlHeader, Body: `<a href=/empty.html target=_blank>open</a> <a href=/file>get</a> <input type=file>
		<button onclick="window.open('/title.html')">window</button>`})
	p := isolatedPage(t, Device("Pixel 7"))
	openAt(t, p, srv.Prefix+"/start")
	tapOn := func(l *Locator) func(context.Context) error {
		return func(ctx context.Context) error { return l.Tap(ctx) }
	}
	popup, err := p.Popup(testContext(t), tapOn(p.GetByText("open")))
	do(t, err)
	equal(t, "address of the link", popup.URL(), srv.Prefix+"/empty.html")
	_, err = p.Popup(testContext(t), tapOn(p.GetByText("window")))
	do(t, err)
	d, err := p.Download(testContext(t), tapOn(p.GetByText("get")))
	do(t, err)
	equal(t, "file", d.SuggestedName(), "a.txt")
	c, err := p.FileChooser(testContext(t), tapOn(p.Locator("input")))
	do(t, err)
	do(t, c.SetFiles(testContext(t), File{Name: "b.txt", Body: strings.NewReader("b")}))
}
