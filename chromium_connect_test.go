package saltimbanque

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
	"github.com/nanostack-dev/saltimbanque/internal/websocket"
)

func connectChromiumTo(t *testing.T, endpoint string, o ChromiumConnect, opts ...ConnectOption) (*Browser, *BrowserContext) {
	t.Helper()
	b, err := ConnectChromium(testContext(t), endpoint, o, opts...)
	do(t, err)
	t.Cleanup(func() { do(t, b.Close()) })
	equal(t, "contexts", len(b.Contexts()), 1)
	return b, b.Contexts()[0]
}

// addresses lists those of the pages, which come in no order.
func addresses(c *BrowserContext) string {
	var list []string
	for _, p := range c.Pages() {
		list = append(list, p.URL())
	}
	slices.Sort(list)
	return strings.Join(list, " ")
}

func pageAt(t *testing.T, c *BrowserContext, url string) *Page {
	t.Helper()
	for _, p := range c.Pages() {
		if p.URL() == url {
			return p
		}
	}
	t.Fatalf("no page has the address %s", url)
	return nil
}

func TestConnectChromium(t *testing.T) {
	at, srv, ctx := testserver.Debugged(t), startServer(t), testContext(t)
	srv.Handle("/one", testserver.Route{Header: map[string]string{"Content-Type": "text/html"}, Body: "<title>one</title><button onclick='document.title += 1'>x</button>"})
	b, c := connectChromiumTo(t, at, ChromiumConnect{})
	first := addresses(c)
	p, err := c.NewPage(ctx)
	do(t, err)
	_, err = p.Goto(ctx, srv.Prefix+"/one")
	do(t, err)
	other, err := b.NewContext(ctx)
	do(t, err)
	_, err = other.NewPage(ctx)
	do(t, err)
	do(t, b.Close())

	// The page is still there, and the context that we made is not.
	b, c = connectChromiumTo(t, at+"/", ChromiumConnect{})
	equal(t, "pages", addresses(c), strings.TrimSpace(first+" "+srv.Prefix+"/one"))
	p = pageAt(t, c, srv.Prefix+"/one")
	do(t, p.Locator("button").Click(ctx))
	equal(t, "title", script[string](t, p, "document.title"), "one1")
	raw, err := b.Chromium().NewSession(ctx)
	do(t, err)
	var known struct {
		IDs []string `json:"browserContextIds"`
	}
	do(t, raw.Send(ctx, "Target.getBrowserContexts", nil, &known))
	equal(t, "contexts of others", len(known.IDs), 0)

	// Two at a time.
	_, same := connectChromiumTo(t, at, ChromiumConnect{})
	equal(t, "pages", addresses(same), addresses(c))
	do(t, pageAt(t, same, srv.Prefix+"/one").Locator("button").Click(ctx))
	equal(t, "title", script[string](t, p, "document.title"), "one11")

	do(t, c.GrantPermissions(ctx, []string{"clipboard-read"})) // this one has no window

	do(t, c.Close()) // which ends the connection
	<-b.Done()
}

func TestConnectChromiumPagesThatDoNotAnswer(t *testing.T) {
	t.Parallel()
	at, srv, ctx := testserver.Debugged(t, "--site-per-process"), startServer(t), testContext(t)
	b, c := connectChromiumTo(t, at, ChromiumConnect{})
	before := len(c.Pages())
	gone, err := c.NewPage(ctx)
	do(t, err)
	_, _ = gone.Goto(ctx, "chrome://crash")
	busy, err := c.NewPage(ctx)
	do(t, err)
	_, err = busy.Goto(ctx, srv.Cross+"/empty.html")
	do(t, err)
	do(t, busy.Evaluate(ctx, "() => { setTimeout(() => { const end = Date.now() + 8000; while (Date.now() < end); }, 0) }", nil))
	time.Sleep(200 * time.Millisecond) // it is busy now
	do(t, b.Close())

	began := time.Now()
	_, c = connectChromiumTo(t, at, ChromiumConnect{})
	if took := time.Since(began); took < pageLimit || took > pageLimit+2*time.Second {
		t.Errorf("connected after %v", took)
	}
	equal(t, "pages", len(c.Pages()), before)
	late, err := Next(ctx, c.OnPage, func(context.Context) error { return nil }, nil)
	do(t, err)
	equal(t, "the page that comes later", late.URL(), srv.Cross+"/empty.html")
	equal(t, "answer", script[int](t, late, "1 + 1"), 2)
}

func TestConnectChromiumDownloads(t *testing.T) {
	at, srv, ctx := testserver.Debugged(t), startServer(t), testContext(t)
	// The second download was missed once on GitHub, and never in 500 tries elsewhere.
	var log syncBuffer
	t.Cleanup(func() {
		if text := log.String(); t.Failed() {
			t.Logf("the end of the protocol log:\n%s", text[max(0, len(text)-20_000):])
		}
	})
	srv.Handle("/file", testserver.Route{Header: map[string]string{"Content-Disposition": "attachment; filename=a.txt"}, Body: "hello"})
	open := func(o ChromiumConnect) *Page {
		_, c := connectChromiumTo(t, at, o, Logger(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))))
		p, err := c.NewPage(ctx)
		do(t, err)
		content(t, p, "<a href='"+srv.Prefix+"/file'>get</a><input type=file>")
		return p
	}
	get := func(p *Page) (*Download, error) {
		return p.Download(ctx, func(ctx context.Context) error { return p.Locator("a").Click(ctx) })
	}
	file := filepath.Join(t.TempDir(), "a.txt")
	do(t, os.WriteFile(file, []byte("mine"), 0o600))

	far := open(ChromiumConnect{})
	_, err := get(far)
	failsWith(t, err, ErrUnsupported, "ChromiumConnect.Local")
	do(t, far.Locator("input").SetInputFiles(ctx, File{Path: file}))
	equal(t, "file", script[string](t, far, "async () => document.querySelector('input').files[0].text()"), "mine")
	failsWith(t, far.Locator("input").SetInputFiles(ctx, File{Path: filepath.Dir(file)}), ErrUnsupported, "ChromiumConnect.Local")

	_, err = get(open(ChromiumConnect{Local: true, Untouched: true}))
	failsWith(t, err, ErrInvalid, "Untouched")

	p := open(ChromiumConnect{Local: true})
	d, err := get(p)
	do(t, err)
	do(t, d.SaveAs(ctx, file+"2"))
	text, err := os.ReadFile(file + "2")
	do(t, err)
	equal(t, "file", string(text), "hello")
	do(t, d.Delete(ctx))

	// One that nobody waits for is that of the user.
	d, err = Next(ctx, p.OnDownload, func(ctx context.Context) error { return p.Locator("a").Click(ctx) }, nil)
	do(t, err)
	_, err = d.Open(ctx)
	failsWith(t, err, ErrInvalid, "nobody waits")
}

func TestConnectChromiumUntouched(t *testing.T) {
	at, srv, ctx := testserver.Debugged(t), startServer(t), testContext(t)
	const dark = "matchMedia('(prefers-color-scheme: dark)').matches"
	_, c := connectChromiumTo(t, at, ChromiumConnect{})
	p, err := c.NewPage(ctx)
	do(t, err)
	_, err = p.Goto(ctx, srv.Prefix+"/empty.html")
	do(t, err)
	do(t, p.EmulateMedia(ctx, ColorScheme("dark")))
	b, same := connectChromiumTo(t, at, ChromiumConnect{Untouched: true})
	equal(t, "dark for the first", script[bool](t, p, dark), true)
	mine := pageAt(t, same, srv.Prefix+"/empty.html")
	equal(t, "dark for the second", script[bool](t, mine, dark), true)
	equal(t, "size of the window", script[int](t, mine, "innerWidth - outerWidth"), 0)

	content(t, p, "<button onclick='document.title = 1'>x</button>")
	front, err := same.NewPage(ctx)
	do(t, err)
	do(t, front.BringToFront(ctx))
	do(t, mine.Locator("button").Click(ctx)) // in the background

	fresh := pageOf(t, b)
	equal(t, "size", script[int](t, fresh, "innerWidth"), 1280)
	equal(t, "focus", script[bool](t, fresh, "document.hasFocus()"), true)
}

// The options are those of Connect.
func TestConnectChromiumOptions(t *testing.T) {
	var log syncBuffer
	work := t.TempDir()
	b, err := ConnectChromium(testContext(t), testserver.Debugged(t), ChromiumConnect{},
		WorkDir(work), SlowMo(200*time.Millisecond), Logger(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	do(t, err)
	defer b.Close()
	entries, err := os.ReadDir(work)
	if err != nil || len(entries) != 1 {
		t.Errorf("%v, %v", entries, err)
	}
	start := time.Now()
	do(t, pageOf(t, b).Keyboard().Press(testContext(t), "a"))
	if took := time.Since(start); took < 200*time.Millisecond {
		t.Errorf("the key took %v", took)
	}
	if !strings.Contains(log.String(), "cdp ") {
		t.Errorf("the log has no message: %q", log.String())
	}
}

func TestConnectChromiumFailures(t *testing.T) {
	var asked *http.Request
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r
		if r.URL.Path == "/empty/json/version/" {
			_, _ = io.WriteString(w, "{}")
			return
		}
		http.Error(w, "no", http.StatusBadRequest)
	}))
	defer other.Close()
	for _, path := range []string{"/empty", "/a/?token=hidden"} {
		_, err := ConnectChromium(testContext(t), other.URL+path, ChromiumConnect{}, ConnectHeaders(http.Header{"X-Test": {"yes"}}))
		failsWith(t, err, ErrInvalid, "no debugging port")
		if strings.Contains(err.Error(), "hidden") {
			t.Error(err)
		}
	}
	equal(t, "address", asked.URL.String(), "/a/json/version/?token=hidden")
	equal(t, "header", asked.Header.Get("X-Test"), "yes")
	for _, endpoint := range []string{"", "127.0.0.1:9222", "ftp://a", "http://"} {
		_, err := ConnectChromium(testContext(t), endpoint, ChromiumConnect{})
		failsWith(t, err, ErrInvalid, "http://127.0.0.1:9222")
	}
}

func TestConnectChromiumProxy(t *testing.T) {
	at := testserver.Debugged(t)
	b, _ := connectChromiumTo(t, at, ChromiumConnect{Local: true})
	_, err := b.NewContext(testContext(t), Proxy(ProxyServer{URL: "http://127.0.0.1:1"}))
	if err != nil {
		t.Errorf("a proxy works on this machine: %v", err)
	}
}

// The tab has drawn its page in advance, while nobody was connected.
func TestConnectChromiumPrerenderedPage(t *testing.T) {
	at, srv, ctx := testserver.Debugged(t), startServer(t), testContext(t)
	html := map[string]string{"Content-Type": "text/html"}
	srv.Handle("/a", testserver.Route{Header: html, Body: `<script type="speculationrules">{"prerender": [{"source": "list", "urls": ["/b"]}]}</script>
		<a id=go href="/b">go</a><script>setTimeout(() => go.click(), 1000)</script>`})
	srv.Handle("/b", testserver.Route{Header: html, Body: `<title>B</title><button onclick="alert('hi')">button</button>`})
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, at+"/json/new?"+srv.Prefix+"/a", nil)
	do(t, err)
	res, err := http.DefaultClient.Do(req)
	do(t, err)
	do(t, res.Body.Close())
	eventually(t, "the second page", func() bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, at+"/json/list", nil)
		do(t, err)
		res, err := http.DefaultClient.Do(req)
		do(t, err)
		text, err := io.ReadAll(res.Body)
		do(t, errors.Join(err, res.Body.Close()))
		return strings.Contains(string(text), srv.Prefix+"/b\"")
	})
	_, c := connectChromiumTo(t, at, ChromiumConnect{})
	p := pageAt(t, c, srv.Prefix+"/b")
	equal(t, "drawn in advance", script[bool](t, p, "performance.getEntriesByType('navigation')[0].activationStart > 0"), true)
	asked := make(chan string, 1)
	p.OnDialog(func(d *Dialog) error { asked <- d.Message(); return d.Accept() })
	do(t, p.Locator("button").Click(ctx))
	equal(t, "dialog", <-asked, "hi")
	_, err = p.Goto(ctx, srv.Prefix+"/empty.html")
	do(t, err)
}

func TestConnectReasonOfTheServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		_ = c.Close(4123, "Oh my!")
	}))
	defer server.Close()
	_, err := ConnectChromium(testContext(t), "ws"+strings.TrimPrefix(server.URL, "http"), ChromiumConnect{})
	errorHas(t, err, "Oh my!")
}

func TestConnectChromiumLeavesNothing(t *testing.T) {
	at := testserver.Debugged(t)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("TMP", os.Getenv("TMPDIR")) // of Windows
	b, _ := connectChromiumTo(t, at, ChromiumConnect{Local: true})
	p := pageOf(t, b, RecordVideo())
	do(t, p.Close())
	do(t, b.Close())
	left, err := os.ReadDir(os.TempDir())
	do(t, err)
	equal(t, "files that are left", len(left), 0)
}
