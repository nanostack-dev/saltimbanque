package steps_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
	"github.com/nanostack-dev/saltimbanque/steps"
)

// apiPage asks /api/save when the button is clicked and shows the answer.
const apiPage = `<button onclick="save()">Save</button><p role=status></p><script>
	const show = text => { document.querySelector('p').textContent = text };
	async function save() {
		show('Sending');
		try {
			const answer = await fetch('/api/save?n=1', {method: 'POST', body: 'x'});
			show(answer.status + ' ' + await answer.text());
		} catch { show('No network') }
	}
</script><script src=/app.js></script><iframe src=/frame></iframe>`

func serveAPI(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/"):
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, "real")
		case r.URL.Path == "/app.js":
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = io.WriteString(w, "document.title = 'real script'")
		case r.URL.Path == "/frame":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<h1>Real frame</h1>")
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<!doctype html>"+apiPage)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestMocksInAPage(t *testing.T) {
	browser, err := testserver.Launch(func() (*saltimbanque.Browser, error) { return saltimbanque.Launch(t.Context()) })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = browser.Close() }()
	base := serveAPI(t)
	const click = "  - click: button \"Save\"\n"
	expect := func(text string) string { return "  - expect: status\n    text: " + text + "\n" }

	t.Run("answers", func(t *testing.T) {
		res, err := play(t, browser, base, "", "  - goto: /\n"+
			"  - mock: {url: '**/api/save**', json: {ok: true}, status: 201}\n"+click+expect(`'201 {"ok": true}'`)+
			"  - mock: {url: '**/api/save**', abort: true, times: 1}\n"+click+expect("No network")+
			click+expect(`'201 {"ok": true}'`)+
			"  - mock: {url: '/api/save?n=*', delay: 300ms, times: 1}\n"+click+expect("Sending")+expect("202 real")+
			click+expect(`'201 {"ok": true}'`))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range res.Steps {
			if len(s.Warnings) > 0 {
				t.Errorf("%s: %q", s.Target, s.Warnings)
			}
		}
	})
	t.Run("data only", func(t *testing.T) {
		script, err := steps.Parse([]byte("base_url: " + base + "\nmocks: [{url: '**', body: mocked}]\nsteps:\n  - goto: /\n" +
			"  - expect: page\n    title: real script\n  - expect: heading \"Real frame\"\n    frame: {css: iframe}\n" + click + expect("200 mocked")))
		if err != nil {
			t.Fatal(err)
		}
		page, err := browser.NewPage(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = page.Close() }()
		res, err := steps.Run(t.Context(), page, script, steps.Options{})
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf(`the mock "**" has data, so it does not answer this document, which went to the server: %s/`, base)
		if got := res.Steps[0].Warnings; len(got) != 1 || got[0] != want {
			t.Errorf("got %q", got)
		}
		// The run is over, and so are its mocks.
		answer, err := page.WaitForResponse(t.Context(), "**/api/save?n=1", func(ctx context.Context) error {
			return page.GetByRole("button").Click(ctx)
		})
		if err != nil {
			t.Fatal(err)
		}
		if answer.Status() != http.StatusAccepted {
			t.Errorf("status %d after the run", answer.Status())
		}
	})
	// A program can have a route of its own, which no mock may go around.
	t.Run("a delay before a route of the program", func(t *testing.T) {
		script, err := steps.Parse([]byte("base_url: " + base + "\nmocks:\n  - {url: '**/api/**', body: mocked}\n  - {url: '**/api/**', delay: 10ms}\nsteps:\n  - goto: /\n" +
			click + expect("200 from the program")))
		if err != nil {
			t.Fatal(err)
		}
		page, err := browser.NewPage(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = page.Close() }()
		if _, err := page.Context().Route(t.Context(), "**/api/**", func(ctx context.Context, r *saltimbanque.Route) error {
			return r.Fulfill(ctx, saltimbanque.Reply{Body: []byte("from the program")})
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := steps.Run(t.Context(), page, script, steps.Options{}); err != nil {
			t.Error(err)
		}
	})
	t.Run("responds", func(t *testing.T) {
		_, err := play(t, browser, base, "", "  - goto: /\n    responds: {url: /frame, status: 200}\n"+
			click+"    responds: {url: '**/api/save?*', method: POST, status: 202}\n"+expect("202 real"))
		if err != nil {
			t.Fatal(err)
		}
		started := time.Now()
		res, err := play(t, browser, base, "", "  - goto: /\n"+click+"    responds: {url: '**/api/**', status: 200}\n    timeout_ms: 500\n")
		if want := fmt.Sprintf("POST %s/api/save?n=1 got status 202, expected 200; gave up after 500ms, the timeout_ms of this step", base); err == nil || res.Steps[1].Error != want {
			t.Errorf("got  %s\nwant %s", res.Steps[1].Error, want)
		}
		if time.Since(started) > 10*time.Second {
			t.Error("too slow")
		}
	})
}

// A web font is on its way when the mock starts, and a screenshot waits for it. The mock is
// for another address.
func TestMockRightAfterAClickThatLoads(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a.woff2" {
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<!doctype html><style>
			@font-face { font-family: M; font-display: swap; src: url(/a.woff2) format("woff2") }
			.m { font-family: M }
		</style><button onclick="document.querySelector('div').innerHTML = '<p class=m>Preview</p>'">Choose</button><div></div>`)
	}))
	t.Cleanup(server.Close)
	browser := launch(t)
	for i := range 12 {
		_, err := play(t, browser, server.URL, "", `  - goto: /
  - click: button "Choose"
  - mock: {url: "**/api", method: POST, abort: true, times: 1}
  - expect: {text: Preview}
  - screenshot: one
    timeout_ms: 5000
`)
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
}

// An answer to an earlier request is not the one that a click causes.
func TestRespondsIgnoresEarlierRequests(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path != "/api" {
			_, _ = io.WriteString(w, `<!doctype html><button onclick="fetch('/release')">Go</button><script>fetch('/api')</script>`)
			if r.URL.Path == "/release" {
				close(release)
			}
			return
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	browser, err := testserver.Launch(func() (*saltimbanque.Browser, error) { return saltimbanque.Launch(t.Context()) })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = browser.Close() }()
	res, err := play(t, browser, server.URL, "", "  - goto: /\n  - click: button\n    responds: {url: '**/api'}\n    timeout_ms: 700\n")
	if err == nil || !strings.HasPrefix(res.Steps[1].Error, "no answer came for **/api") {
		t.Errorf("got %v", err)
	}
}
