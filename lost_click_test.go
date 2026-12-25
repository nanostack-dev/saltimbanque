package saltimbanque

import (
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// The server renders a link, React takes it over later, and its first render
// differs from the HTML, so React replaces the link. A press before that makes
// React do all of it at once, in the middle of the gesture: the pressed node is
// gone and the browser sends no click. github.com does this.
const reactPage = `<!doctype html><div id=root><main><!--$--><p><a href="/title.html">docs</a><button>like</button></p><!--/$--></main></div>
<script>
	// React schedules its work with setImmediate if there is one. Let the first
	// piece run, which leaves the content of Suspense for later, and hold the rest.
	// React keeps this function, so it must change its mind by itself.
	const held = []; let pass = 1;
	window.setImmediate = f => { if (pass-- > 0) setTimeout(f, 0); else held.push(f); };
	window.release = () => { pass = Infinity; for (const f of held.splice(0)) f(); };
</script>
<script src=/react18/react.production.min.js></script><script src=/react18/react-dom.production.min.js></script>
<script>
	const e = React.createElement;
	const Row = () => e('p', null, e('a', {href: '/title.html'}, e('span', null, 'docs')), e('button', {onClick: () => window.likes = (window.likes || 0) + 1}, 'like'));
	ReactDOM.hydrateRoot(document.getElementById('root'), e('main', null, e(React.Suspense, null, e(Row))), {onRecoverableError() {}});
	setTimeout(release, HOLD);
</script>`

func TestReactTakesOverBeforeTheClick(t *testing.T) {
	srv := startServer(t)
	for _, hold := range []string{"600", "1200"} {
		srv.Handle("/react.html", testserver.Route{Body: strings.ReplaceAll(reactPage, "HOLD", hold)})
		p := openPage(t, Timeouts(8*time.Second, 5*time.Second))
		openAt(t, p, srv.Prefix+"/react.html")
		do(t, p.GetByRole("button", Name("like")).Click(testContext(t)))
		equal(t, "clicks after "+hold, script[int](t, p, "window.likes || 0"), 1)
		openAt(t, p, srv.Prefix+"/react.html")
		do(t, p.GetByRole("link", Name("docs")).Click(testContext(t)))
		equal(t, "address after "+hold, p.URL(), srv.Prefix+"/title.html")
	}
}

// A page that replaces the element on pointerdown gets no click. That is not an
// error, but the step that fails because of it must say so.
func TestLostClickIsNoted(t *testing.T) {
	p := openPage(t, Timeouts(3*time.Second, 300*time.Millisecond))
	content(t, p, `<div id=d><button>save</button></div><script>
		d.addEventListener('pointerdown', () => { d.innerHTML = '<button>save</button>'; }, { once: true });
		d.addEventListener('click', e => { if (e.target !== d) d.append('saved'); });</script>`)
	saved := Expect(p.GetByText("saved"))
	do(t, p.GetByRole("button").Click(testContext(t)))
	err := saved.ToBeVisible(within(t, time.Second))
	if err == nil || !strings.Contains(err.Error(), `note: the last click pressed getByRole("button"), but the page replaced or removed the element`) {
		t.Errorf("got %v", err)
	}
	do(t, p.GetByRole("button").Click(testContext(t)))
	do(t, saved.ToBeVisible(testContext(t)))
	if err := Expect(p.GetByText("never")).ToBeVisible(within(t, time.Second)); err == nil || strings.Contains(err.Error(), "note:") {
		t.Errorf("after a complete click: %v", err)
	}
}

// Suggestions that close when their input loses the focus, before the click. No user can
// choose one either, so it is a fault of the page, and the note leads to it.
func TestSuggestionsThatCloseOnBlur(t *testing.T) {
	p := openPage(t)
	content(t, p, `<input id=i onfocus="menu.hidden=false" onblur="menu.hidden=true"><div id=menu hidden><div onclick="i.value='Paris'">Paris</div></div>`)
	do(t, p.Locator("#i").Click(testContext(t)))
	do(t, p.GetByText("Paris").Click(testContext(t)))
	err := Expect(p.Locator("#i")).ToHaveValue(within(t, 300*time.Millisecond), "Paris")
	errorHas(t, err, `note: the last click pressed getByText("Paris"), but the page hid or covered the element before the button was released`)
}

func TestButtonThatIsDisabledByThePress(t *testing.T) {
	p := openPage(t)
	content(t, p, `<input id=i onblur="b.disabled = true"><button id=b onclick="this.textContent = 'sent'">send</button>`)
	do(t, p.Locator("#i").Click(testContext(t)))
	do(t, p.Locator("#b").Click(testContext(t)))
	err := Expect(p.Locator("#b")).ToHaveText(within(t, 300*time.Millisecond), "sent")
	errorHas(t, err, `but the page disabled the element before the button was released`)
}

// The element moves at a random moment while the button is down.
func TestElementMovesWhileThePressIsDown(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	srv := startServer(t)
	srv.Handle("/moves.html", testserver.Route{Body: `<!doctype html><body style="margin:0"><div id=pad></div><button id=b>b</button><script>
		window.n = 0; b.onclick = () => n++; let i = 0;
		b.onmousedown = () => setTimeout(() => { pad.style.height = (++i % 4) * 40 + 'px' }, Math.random() * 4);</script>`})
	srv.Handle("/outer.html", testserver.Route{Body: `<!doctype html><body style="margin:0"><iframe id=f style="margin:30px;border:5px solid;width:300px;height:300px"></iframe>`})
	p := isolatedPage(t)
	for _, c := range []struct{ name, frame string }{{"page", ""}, {"iframe", srv.Prefix}, {"iframe in its own process", srv.Cross}} {
		var f Finder = p
		if c.frame == "" {
			openAt(t, p, srv.Prefix+"/moves.html")
		} else {
			openAt(t, p, srv.Prefix+"/outer.html")
			script[any](t, p, "u => { document.getElementById('f').src = u }", c.frame+"/moves.html")
			f = p.FrameLocator("#f")
		}
		b := f.Locator("#b")
		const clicks = 30
		for range clicks {
			do(t, b.Click(testContext(t)))
		}
		var n int
		do(t, b.Evaluate(testContext(t), "() => window.n", &n))
		equal(t, c.name, n, clicks)
	}
}
