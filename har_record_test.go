package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/har"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

type harFile struct {
	Creator, Browser har.Program
	Pages            []har.Page
	Entries          []har.Entry
}

func (f *harFile) entry(t *testing.T, path string) *har.Entry {
	t.Helper()
	for i, e := range f.Entries {
		if strings.HasSuffix(e.Request.URL, path) {
			return &f.Entries[i]
		}
	}
	t.Fatalf("no entry for %s", path)
	return nil
}

func readHAR(t *testing.T, path string) *harFile {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Log harFile }
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("%v in %.200s", err, raw)
	}
	return &file.Log
}

func TestHARHasNoSecrets(t *testing.T) {
	const secret = "hunter2-abcdef"
	s := startServer(t)
	s.Handle("/api", testserver.Route{Body: `{"token": "` + secret + `"}`, Header: map[string]string{"Content-Type": "application/json", "Set-Cookie": "session=" + secret}})
	s.Handle("/blob", testserver.Route{Body: "\x00\xff" + secret, Header: map[string]string{"Content-Type": "application/octet-stream"}})
	s.Handle("/odd.js", testserver.Route{Body: "\xff" + secret, Header: map[string]string{"Content-Type": "text/javascript"}})
	b := launchBrowser(t)
	for _, name := range []string{"a.har", "b.zip", "attached.har"} {
		p := pageOf(t, b)
		ctx, c := testContext(t), p.Context()
		path := filepath.Join(t.TempDir(), name)
		mode := HARBodies("embed")
		if name != "a.har" {
			mode = HARBodies("attach")
		}
		if err := c.Tracing().StartHAR(ctx, path, mode); err != nil {
			t.Fatal(err)
		}
		openAt(t, p, s.Prefix+"/title.html")
		if err := p.Evaluate(ctx, `async secret => {
			document.title = secret;
			for (const at of ['/api?key=' + secret, '/blob', '/odd.js', '/pptr.png'])
				await (await fetch(at, { method: at === '/blob' ? 'POST' : 'GET', headers: { 'x-key': secret }, body: at === '/blob' ? new TextEncoder().encode('\0' + secret) : undefined })).arrayBuffer();
		}`, nil, secret); err != nil {
			t.Fatal(err)
		}
		c.AddSecrets(secret) // later than its first use
		if err := c.Tracing().StopHAR(ctx); err != nil {
			t.Fatal(err)
		}
		files, err := os.ReadDir(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			raw, err := os.ReadFile(filepath.Join(filepath.Dir(path), f.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "aHVudGVyMi1hYmNkZW") {
				t.Errorf("%s of %s has the secret", f.Name(), name)
			}
		}
		if name == "a.har" {
			log := readHAR(t, path)
			equal(t, "a text", *log.entry(t, "/api?key=***").Response.Content.Text, `{"token": "***"}`)
			for _, at := range []string{"/blob", "/odd.js"} {
				c := log.entry(t, at).Response.Content
				if c.Text == nil || *c.Text != "" || !strings.Contains(c.Comment, "could hold a secret") {
					t.Errorf("%s: %+v", at, c)
				}
			}
			equal(t, "a body", log.entry(t, "/blob").Request.PostData.Text, "")
			equal(t, "a picture", len(*log.entry(t, "/pptr.png").Response.Content.Text) > 1000, true)
		}

		// The recording answers the same requests.
		again := pageOf(t, b)
		again.Context().AddSecrets(secret)
		if _, err := again.RouteFromHAR(ctx, path); err != nil {
			t.Fatal(err)
		}
		openAt(t, again, s.Prefix+"/title.html")
		equal(t, "the answer of "+name, script[string](t, again, "k => fetch('/api?key=' + k).then(r => r.text())", secret), `{"token": "***"}`)
		equal(t, "what was left out", script[string](t, again, "() => fetch('/odd.js').then(r => r.text(), () => 'failed')"), "failed")
	}
}

// The contents of a page that leaves or closes are in the file.
func TestHAROfPagesThatLeave(t *testing.T) {
	s := startServer(t)
	s.Handle("/open", testserver.Route{Stall: true})
	path := filepath.Join(t.TempDir(), "new", "a.har")
	b := launchBrowser(t)
	c, err := b.NewContext(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := testContext(t)
	if err := c.Tracing().StartHAR(ctx, path); err != nil {
		t.Fatal(err)
	}
	errorHas(t, c.Tracing().StartHAR(ctx, path), "start the HAR file", "stop it first")
	errorHas(t, c.Tracing().StartHAR(ctx, "x.har", HARBodies("none")), "embed, attach or omit")
	for _, at := range []string{"/one-style.html", "/title.html"} {
		p, err := c.NewPage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		openAt(t, p, s.Prefix+at)
		if at == "/one-style.html" {
			openAt(t, p, s.Prefix+"/simple.json")
		} else if _, err := p.WaitForRequest(ctx, "**/open", func(ctx context.Context) error { return p.Evaluate(ctx, "void fetch('/open')", nil) }); err != nil {
			t.Fatal(err)
		}
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Close(); err != nil { // it closes the context
		t.Fatal(err)
	}
	log := readHAR(t, path)
	for at, want := range map[string]string{"/one-style.html": "hello, world!", "/one-style.css": "pink", "/simple.json": "foo", "/title.html": "Woof"} {
		if text := log.entry(t, at).Response.Content.Text; text == nil || !strings.Contains(*text, want) {
			t.Errorf("%s: %+v", at, log.entry(t, at).Response.Content)
		}
	}
	equal(t, "a request that runs", log.entry(t, "/open").Response.Status, -1)
	if len(log.Pages) != 2 || log.Pages[1].Title != "Woof-Woof" || log.entry(t, "/title.html").PageRef != log.Pages[1].ID {
		t.Errorf("pages %+v", log.Pages)
	}
	errorHas(t, c.Tracing().StopHAR(ctx), "written when the context was closed")
}

func TestHARThatCannotBeWritten(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b := launchBrowser(t)
	p := pageOf(t, b)
	if err := p.Context().Tracing().StartHAR(testContext(t), filepath.Join(file, "a.har")); err != nil {
		t.Fatal(err)
	}
	errorHas(t, p.Close(), "close page", "file")
	equal(t, "open contexts", len(b.Contexts()), 0)

	c, err := b.NewContext(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	errorHas(t, c.Tracing().StopHAR(testContext(t)), "call StartHAR first")
}

func TestSeveralHARsAtOnce(t *testing.T) {
	s := startServer(t)
	b := launchBrowser(t)
	dir := t.TempDir()
	first, second := pageOf(t, b), pageOf(t, b)
	ctx := testContext(t)
	for i, p := range []*Page{first, second} {
		if err := p.Context().Tracing().StartHAR(ctx, filepath.Join(dir, string(rune('a'+i))+".har")); err != nil {
			t.Fatal(err)
		}
	}
	// A pattern of the program can use the page.
	styles := func(address string) bool {
		_ = first.URL()
		return strings.HasSuffix(address, ".css")
	}
	if err := first.Context().Tracing().StartHAR(ctx, filepath.Join(dir, "styles.har"), HARMatch(styles)); err != nil {
		t.Fatal(err)
	}
	openAt(t, first, s.Prefix+"/one-style.html")
	openAt(t, second, s.Prefix+"/title.html")
	if err := first.Context().Tracing().StopHAR(ctx); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	one, other, some := readHAR(t, filepath.Join(dir, "a.har")), readHAR(t, filepath.Join(dir, "b.har")), readHAR(t, filepath.Join(dir, "styles.har"))
	equal(t, "requests of the first", len(one.Entries), 2)
	equal(t, "requests of the second", len(other.Entries), 1)
	equal(t, "chosen requests", len(some.Entries), 1)
	equal(t, "a chosen one", some.Entries[0].Request.URL, s.Prefix+"/one-style.css")
	if one.Pages[0].ID == other.Pages[0].ID {
		t.Error("two pages have the same name")
	}
	if first.requestsWantedNow() {
		t.Error("the page still tells of its requests")
	}
}

// One call writes the file, and the other ones come back when it is there.
func TestHARThatEndsTwiceAtOnce(t *testing.T) {
	s := startServer(t)
	b := launchBrowser(t)
	for range 10 {
		c, err := b.NewContext(testContext(t))
		do(t, err)
		p, err := c.NewPage(testContext(t))
		do(t, err)
		path := filepath.Join(t.TempDir(), "a.har")
		do(t, c.Tracing().StartHAR(testContext(t), path))
		openAt(t, p, s.Prefix+"/one-style.html")
		var all sync.WaitGroup
		for _, end := range []func() error{
			func() error { return c.Tracing().StopHAR(testContext(t)) },
			func() error { return c.Tracing().StopHAR(testContext(t)) },
			c.Close,
		} {
			all.Go(func() {
				// The last one can find nothing to do any more, and says so.
				if err := end(); err != nil && !strings.Contains(err.Error(), "call StartHAR first") && !errors.Is(err, ErrClosed) {
					t.Error(err)
				}
				equal(t, "requests", len(readHAR(t, path).Entries), 2)
			})
		}
		all.Wait()
	}
}

func (p *Page) requestsWantedNow() bool {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	w := p.wanted()
	return w.Requests || w.Bodies != 0
}

// A dialog that nobody answers stops all scripts of the page, but not the recording.
func TestHARWhileADialogIsOpen(t *testing.T) {
	s := startServer(t)
	s.Handle("/alert", testserver.Route{Body: `<title>Hi</title><body onload="alert(1)">`, Header: map[string]string{"Content-Type": "text/html"}})
	p := openPage(t)
	ctx, tracing, path := testContext(t), p.Context().Tracing(), filepath.Join(t.TempDir(), "a.har")
	if err := tracing.StartHAR(ctx, path); err != nil {
		t.Fatal(err)
	}
	open, answer := make(chan struct{}), make(chan struct{})
	defer close(answer)
	p.OnDialog(func(*Dialog) error { close(open); <-answer; return nil })
	if _, err := p.Goto(ctx, s.Prefix+"/alert", Until(Commit)); err != nil {
		t.Fatal(err)
	}
	<-open
	if err := tracing.StopHAR(ctx); err != nil {
		t.Fatal(err)
	}
	log := readHAR(t, path)
	if len(log.Pages) != 1 || log.entry(t, "/alert").Response.Status != 200 {
		t.Errorf("%+v", log)
	}
}
