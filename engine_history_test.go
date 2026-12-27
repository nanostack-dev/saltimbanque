package saltimbanque

import (
	"context"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// kept lets a browser keep the page in its back-forward cache.
var kept = map[string]string{"Content-Type": "text/html", "Cache-Control": "max-age=60"}

// A browser that somebody else has started keeps the pages that it leaves, and shows them again
// without a new document. Its iframes, in the same process or another, must be there too.
func TestBackToAPageOfTheCache(t *testing.T) {
	testserver.FullBrowser(t) // the headless shell has no such cache
	s := startServer(t)
	s.Handle("/in.html", testserver.Route{Header: kept, Body: `<button onclick="this.textContent = 'clicked'">inside</button>`})
	s.Handle("/first.html", testserver.Route{Header: kept, Body: `<title>first</title><button onclick="document.title = 'clicked'">go</button>
		<iframe name=near src="/in.html"></iframe><iframe name=far src="` + s.Cross + `/in.html"></iframe>
		<script>addEventListener('pageshow', e => window.fromCache = e.persisted)</script>`})
	s.Handle("/second.html", testserver.Route{Header: kept, Body: `<title>second</title><iframe name=other src="` + s.Cross + `/in.html"></iframe>`})
	b := launchBrowser(t, WithChromium(ChromiumOptions{Channel: "chromium", DropArgs: []string{"--disable-back-forward-cache"}, Args: []string{"--site-per-process"}}))
	for name, second := range map[string]string{"same site": s.Prefix, "other site": s.Cross} {
		t.Run(name, func(t *testing.T) {
			p := pageOf(t, b)
			ctx := testContext(t)
			openAt(t, p, s.Prefix+"/first.html")
			script[any](t, p, "window.mark = 1")
			openAt(t, p, second+"/second.html")
			for range 3 {
				_, err := p.GoBack(ctx)
				do(t, err)
				equal(t, "URL", p.URL(), s.Prefix+"/first.html")
				equal(t, "from the cache", script[bool](t, p, "window.fromCache && window.mark === 1"), true)
				script[any](t, p, "document.title = 'first'")
				do(t, p.GetByRole("button").Click(ctx))
				equal(t, "title", script[string](t, p, "document.title"), "clicked")
				for _, frame := range []string{"near", "far"} {
					button := p.FrameLocator("iframe[name=" + frame + "]").GetByRole("button")
					do(t, button.Evaluate(ctx, "e => e.textContent = 'inside'", nil))
					do(t, button.Click(ctx))
					do(t, Expect(button).ToHaveText(ctx, "clicked"))
				}
				equal(t, "frames", len(p.Frames()), 3)
				_, err = p.GoForward(ctx)
				do(t, err)
				equal(t, "URL", p.URL(), second+"/second.html")
				do(t, p.FrameLocator("iframe").GetByRole("button").Click(ctx))
				equal(t, "frames", len(p.Frames()), 2)
			}
		})
	}
}

// A link in an iframe makes an entry of the history too, and the page around it stays.
func TestBackInAnIframe(t *testing.T) {
	s := startServer(t)
	s.Handle("/one.html", testserver.Route{Header: htmlHeader, Body: `<h1>one</h1><a href="/two.html">next</a><a href="#part">part</a>`})
	s.Handle("/two.html", testserver.Route{Header: htmlHeader, Body: "<h1>two</h1>"})
	for name, origin := range map[string]string{"same site": s.Prefix, "other site": s.Cross} {
		t.Run(name, func(t *testing.T) {
			p := openPage(t)
			ctx := testContext(t)
			s.Handle("/outer.html", testserver.Route{Header: htmlHeader, Body: `<iframe src="` + origin + `/one.html"></iframe>`})
			openAt(t, p, s.Prefix+"/outer.html")
			script[any](t, p, "window.mark = 1")
			in := p.FrameLocator("iframe")
			title := in.GetByRole("heading")
			do(t, in.GetByText("part").Click(ctx))
			do(t, in.GetByText("next").Click(ctx))
			do(t, Expect(title).ToHaveText(ctx, "two"))
			back := func(name string, move func(context.Context, ...GotoOption) (*Response, error), want string) {
				t.Helper()
				began := time.Now()
				_, err := move(ctx)
				do(t, err)
				if took := time.Since(began); took > 3*time.Second {
					t.Errorf("%s took %s", name, took)
				}
				var text string
				do(t, title.Evaluate(ctx, "e => e.textContent", &text))
				equal(t, name, text, want)
			}
			back("back", p.GoBack, "one")
			back("back in one document", p.GoBack, "one")
			back("forward in one document", p.GoForward, "one")
			back("forward", p.GoForward, "two")
			equal(t, "the page around it", script[int](t, p, "window.mark"), 1)
		})
	}
}

// The page is on its way to a server that does not answer when somebody goes back.
func TestBackWhileThePageLeaves(t *testing.T) {
	s := startServer(t)
	s.Handle("/slow.html", testserver.Route{Header: htmlHeader, Body: "slow", Delay: 10 * time.Second})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/title.html")
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, "setTimeout(() => { location.href = '/slow.html' }), 0")
	do(t, p.mainFrame().await(testContext(t), func() bool { return p.main.pending != nil }))
	_, err := p.GoBack(testContext(t))
	do(t, err)
	equal(t, "URL", p.URL(), s.Prefix+"/title.html")
}

// The page that changes its own address while it leaves has not arrived anywhere.
func TestBackWhileThePageChangesItsAddress(t *testing.T) {
	s := startServer(t)
	s.Handle("/busy.html", testserver.Route{Header: htmlHeader, Body: `<script>
		addEventListener('beforeunload', () => history.replaceState(0, '', '?leaves'));
	</script>`})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/title.html")
	openAt(t, p, s.Prefix+"/busy.html")
	_, err := p.GoBack(testContext(t))
	do(t, err)
	equal(t, "URL", p.URL(), s.Prefix+"/title.html")
}
