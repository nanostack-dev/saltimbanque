package saltimbanquetest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func TestMain(m *testing.M) {
	if what := os.Getenv(childVariable); what != "" {
		childMain(m, what)
		return
	}
	Main(m, Config{})
}

const home = `<!doctype html><title>Home</title>
<h1>Hello</h1>
<label>Name <input id=name></label>
<button onclick="out.textContent = 'Hi ' + document.querySelector('#name').value">Greet</button>
<p role=status id=out></p>
<ul><li>one <b>new</b></li><li>two</li></ul>
<a href=/other target=_blank>Other</a>
<a href=/file download>File</a>
<iframe title=inner srcdoc="<button onclick='this.textContent = &quot;done&quot;'>inside</button>"></iframe>`

func needBrowser(t *testing.T) string {
	t.Helper()
	testserver.Browser(t)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file":
			w.Header().Set("Content-Disposition", "attachment; filename=a.txt")
			io.WriteString(w, "content")
		case "/other":
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<title>Other</title><h1>Second page</h1>")
		default:
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, home)
		}
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func TestEverythingOnOnePage(t *testing.T) {
	t.Parallel()
	p := New(t, saltimbanque.BaseURL(needBrowser(t)))
	if res := p.Goto("/"); res.Status() != http.StatusOK {
		t.Errorf("status %d", res.Status())
	}
	p.ExpectPage().ToHaveTitle("Home")
	p.GetByLabel("Name").Fill("Ada")
	p.GetByRole("button", saltimbanque.Name("Greet")).Click()
	p.Expect(p.GetByRole("status")).ToHaveText("Hi Ada")
	p.Expect(p.GetByRole("status")).Not().ToHaveText("Hi Bob")

	items := p.GetByRole("listitem")
	if all := items.All(); len(all) != 2 || strings.TrimSpace(all[1].InnerText()) != "two" {
		t.Errorf("%d items", len(all))
	}
	p.Expect(items.Filter(Has(p.Locator("b")))).ToHaveCount(1)
	p.Expect(p.Locator("b").Within(items)).ToHaveText("new")
	inner := p.GetByRole("button").Within(p.FrameLocator("iframe"))
	inner.Click()
	p.Expect(inner).ToHaveText("done")

	other := p.Popup(func() { p.GetByText("Other").Click() })
	other.Expect(other.GetByRole("heading")).ToHaveText("Second page")
	if n := len(p.Context().Pages()); n != 2 {
		t.Errorf("%d pages", n)
	}
	in := p.Download(func() { p.GetByText("File").Click() }).Open()
	defer in.Close()
	if got, err := io.ReadAll(in); string(got) != "content" || err != nil {
		t.Errorf("downloaded %q, %v", got, err)
	}
	if picture := p.Screenshot(Mask(p.GetByRole("heading"))); !bytes.HasPrefix(picture, []byte("\x89PNG")) {
		t.Error("no picture")
	}
}

func TestResponses(t *testing.T) {
	t.Parallel()
	p := New(t, saltimbanque.BaseURL(needBrowser(t)))
	if p.GoBack() != nil {
		t.Error("a response without an entry in the history")
	}
	own := p.Goto("/", saltimbanque.KeepBody())
	if own.Text() == "" || own.Request().RedirectedFrom() != nil {
		t.Error("the response of the document")
	}
	res := p.WaitForResponse(func(r *saltimbanque.Response) bool { return strings.HasSuffix(r.URL(), "/other") }, func() {
		p.Evaluate("fetch('/other').then(r => r.text())", nil)
	})
	if !strings.Contains(res.Text(), "Second page") || res.Request().ResourceType() != "fetch" {
		t.Error("the response of a wait")
	}
}

func TestContextsAreSeparate(t *testing.T) {
	url := needBrowser(t)
	var browsers [6]*saltimbanque.Browser
	t.Run("group", func(t *testing.T) {
		for i := range browsers {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				p := New(t)
				p.Goto(url)
				p.Evaluate(`v => localStorage.setItem(v, v)`, nil, i)
				p.Goto(url)
				var keys []string
				p.Evaluate(`() => Object.keys(localStorage)`, &keys)
				if len(keys) != 1 {
					t.Errorf("keys %v", keys)
				}
				shared.mu.Lock()
				defer shared.mu.Unlock()
				browsers[i] = shared.browser
			})
		}
	})
	for _, b := range browsers {
		if b != browsers[0] {
			t.Error("the tests did not share a browser")
		}
	}
}

func TestOneBrowserDiesAnotherStarts(t *testing.T) {
	url := needBrowser(t)
	p := New(t)
	b, err := browser(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if !p.Closed() {
		t.Error("the page survived its browser")
	}
	New(t).Goto(url)
}

// fakeTest records what happens in place of the real test. It ends as a real one does:
// first its context, then its functions of Cleanup.
type fakeTest struct {
	testing.TB
	ctx     context.Context
	mu      sync.Mutex
	failed  bool
	ended   bool
	text    []string
	cleanup []func()
}

func (f *fakeTest) Helper()                  {}
func (f *fakeTest) Context() context.Context { return f.ctx }
func (f *fakeTest) Cleanup(fn func())        { f.cleanup = append(f.cleanup, fn) }
func (f *fakeTest) Failed() bool             { f.mu.Lock(); defer f.mu.Unlock(); return f.failed }
func (f *fakeTest) Log(args ...any)          { f.record(false, args) }
func (f *fakeTest) Error(args ...any)        { f.record(true, args) }
func (f *fakeTest) Fatal(args ...any)        { f.record(true, args); runtime.Goexit() }

func (f *fakeTest) record(failed bool, args []any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ended {
		f.Errorf("after the end of the test: %s", fmt.Sprint(args...))
	}
	f.failed = f.failed || failed
	f.text = append(f.text, fmt.Sprint(args...))
}

// pretend runs a test that is not the real one and returns what it wrote.
func pretend(t *testing.T, run func(t testing.TB)) (text string, failed bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fake := &fakeTest{TB: t, ctx: ctx}
	wait := func(fn func()) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			fn()
		}()
		<-done
	}
	wait(func() { run(fake) })
	cancel()
	for _, fn := range slices.Backward(fake.cleanup) {
		wait(fn)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.ended = true
	return strings.Join(fake.text, "\n"), fake.failed
}

func failure(t *testing.T, run func(t testing.TB)) string {
	t.Helper()
	text, failed := pretend(t, run)
	if !failed {
		t.Fatalf("the test did not fail: %s", text)
	}
	return text
}

func TestFailure(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	after := false
	begin := time.Now()
	text := failure(t, func(t testing.TB) {
		p := New(t)
		p.Goto(url)
		p.Timeout(200*time.Millisecond).GetByRole("button", saltimbanque.Name("Missing")).Click()
		after = true
	})
	if after {
		t.Error("the test went on after the failure")
	}
	if d := time.Since(begin); d > 10*time.Second {
		t.Errorf("Timeout did not count: %v", d)
	}
	if !strings.Contains(text, "Missing") || !strings.Contains(text, "page: "+url) {
		t.Errorf("message: %s", text)
	}
	path := regexp.MustCompile(`screenshot: (\S+)`).FindStringSubmatch(text)
	if path == nil {
		t.Fatalf("no screenshot in %s", text)
	}
	if picture, err := os.ReadFile(path[1]); !bytes.HasPrefix(picture, []byte("\x89PNG")) {
		t.Errorf("screenshot: %v", err)
	}
}

func TestFailureInOtherPlaces(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	for name, run := range map[string]func(p *Page){
		"heading": func(p *Page) {
			p.Timeout(200 * time.Millisecond).Expect(p.GetByRole("heading")).ToHaveText("Bye")
		},
		"Gone": func(p *Page) {
			p.Popup(func() { p.Timeout(200 * time.Millisecond).GetByText("Gone").Click() })
		},
		"should part\nexpect not to have text": func(p *Page) {
			p.Timeout(200*time.Millisecond).Expect(p.GetByRole("heading"), "should part").Not().ToHaveText("Hello")
		},
		"should be the shop\nexpect to have title": func(p *Page) {
			p.Timeout(200 * time.Millisecond).ExpectPage("should be the shop").ToHaveTitle("Shop")
		},
		"no price of 12\npage: http": func(p *Page) { p.Fatalf("no price of %d", 12) },
		"popup":                      func(p *Page) { p.Timeout(200 * time.Millisecond).Popup(func() {}) },
		"closed": func(p *Page) {
			p.Close()
			p.GetByRole("button").Click()
		},
	} {
		text := failure(t, func(t testing.TB) {
			p := New(t)
			p.Goto(url)
			run(p)
		})
		if !strings.Contains(text, name) {
			t.Errorf("%s: %s", name, text)
		}
	}
}

func TestWithSubtest(t *testing.T) {
	p := New(t, saltimbanque.BaseURL(needBrowser(t)))
	p.Goto("/")
	text := failure(t, func(t testing.TB) {
		p.With(t).Timeout(100 * time.Millisecond).GetByText("Missing").Click()
	})
	if !strings.Contains(text, "Missing") {
		t.Error(text)
	}
	t.Cleanup(func() { p.GetByLabel("Name").Fill("still open") })
}
