package saltimbanque

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// notes collects what functions heard, in order.
type notes struct {
	mu   sync.Mutex
	list []string
}

func (n *notes) add(s string) { n.mu.Lock(); defer n.mu.Unlock(); n.list = append(n.list, s) }

func (n *notes) clear() { n.mu.Lock(); defer n.mu.Unlock(); n.list = nil }

func (n *notes) all() []string { n.mu.Lock(); defer n.mu.Unlock(); return slices.Clone(n.list) }

func (n *notes) text() string { return strings.Join(n.all(), " ") }

// soon runs a script that does not hold back the caller.
func soon(p *Page, js string) func(context.Context) error {
	return func(ctx context.Context) error { return p.Evaluate(ctx, "() => { setTimeout(() => { "+js+" }) }", nil) }
}

func TestNext(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	m, err := Next(testContext(t), p.OnConsole, soon(p, "console.log('a'); console.log('b'); console.log('b2')"), func(m ConsoleMessage) bool { return m.Text != "a" })
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "the first that matches", m.Text, "b")
	loaded, err := Next(testContext(t), p.Context().OnPageLoad, func(ctx context.Context) error { _, err := p.Reload(ctx); return err }, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "loaded", loaded, p)

	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = Next(short, p.OnConsole, nil, nil)
	errorHas(t, err, "wait for an event", "no such event came", "timed out")
	if !errors.Is(err, ErrExpectation) {
		t.Errorf("kind: %v", err)
	}
	own := errors.New("own error")
	if _, err = Next(testContext(t), p.OnConsole, func(context.Context) error { return own }, nil); !errors.Is(err, own) {
		t.Errorf("got %v", err)
	}
	equal(t, "nobody listens any more", p.on.console.heard() || p.context.on.loaded.heard(), false)

	// The page goes away while it waits, and before.
	if _, err = Next(testContext(t), p.OnConsole, func(context.Context) error { return p.Close() }, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("closed meanwhile: %v", err)
	}
	ran := false
	if _, err = Next(testContext(t), p.OnClose, func(context.Context) error { ran = true; return nil }, nil); !errors.Is(err, ErrClosed) || ran {
		t.Errorf("closed before: %v, the action ran: %v", err, ran)
	}
	if _, err = Next(testContext(t), p.Context().OnPage, nil, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("of a closed context: %v", err)
	}
}

func TestListeners(t *testing.T) {
	p := openPage(t)
	var heard notes
	var once *Listener
	p.Context().OnConsole(func(m ConsoleMessage) { heard.add("context:" + m.Text) })
	first := p.OnConsole(func(m ConsoleMessage) { heard.add("first:" + m.Text) })
	once = p.OnConsole(func(m ConsoleMessage) { heard.add("once:" + m.Text); once.Stop() })
	script[any](t, p, "() => { console.log(1); console.log(2) }")
	eventually(t, "all calls", func() bool { return len(heard.all()) == 5 })
	equal(t, "order", heard.text(), "first:1 once:1 context:1 first:2 context:2")
	first.Stop()
	first.Stop() // twice is fine
	(&Listener{}).Stop()
	script[any](t, p, "() => { console.log(3) }")
	eventually(t, "the last call", func() bool { return len(heard.all()) == 6 })
	equal(t, "after Stop", heard.all()[5], "context:3")
}

// A function that is added to a page inside OnPage or OnPopup misses nothing, however
// early the page does it.
func TestFirstEventsOfANewObject(t *testing.T) {
	s := startServer(t)
	s.Handle("/early.html", testserver.Route{Header: htmlHeader, Body: `<script>console.log('hello'); setTimeout(() => { throw new Error('oops') }); onload = () => setTimeout(() => console.log('bye'))</script>`})
	b := launchBrowser(t)
	c, err := b.NewContext(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	var first atomic.Pointer[Page]
	var heard notes
	watch := func(who string) func(*Page) {
		return func(p *Page) {
			if opener := first.Load(); p == opener || opener == nil {
				return
			}
			heard.add(who)
			p.OnConsole(func(m ConsoleMessage) { heard.add(who + ":" + m.Text) })
			p.OnPageError(func(e PageError) { heard.add(who + ":" + e.Message) })
			p.OnLoad(func(*Page) { heard.add(who + ":load") })
			p.OnClose(func(*Page) { heard.add(who + ":close") })
			if err := p.Evaluate(testContext(t), "1", nil); err != nil && !errors.Is(err, ErrClosed) {
				t.Errorf("a new page cannot be used: %v", err)
			}
		}
	}
	c.OnPage(watch("page"))
	opener, err := c.NewPage(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	first.Store(opener)
	opener.OnPopup(watch("popup"))
	openAt(t, opener, s.Prefix+"/empty.html")
	for range 5 {
		heard.clear()
		script[any](t, opener, "() => { window.child = window.open('/early.html') }")
		eventually(t, "all events", func() bool { return slices.Contains(heard.all(), "page:bye") })
		script[any](t, opener, "() => { child.close() }")
		eventually(t, "the close", func() bool { return slices.Contains(heard.all(), "page:close") })
		got := heard.all()
		equal(t, "introduced", strings.Join(got[:2], " "), "popup page")
		for _, who := range []string{"popup", "page"} {
			for _, want := range []string{"hello", "oops", "load", "bye", "close"} {
				n := 0
				for _, g := range got {
					if g == who+":"+want {
						n++
					}
				}
				equal(t, who+" heard "+want, n, 1)
			}
		}
	}
	heard.clear()
	script[any](t, opener, "() => { window.open('about:blank').close() }") // PO-003
	eventually(t, "closed at once", func() bool { return slices.Contains(heard.all(), "page:close") })
	got := strings.Join(slices.DeleteFunc(heard.all(), func(s string) bool { return strings.HasSuffix(s, ":load") }), " ")
	equal(t, "calls", got, "popup page popup:close page:close")
}

// A dialog in the first script of a popup is answered by a function that OnPage adds,
// and never blocks the popup.
func TestDialogOfANewPage(t *testing.T) {
	b := launchBrowser(t)
	for _, js := range []string{"window.open('').alert('at once')", "{ const w = window.open(''); setTimeout(() => w.alert('at once'), 50) }"} { // PO-005, BC-039
		p := pageOf(t, b)
		var heard notes
		p.Context().OnPage(func(child *Page) {
			child.OnDialog(func(d *Dialog) error { heard.add(d.Message()); return d.Accept() })
		})
		child := popup(t, p, "() => { "+js+" }")
		eventually(t, "the dialog", func() bool { return heard.text() == "at once" })
		equal(t, "script runs", script[int](t, child, "1"), 1)
	}
}

// A function of OnPage can do what opens a dialog, and waits for the answer.
func TestNewPageIsUsedByItsFunction(t *testing.T) {
	b := launchBrowser(t)
	for _, who := range []string{"page", "context"} {
		p := pageOf(t, b)
		c := p.Context()
		var heard notes
		answer := func(d *Dialog) error { heard.add(d.Message()); return d.Accept() }
		if who == "context" {
			c.OnDialog(answer)
		}
		done := make(chan error, 1)
		c.OnPage(func(child *Page) {
			if who == "page" {
				child.OnDialog(answer)
			}
			done <- child.Evaluate(within(t, 10*time.Second), "alert('mine')", nil)
		})
		popup(t, p, "() => { window.open('') }")
		do(t, <-done)
		equal(t, "functions of the "+who, heard.text(), "mine")
	}
}

// t.Fatal ends the goroutine of a function. The page, the other functions and whoever waits
// go on.
func TestFunctionsThatDoNotReturn(t *testing.T) {
	url := serve(t, map[string]http.HandlerFunc{"/a": func(http.ResponseWriter, *http.Request) {}})
	b := launchBrowser(t)
	t.Run("messages", func(t *testing.T) {
		p := pageOf(t, b)
		var heard notes
		p.OnConsole(func(m ConsoleMessage) { heard.add(m.Text); runtime.Goexit() })
		script[any](t, p, "() => { console.log(1); console.log(2) }")
		eventually(t, "both messages", func() bool { return heard.text() == "1 2" })
	})
	for name, listen := range map[string]func(*Page, func(*Page)) *Listener{
		"popups": (*Page).OnPopup,
		"pages":  func(p *Page, fn func(*Page)) *Listener { return p.Context().OnPage(fn) },
	} {
		t.Run(name, func(t *testing.T) {
			p := pageOf(t, b)
			listen(p, func(*Page) { runtime.Goexit() })
			child := popup(t, p, "() => { window.open('') }")
			_, err := Next(testContext(t), child.OnConsole, func(ctx context.Context) error { return child.Evaluate(ctx, "console.log(1)", nil) }, nil)
			do(t, err)
		})
	}
	t.Run("dialogs", func(t *testing.T) {
		p := pageOf(t, b)
		p.OnDialog(func(*Dialog) error { runtime.Goexit(); return nil })
		equal(t, "the answer", script[bool](t, p, "confirm()"), false)
		_, err := p.Dialog(testContext(t), soon(p, "alert(1)"), func(*Dialog) error { runtime.Goexit(); return nil })
		errorHas(t, err, "dialog: the function that answers failed: the function has ended its goroutine")
	})
	t.Run("exposed functions", func(t *testing.T) {
		p := pageOf(t, b)
		_, err := p.Expose(testContext(t), "exposed", func(context.Context, *Call) (any, error) { runtime.Goexit(); return nil, nil })
		do(t, err)
		equal(t, "the error", script[string](t, p, "exposed().catch(e => e.message)"), errNoReturn.Error())
	})
	t.Run("a match", func(t *testing.T) {
		p := pageOf(t, b)
		openAt(t, p, url)
		_, err := p.WaitForResponse(testContext(t), func(*Response) bool { runtime.Goexit(); return true }, soon(p, "fetch('/a')"))
		errorHas(t, err, errNoReturn.Error())
	})
}

// Every function may close what it belongs to.
func TestCloseInsideAFunction(t *testing.T) {
	for name, closing := range map[string]func(p *Page) error{
		"page":    func(p *Page) error { return p.Close() },
		"context": func(p *Page) error { return p.Context().Close() },
		"browser": func(p *Page) error { return p.Context().Browser().Close() },
	} {
		for js, listen := range map[string]func(p *Page, fn func()){
			"console.log(1)":  func(p *Page, fn func()) { p.OnConsole(func(ConsoleMessage) { fn() }) },
			"alert(1)":        func(p *Page, fn func()) { p.OnDialog(func(*Dialog) error { fn(); return nil }) },
			"window.open('')": func(p *Page, fn func()) { p.OnPopup(func(*Page) { fn() }) },
			"close()":         func(p *Page, fn func()) { p.OnClose(func(*Page) { fn() }) },
			"fetch('//0:1/')": func(p *Page, fn func()) { p.OnRequest(func(*Request) { fn() }) },
			"exposed()": func(p *Page, fn func()) {
				_, err := p.Expose(testContext(t), "exposed", func(context.Context, *Call) (any, error) { fn(); return nil, nil })
				do(t, err)
			},
		} {
			p := openPage(t)
			if js != "close()" {
				openAt(t, p, serve(t, nil))
			}
			done := make(chan error, 1)
			var once sync.Once
			listen(p, func() { once.Do(func() { done <- closing(p) }) })
			if js == "close()" {
				do(t, p.Close())
			} else {
				do(t, soon(p, js)(testContext(t)))
			}
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("close the %s in a function for %s: %v", name, js, err)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("close the %s in a function for %s: it does not return", name, js)
			}
		}
	}
}

func TestCloseEvents(t *testing.T) {
	b := launchBrowser(t)
	open := func() (*BrowserContext, *notes) {
		c, err := b.NewContext(testContext(t))
		if err != nil {
			t.Fatal(err)
		}
		heard := &notes{}
		c.OnClose(func(*BrowserContext) { heard.add("context") })
		c.OnPageClose(func(*Page) { heard.add("page of context") })
		p, err := c.NewPage(testContext(t))
		if err != nil {
			t.Fatal(err)
		}
		p.OnClose(func(p *Page) { equal(t, "closed", p.Closed(), true); heard.add("page") })
		return c, heard
	}
	c, heard := open()
	other, otherHeard := open()
	equal(t, "contexts", len(b.Contexts()), 2)
	equal(t, "the oldest first", b.Contexts()[0], c)
	equal(t, "browser", c.Browser(), b)
	if err := c.Close(); err != nil {
		t.Error(err)
	}
	equal(t, "closed", c.Closed(), true)
	equal(t, "still open", other.Closed(), false)
	eventually(t, "all calls", func() bool { return heard.text() == "page page of context context" })
	equal(t, "contexts", len(b.Contexts()), 1)
	select {
	case <-b.Done():
		t.Error("done too early")
	default:
	}
	if err := b.Close(); err != nil {
		t.Error(err)
	}
	<-b.Done()
	eventually(t, "all calls when the browser closes", func() bool { return otherHeard.text() == "page page of context context" })
	equal(t, "contexts", len(b.Contexts()), 0)
}

func TestCrashEvent(t *testing.T) {
	p := openPage(t)
	var heard notes
	p.OnClose(func(*Page) { heard.add("close") })
	p.Context().OnConsole(func(ConsoleMessage) {})
	_, err := Next(testContext(t), p.OnCrash, func(ctx context.Context) error { // ER-014
		go func() { _, _ = p.Goto(ctx, "chrome://crash") }()
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "a crash is no close", heard.text(), "")
	if _, err := Next(testContext(t), p.OnConsole, nil, nil); !errors.Is(err, ErrCrashed) {
		t.Errorf("got %v", err)
	}
	if _, err := Next(testContext(t), p.OnClose, func(context.Context) error { return p.Close() }, nil); err != nil {
		t.Error(err)
	}
	eventually(t, "close", func() bool { return heard.text() == "close" })
}

func TestPageErrorDetails(t *testing.T) {
	s := startServer(t)
	s.Handle("/error.html", testserver.Route{Header: htmlHeader, Body: "<script>\nfunction c() {\n  throw new TypeError('Fancy: error!');\n}\nc();\n</script>"})
	s.Handle("/named.html", testserver.Route{Header: htmlHeader, Body: "<script>\nconst e = new Error('text'); e.name = 'Own'; throw e;\n</script>"})
	s.Handle("/plain.html", testserver.Route{Header: htmlHeader, Body: "<script>throw 'a: b'</script>"})
	s.Handle("/empty-error.html", testserver.Route{Header: htmlHeader, Body: "<script>throw new Error()</script>"})
	p := openPage(t)
	for path, want := range map[string]PageError{
		"/error.html":       {Name: "TypeError", Message: "Fancy: error!", Line: 3, Column: 9}, // ER-002, ER-003
		"/named.html":       {Name: "Own", Message: "text", Line: 2, Column: 11},
		"/plain.html":       {Message: "a: b", Line: 1, Column: 9}, // ER-008
		"/empty-error.html": {Name: "Error", Line: 1, Column: 15},
	} {
		got, err := Next(testContext(t), p.OnPageError, func(ctx context.Context) error { _, err := p.Goto(ctx, s.Prefix+path); return err }, nil)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, path+" has a stack", got.Stack != "", want.Name != "")
		if path == "/error.html" && !strings.HasPrefix(got.Stack, "TypeError: Fancy: error!\n    at c (") {
			t.Errorf("stack %q", got.Stack)
		}
		got.Stack = ""
		want.Page, want.URL = p, s.Prefix+path
		equal(t, path, got, want)
	}
}

func TestConsoleMessageDetails(t *testing.T) {
	s := startServer(t)
	s.Handle("/log.html", testserver.Route{Header: htmlHeader, Body: "<script>\n  console.log('here')</script>"})
	p := openPage(t)
	before := time.Now().Add(-time.Second)
	m, err := Next(testContext(t), p.OnConsole, func(ctx context.Context) error { _, err := p.Goto(ctx, s.Prefix+"/log.html"); return err }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Time.Before(before) || m.Time.After(time.Now().Add(time.Second)) {
		t.Errorf("time %v", m.Time)
	}
	m.Time, m.args = time.Time{}, nil
	equal(t, "message", m, ConsoleMessage{Type: "log", Text: "here", URL: s.Prefix + "/log.html", Line: 2, Column: 11, Page: p})
}

func TestPageHistory(t *testing.T) {
	s := startServer(t)
	b := launchBrowser(t)
	p := pageOf(t, b, History())
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, "() => { console.log('old'); setTimeout(() => { throw new Error('old') }) }")
	texts := func(opts ...HistoryOption) string {
		messages, err := p.ConsoleMessages(opts...)
		if err != nil {
			t.Fatal(err)
		}
		var all []string
		for _, m := range messages {
			all = append(all, m.Text)
		}
		return strings.Join(all, " ")
	}
	errorCount := func(opts ...HistoryOption) int {
		errs, err := p.PageErrors(opts...)
		if err != nil {
			t.Fatal(err)
		}
		return len(errs)
	}
	eventually(t, "the error", func() bool { return errorCount() == 1 })
	openAt(t, p, s.Prefix+"/title.html")
	script[any](t, p, "() => { console.log('new') }")
	equal(t, "since the navigation", texts(), "new")
	equal(t, "all", texts(SinceNavigation(false)), "old new")
	equal(t, "errors", errorCount(), 0)
	equal(t, "all errors", errorCount(SinceNavigation(false)), 1)
	script[any](t, p, "() => { for (let i = 0; i < 250; i++) console.log(i) }")
	equal(t, "the last 200", strings.Join(strings.Fields(texts(SinceNavigation(false)))[:2], " "), "50 51")
	equal(t, "how many", len(strings.Fields(texts())), 200)
	p.ClearHistory()
	equal(t, "cleared", texts(SinceNavigation(false)), "")

	p = pageOf(t, b)
	_, err := p.ConsoleMessages()
	errorHas(t, err, "console messages", "History")
	if _, err := p.PageErrors(); !errors.Is(err, ErrInvalid) {
		t.Errorf("got %v", err)
	}
}

func TestPageDialog(t *testing.T) {
	p := openPage(t)
	content(t, p, "<button onclick=\"window.answer = prompt('name?', 'Ada')\">ask</button>")
	p.OnDialog(func(*Dialog) error { t.Error("the function of OnDialog was asked first"); return nil })
	click := p.Locator("button").Click
	d, err := p.Dialog(testContext(t), func(ctx context.Context) error { return click(ctx) }, func(d *Dialog) error { return d.Accept("Bob") })
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "message", d.Message()+d.DefaultValue(), "name?Ada")
	equal(t, "answer", script[string](t, p, "answer"), "Bob")
	if _, err = p.Dialog(testContext(t), func(ctx context.Context) error { return click(ctx) }, nil); err != nil {
		t.Fatal(err)
	}
	equal(t, "dismissed", script[bool](t, p, "answer === null"), true)

	own := errors.New("own error")
	_, err = p.Dialog(testContext(t), func(ctx context.Context) error { return click(ctx) }, func(*Dialog) error { return own })
	errorHas(t, err, "dialog", "the function that answers failed: own error")
	if !errors.Is(err, own) {
		t.Errorf("got %v", err)
	}
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = p.Dialog(short, func(context.Context) error { return nil }, nil)
	errorHas(t, err, "the action did not open a dialog", "timed out")
	if !errors.Is(err, ErrExpectation) {
		t.Errorf("kind: %v", err)
	}
	if err := d.Accept(); !errors.Is(err, ErrInvalid) {
		t.Errorf("a late answer: %v", err)
	}
}

func TestDialogFunctions(t *testing.T) {
	p := openPage(t)
	var heard notes
	p.OnDialogClosed(func(d *Dialog) { heard.add("closed:" + d.Message()) })
	p.Context().OnDialog(func(d *Dialog) error { heard.add("context"); return d.Accept() })
	first := p.OnDialog(func(*Dialog) error { heard.add("first"); return errors.New("cannot answer") })
	p.OnDialog(func(*Dialog) error { heard.add("second"); return nil })
	equal(t, "accepted", script[bool](t, p, "confirm('a')"), true)
	eventually(t, "closed", func() bool { return heard.text() == "first second context closed:a" })
	first.Stop()
	short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	err := p.Locator("#nothing").Click(short)
	errorHas(t, err, "cannot answer") // as a note
	if err := p.Locator("#nothing").Click(short); strings.Contains(err.Error(), "cannot answer") {
		t.Errorf("the note comes twice: %v", err)
	}
}

func TestWatchingDownloadsWritesNoFile(t *testing.T) {
	s := startServer(t)
	s.Handle("/file", testserver.Route{Header: map[string]string{"Content-Type": "application/octet-stream"}, Body: "Hello world"})
	get := func(p *Page) *Download {
		d, err := Next(testContext(t), p.OnDownload, func(ctx context.Context) error {
			return p.Evaluate(ctx, "() => { location.href = '/file' }", nil)
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "page", d.Page(), p)
		return d
	}
	files := func(p *Page) int {
		left, err := os.ReadDir(p.Context().downloadDir)
		if err != nil {
			t.Fatal(err)
		}
		return len(left)
	}
	b := launchBrowser(t)
	p := pageOf(t, b)
	openAt(t, p, s.Prefix+"/empty.html")
	d := get(p)
	errorHas(t, d.Failure(testContext(t)), "download", "/file", "AcceptDownloads") // DO-003
	errorHas(t, d.SaveAs(testContext(t), filepath.Join(t.TempDir(), "x")), "AcceptDownloads")
	equal(t, "files", files(p), 0)

	p = pageOf(t, b, AcceptDownloads())
	openAt(t, p, s.Prefix+"/empty.html")
	d = get(p)
	if err := d.Failure(testContext(t)); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(t.TempDir(), "these", "are", "directories", "file") // DO-010
	if err := d.SaveAs(testContext(t), to); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(to); err != nil || string(got) != "Hello world" {
		t.Errorf("got %q, %v", got, err)
	}
	equal(t, "files", files(p), 1)
	d.Cancel() // it has ended, so nothing happens
	for range 2 {
		if err := d.Delete(testContext(t)); err != nil { // DO-018
			t.Error(err)
		}
	}
	equal(t, "files", files(p), 0)
	equal(t, "bytes that count", p.context.downloaded, 0)
	errorHas(t, d.SaveAs(testContext(t), to), "deleted") // DO-012
}

func TestCancelDownload(t *testing.T) {
	s := startServer(t)
	s.Handle("/endless", testserver.Route{Header: map[string]string{"Content-Type": "application/octet-stream"}, Body: "Hello world", Endless: true})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	d, err := p.Download(testContext(t), func(ctx context.Context) error { return p.Evaluate(ctx, "() => { location.href = '/endless' }", nil) })
	if err != nil {
		t.Fatal(err)
	}
	d.Cancel()
	errorHas(t, d.Failure(testContext(t)), "cancelled") // DO-027
	if err := d.Delete(testContext(t)); err != nil {
		t.Error(err)
	}
}

// Calls that are dropped are told of, also when their function gets no text.
func TestDroppedCallsAreTold(t *testing.T) {
	p := openPage(t)
	release := make(chan struct{})
	p.OnDialogClosed(func(*Dialog) { <-release })
	script[any](t, p, "() => { for (let i = 0; i < 1010; i++) alert(i) }")
	close(release)
	eventually(t, "the note", func() bool { p.browser.mu.Lock(); defer p.browser.mu.Unlock(); return p.remarks != "" })
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	errorHas(t, p.Locator("#nothing").Click(short), "dialogs were dropped")
}
