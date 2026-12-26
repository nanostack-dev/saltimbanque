package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func TestDialogs(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	var mu sync.Mutex
	var seen []string
	last := &Listener{}
	answer := func(fn func(*Dialog) error) {
		last.Stop()
		last = p.OnDialog(func(d *Dialog) error {
			mu.Lock()
			seen = append(seen, d.Type()+":"+d.Message()+":"+d.DefaultValue())
			mu.Unlock()
			equal(t, "page", d.Page(), p)
			return fn(d)
		})
	}
	answer(func(d *Dialog) error { return d.Accept() })
	script[any](t, p, "alert('yo')") // DI-001
	equal(t, "confirm accepted", script[bool](t, p, "confirm('sure?')"), true)
	equal(t, "default answer", script[string](t, p, "prompt('question?', 'yes.')"), "yes.")
	twice := make(chan error, 1)
	answer(func(d *Dialog) error { // DI-005
		err := d.Accept("answer!")
		twice <- d.Dismiss()
		return err
	})
	equal(t, "answer", script[string](t, p, "prompt('question?', 'yes.')"), "answer!")
	if err := <-twice; !errors.Is(err, ErrInvalid) {
		t.Errorf("the second answer: %v", err)
	}
	answer(func(d *Dialog) error { return d.Dismiss() })
	equal(t, "confirm dismissed", script[bool](t, p, "confirm('sure?')"), false)
	answer(func(*Dialog) error { return nil }) // no answer: dismissed when the function returns
	if v := script[*string](t, p, "prompt('question?')"); v != nil {
		t.Errorf("prompt gave %q", *v)
	}
	equal(t, "dialogs", len(seen), 6)
	equal(t, "first dialog", seen[0], "alert:yo:")
	equal(t, "prompt", seen[2], "prompt:question?:yes.")

	// The function may call the page: it does not run where events are handled.
	answer(func(d *Dialog) error {
		_ = p.URL()
		err := d.Accept()
		_, _ = p.Title(testContext(t))
		return err
	})
	equal(t, "confirm", script[bool](t, p, "confirm('x')"), true)
}

func TestDialogWithoutFunction(t *testing.T) {
	p := openPage(t)
	content(t, p, "<div onclick=\"window.r = prompt('123'); window.clicked = true\">Click me</div>") // DI-013
	pressCSS(t, p, "div")
	equal(t, "clicked", script[bool](t, p, "window.clicked && window.r === null"), true)
}

func TestDialogThatIsNeverAnswered(t *testing.T) {
	p := openPage(t)
	content(t, p, "<div onclick=\"alert('123')\">Click me</div>") // CL-106
	release := make(chan struct{})
	p.OnDialog(func(*Dialog) error { <-release; return nil })
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err := press(ctx, t, element(t, p.mainFrame(), "div")); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	close(release)
	equal(t, "page answers again", script[int](t, p, "1"), 1)
}

func TestDialogOfIframe(t *testing.T) {
	s := startServer(t)
	p := isolatedPage(t)
	openAt(t, p, s.Prefix+"/dynamic-oopif.html")
	count := make(chan string, 4)
	p.OnDialog(func(d *Dialog) error { count <- d.Message(); return d.Accept() })
	equal(t, "answer", frameEval[bool](t, p.frames()[1], "confirm('inside')"), true)
	equal(t, "message", <-count, "inside")
	equal(t, "announced once", len(count), 0)
}

func TestBeforeUnload(t *testing.T) {
	s := startServer(t)
	b := launchBrowser(t)
	open := func() *Page {
		p := pageOf(t, b)
		openAt(t, p, s.Prefix+"/beforeunload.html")
		// Only a page that was used may ask.
		pressCSS(t, p, "body")
		return p
	}
	p := open()
	openAt(t, p, s.Prefix+"/empty.html") // no function: accepted

	p = open()
	if err := p.Close(); err != nil { // BU-001: close does not ask
		t.Error(err)
	}

	p = open()
	p.OnDialog((*Dialog).Dismiss)
	_, err := p.Goto(testContext(t), s.Prefix+"/empty.html")
	if err == nil {
		t.Error("goto succeeded although the page refused")
	}
	equal(t, "still there", p.URL(), s.Prefix+"/beforeunload.html")
	for range 20 { // the page asks again at once: the browser must be ready for that
		for name, leave := range map[string]func() (*Response, error){
			"goto":   func() (*Response, error) { return p.Goto(testContext(t), s.Prefix+"/empty.html") },
			"reload": func() (*Response, error) { return p.Reload(testContext(t)) },
			"back":   func() (*Response, error) { return p.GoBack(testContext(t)) },
		} {
			_, err := p.Dialog(testContext(t), func(context.Context) error {
				_, err := leave()
				if !errors.Is(err, ErrNavigation) {
					t.Errorf("%s: %v", name, err)
				}
				return nil
			}, (*Dialog).Dismiss)
			if err != nil {
				t.Fatalf("%s after a refused navigation: %v", name, err)
			}
		}
	}
	// BU-007: a reload by script that is refused does not hold back the next step.
	script[any](t, p, "setTimeout(() => location.reload(), 0), 0")
	time.Sleep(50 * time.Millisecond)
	if err := p.settle(testContext(t)); err != nil {
		t.Error(err)
	}
	equal(t, "script runs", script[int](t, p, "2"), 2)

	p = open()
	p.OnDialog(func(*Dialog) error { time.Sleep(time.Minute); return nil })
	script[any](t, p, "setTimeout(() => location.reload(), 0), 0")
	eventually(t, "dialog", func() bool { p.browser.mu.Lock(); defer p.browser.mu.Unlock(); return p.dialog != nil })
	start := time.Now()
	if err := p.Close(); err != nil { // with an open dialog
		t.Error(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("close took %s", d)
	}
}

func popup(t *testing.T, p *Page, js string) *Page {
	t.Helper()
	child, err := p.Popup(testContext(t), func(ctx context.Context) error { return p.Evaluate(ctx, js, nil) })
	if err != nil {
		t.Fatal(err)
	}
	return child
}

func TestPopups(t *testing.T) {
	s := startServer(t)
	p := openPage(t, UserAgent("hey"), Locale("fr-CH"), Viewport(700, 500))
	openAt(t, p, s.Prefix+"/empty.html")
	child := popup(t, p, "window.child = window.open('about:blank'), 0")
	equal(t, "opener", script[bool](t, child, "!!window.opener"), true)
	equal(t, "user agent", script[string](t, child, "navigator.userAgent"), "hey") // PO-014
	equal(t, "size", script[int](t, child, "innerWidth"), 700)
	equal(t, "pages", len(p.Context().Pages()), 2)
	equal(t, "order", p.Context().Pages()[1], child)

	child = popup(t, p, "window.open('/title.html', '_blank', 'noopener,width=600,height=300'), 0") // PO-007
	if err := child.WaitForLoadState(testContext(t), Load); err != nil {
		t.Fatal(err)
	}
	equal(t, "address", child.URL(), s.Prefix+"/title.html")
	equal(t, "no opener", script[bool](t, child, "!!window.opener"), false)
	equal(t, "asked size", script[string](t, child, "innerWidth + 'x' + innerHeight"), "600x300")
	equal(t, "languages", script[string](t, child, "navigator.language"), "fr-CH")
	if err := child.Close(); err != nil {
		t.Error(err)
	}
	equal(t, "closed", child.Closed(), true)
	equal(t, "opener is open", p.Closed(), false)

	child = popup(t, p, "window.open('"+s.Cross+"/title.html'), 0") // another process
	if err := child.WaitForURL(testContext(t), "**/title.html"); err != nil {
		t.Error(err)
	}
	child = popup(t, p, "{ const w = window.open('about:blank'); w.close() }") // PO-003
	eventually(t, "closed at once", child.Closed)

	content(t, p, `<form target=_blank action="`+s.Prefix+`/title.html" method=post><input type=submit value=go></form><a target=_blank href="`+s.Prefix+`/one-style.html">yo</a>`)
	for _, css := range []string{"input", "a"} { // NA-069, PO-010
		child, err := p.Popup(testContext(t), func(ctx context.Context) error { return press(ctx, t, element(t, p.mainFrame(), css)) })
		if err != nil {
			t.Fatal(err)
		}
		if err := child.WaitForLoadState(testContext(t), Load); err != nil {
			t.Error(err)
		}
	}
	if err := p.Close(); err != nil { // with its context, so with all popups
		t.Error(err)
	}
	equal(t, "popup closed", child.Closed(), true)
}

func TestPopupDialog(t *testing.T) {
	p := openPage(t)
	seen := make(chan *Page, 1)
	child := popup(t, p, "{ const w = window.open(''); setTimeout(() => w.alert('hello'), 50); }") // PO-005
	child.OnDialog(func(d *Dialog) error { seen <- d.page; return d.Accept() })
	select {
	case at := <-seen:
		equal(t, "page of the dialog", at, child)
	case <-time.After(5 * time.Second):
		t.Error("no dialog")
	}
	p2 := popup(t, p, "window.open('').alert('at once'), 0")
	equal(t, "script runs", script[int](t, p2, "1"), 1)
}

// A sandbox refuses the popup, and its size is not that of the next one.
func TestSizeOfARefusedPopup(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	content(t, p, `<iframe sandbox=allow-scripts srcdoc="<button onclick=&quot;window.open('/title.html', '_blank', 'width=300,height=200')&quot;>b</button>"></iframe>`)
	do(t, p.FrameLocator("iframe").Locator("button").Click(testContext(t)))
	for i := range 5 {
		want := 400 + 20*i
		child := popup(t, p, fmt.Sprintf("() => { window.open('/title.html', '_blank', 'width=%d,height=300') }", want))
		equal(t, "width", script[int](t, child, "innerWidth"), want)
	}
	// Two at once, each with its own size.
	var both sync.WaitGroup
	both.Add(2)
	var mu sync.Mutex
	var widths []int
	p.OnPopup(func(c *Page) {
		defer both.Done()
		width := script[int](t, c, "innerWidth")
		mu.Lock()
		defer mu.Unlock()
		widths = append(widths, width)
	})
	script[any](t, p, "() => { window.open('/title.html', '_blank', 'width=500,height=300'); window.open('/title.html', '_blank', 'width=600,height=300') }")
	both.Wait()
	slices.Sort(widths)
	equal(t, "widths", fmt.Sprint(widths), "[500 600]")
}

func TestPopupMissing(t *testing.T) {
	p := openPage(t)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err := p.Popup(ctx, func(context.Context) error { return nil })
	errorHas(t, err, "popup", "did not start a popup", "timed out")
	want := errors.New("own error")
	if _, err := p.Popup(testContext(t), func(context.Context) error { return want }); !errors.Is(err, want) {
		t.Errorf("got %v", err)
	}
	go func() { time.Sleep(50 * time.Millisecond); _ = p.Close() }()
	if _, err := p.Popup(testContext(t), func(context.Context) error { return nil }); !errors.Is(err, ErrClosed) {
		t.Errorf("page closed while waiting: %v", err)
	}
	if _, err := p.Popup(testContext(t), func(context.Context) error { return nil }); !errors.Is(err, ErrClosed) {
		t.Errorf("popup of a closed page: %v", err)
	}
}

func TestTooManyPopups(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, "() => { window.opened = []; for (let i = 0; i < 80; i++) opened.push(window.open('/title.html', '_blank', i % 2 ? 'noopener' : '')) }")
	eventually(t, "the first popups are there", func() bool { return len(p.Context().Pages()) == maxPages })
	equal(t, "the page works", script[int](t, p, "1"), 1)
	_, err := p.Popup(testContext(t), func(ctx context.Context) error {
		return p.Evaluate(ctx, "() => { window.open('/title.html', '_blank', 'width=300,height=200') }", nil)
	})
	errorHas(t, err, "popup", "50 open pages")
	reachable := 0 // popups that are open, without those of noopener
	for _, q := range p.Context().Pages() {
		if script[bool](t, q, "opener !== null") {
			reachable++
		}
	}
	eventually(t, "the others are closed", func() bool { return script[int](t, p, "opened.filter(w => w && !w.closed).length") == reachable })

	if _, err := p.Context().NewPage(testContext(t)); err != nil {
		t.Errorf("the program itself may open more: %v", err)
	}
	for _, q := range p.Context().Pages()[1:20] {
		if err := q.Close(); err != nil {
			t.Error(err)
		}
	}
	child := popup(t, p, "() => { window.open('/title.html', '_blank', 'width=99999,height=99999') }")
	equal(t, "a size that is too large", script[string](t, child, "innerWidth + 'x' + innerHeight"), "1280x720")
}

func readDownload(t *testing.T, d *Download) string {
	t.Helper()
	f, err := d.Open(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDownloads(t *testing.T) {
	s := startServer(t)
	file := map[string]string{"Content-Type": "application/octet-stream", "Content-Disposition": "attachment"}
	s.Handle("/download", testserver.Route{Header: file, Body: "Hello world"})
	s.Handle("/evil", testserver.Route{Header: map[string]string{"Content-Type": "application/octet-stream", "Content-Disposition": `attachment; filename="..\\..\\evil.sh"`}, Body: "x"})
	p := openPage(t)

	_, err := p.Goto(testContext(t), s.Prefix+"/download") // DO-001
	errorHas(t, err, "the address is a download")
	equal(t, "URL", p.URL(), "about:blank")
	// The browser announces that file late. It is not the one of the next call.
	short, cancel := context.WithTimeout(testContext(t), 300*time.Millisecond)
	if d, err := p.Download(short, func(context.Context) error { return nil }); err == nil {
		t.Errorf("Download returned the earlier %s", d.URL())
	}
	cancel()
	d, err := p.Download(testContext(t), func(ctx context.Context) error {
		_, err := p.Goto(ctx, s.Prefix+"/download")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "content", readDownload(t, d), "Hello world")
	equal(t, "address", d.URL(), s.Prefix+"/download")

	openAt(t, p, s.Prefix+"/empty.html")
	for _, c := range []struct{ html, name string }{
		{"<a href=/download download=foo.zip>d</a>", "foo.zip"}, // DO-006
		{"<a target=_blank href=/download>d</a>", "download"},   // DO-017
		{"<a href=/evil>d</a>", "_.._evil.sh"},                  // Chromium has replaced the separators
		{"<a download='a b.txt' href='data:text/plain,abc'>d</a>", "a b.txt"},
		{"<a download=blob.txt id=b>d</a><script></script>", "blob.txt"},
	} {
		script[any](t, p, "html => { document.body.innerHTML = html; const b = document.querySelector('#b'); if (b) b.href = URL.createObjectURL(new Blob(['xyz'])); return 0 }", c.html)
		d, err := p.Download(testContext(t), func(ctx context.Context) error { return press(ctx, t, element(t, p.mainFrame(), "a")) })
		if err != nil {
			t.Fatalf("%s: %v", c.html, err)
		}
		equal(t, "name", d.SuggestedName(), c.name)
		to := filepath.Join(t.TempDir(), "copy")
		if err := d.SaveAs(testContext(t), to); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(to); err != nil || info.Size() == 0 {
			t.Errorf("%s: %v, %v", c.html, info, err)
		}
	}
	equal(t, "the tab of a download is not a page", len(p.Context().Pages()), 1)
	eventually(t, "it is closed", func() bool { p.browser.mu.Lock(); defer p.browser.mu.Unlock(); return len(p.context.pages) == 1 })
	left, _ := os.ReadDir(p.Context().downloadDir)
	if len(left) == 0 {
		t.Error("no files in the download directory")
	}
	if err := p.Close(); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(p.Context().downloadDir); !os.IsNotExist(err) {
		t.Errorf("the directory stays: %v", err)
	}
}

// What nobody asked for is not kept on the disk, whatever the page does.
func TestRefusedDownloads(t *testing.T) {
	s := startServer(t)
	s.Handle("/small", testserver.Route{Header: map[string]string{"Content-Type": "application/octet-stream"}, Body: "Hello world"})
	s.Handle("/endless", testserver.Route{Header: map[string]string{"Content-Type": "application/octet-stream"}, Body: "Hello world", Endless: true})
	p := openPage(t)
	refused := make(chan string, 100)
	p.OnDownload(func(d *Download) {
		err := d.Failure(testContext(t))
		if err == nil || !strings.Contains(err.Error(), "AcceptDownloads") { // a wanted one
			return
		}
		refused <- d.SuggestedName() + " " + strings.TrimPrefix(d.URL(), s.Prefix)
	})
	b := p.browser
	for what, js := range map[string]string{
		"iframe":  "() => { document.body.append(Object.assign(document.createElement('iframe'), { src: '/small' })) }",
		"link":    "() => { Object.assign(document.createElement('a'), { href: '/small', download: 'small' }).click() }",
		"address": "() => { location.href = '/small' }",
		"tab":     "() => { window.open('/small') }",
		"endless": "() => { document.body.append(Object.assign(document.createElement('iframe'), { src: '/endless' })) }",
	} {
		openAt(t, p, s.Prefix+"/empty.html")
		script[any](t, p, js)
		want := "small /small"
		if what == "endless" {
			want = "endless /endless"
		}
		select {
		case got := <-refused:
			equal(t, what, got, want)
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: not reported", what)
		}
	}
	left := func() int {
		files, err := os.ReadDir(p.Context().downloadDir)
		if err != nil {
			t.Fatal(err)
		}
		return len(files)
	}
	// An iframe that is gone when its download begins: Chromium tells nobody.
	flood := `() => { for (let i = 0; i < 40; i++) {
		const f = Object.assign(document.createElement('iframe'), { src: (i % 2 ? '/small?' : '/endless?') + i });
		document.body.append(f);
		setTimeout(() => f.remove(), i);
	} }`
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, flood)
	time.Sleep(300 * time.Millisecond)
	equal(t, "files while nobody waits", left(), 0)
	// The same while a download that the program wants runs.
	want := func(path string) *Download {
		d, err := p.Download(testContext(t), func(ctx context.Context) error {
			return p.Evaluate(ctx, "path => { location.href = path }", nil, path)
		})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	want("/endless")
	script[any](t, p, flood)
	time.Sleep(300 * time.Millisecond)
	eventually(t, "only the wanted file is left", func() bool { return left() == 1 })
	openAt(t, p, s.Prefix+"/empty.html")
	equal(t, "a wanted one", readDownload(t, want("/small")), "Hello world")
	eventually(t, "no tab is left", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(p.context.pages) == 1 })

}

func TestMaxDownload(t *testing.T) {
	s := startServer(t)
	stream := map[string]string{"Content-Type": "application/octet-stream"}
	s.Handle("/fits", testserver.Route{Header: stream, Body: strings.Repeat("x", 1000)})
	s.Handle("/large", testserver.Route{Header: stream, Body: strings.Repeat("x", 1001)})
	s.Handle("/endless", testserver.Route{Header: stream, Body: strings.Repeat("x", 100_000), Endless: true}) // tells no length
	p := openPage(t, MaxDownload(1000))
	openAt(t, p, s.Prefix+"/empty.html")
	get := func(path string) error {
		d, err := p.Download(testContext(t), func(ctx context.Context) error {
			return p.Evaluate(ctx, "path => { location.href = path }", nil, path)
		})
		if err != nil {
			t.Fatal(err)
		}
		f, err := d.Open(testContext(t))
		if err == nil {
			err = f.Close()
		}
		return err
	}
	for _, path := range []string{"/large", "/endless"} {
		errorHas(t, get(path), "download", path, "larger than 1000 bytes", "MaxDownload")
	}
	for range downloadsPerContext {
		if err := get("/fits"); err != nil {
			t.Fatal(err)
		}
	}
	errorHas(t, get("/fits"), "all files of the context", "MaxDownload")
	eventually(t, "only the files that fit are left", func() bool {
		left, err := os.ReadDir(p.Context().downloadDir)
		return err == nil && len(left) == downloadsPerContext
	})
	if _, err := p.browser.NewContext(testContext(t), MaxDownload(0)); !errors.Is(err, ErrInvalid) {
		t.Errorf("a limit of zero: %v", err)
	}
}

// The browser announces the file of a download link after the click. It is not the one of
// the next call.
func TestDownloadOfAnEarlierClick(t *testing.T) {
	s := startServer(t)
	s.Handle("/file", testserver.Route{Header: map[string]string{"Content-Type": "application/octet-stream"}, Body: "x", Delay: 30 * time.Millisecond})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	content(t, p, `<a href=/file download=one>first</a> <a href=/file download=two>second</a>`)
	for range 4 { // Chromium allows ten in a second
		do(t, p.GetByText("first").Click(testContext(t)))
		d, err := p.Download(testContext(t), func(ctx context.Context) error { return p.GetByText("second").Click(ctx) })
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "name", d.SuggestedName(), "two")
	}
}

func TestDownloadCutByClose(t *testing.T) {
	s := startServer(t)
	s.Handle("/endless", testserver.Route{Header: map[string]string{"Content-Type": "application/octet-stream"}, Body: "Hello world", Endless: true})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, "document.body.innerHTML = '<a href=/endless>d</a>', 0")
	d, err := p.Download(testContext(t), func(ctx context.Context) error { return press(ctx, t, element(t, p.mainFrame(), "a")) }) // DO-024
	if err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = d.Open(short)
	errorHas(t, err, "did not finish")
	result := make(chan error, 1)
	go func() { result <- d.SaveAs(testContext(t), filepath.Join(t.TempDir(), "x")) }()
	time.Sleep(20 * time.Millisecond)
	if err := p.Close(); err != nil {
		t.Error(err)
	}
	select {
	case err := <-result:
		if err == nil {
			t.Error("a download that was cut has no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hangs")
	}
}

func TestSafeFileName(t *testing.T) {
	for in, want := range map[string]string{
		"a.txt": "a.txt", "../../etc/passwd": "passwd", `C:\x\y.exe`: "y.exe", "..": "download", "": "download", "/": "download", "a\x00b": "a_b", "c:d": "c_d", "été.pdf": "été.pdf",
	} {
		equal(t, in, safeFileName(in), want)
	}
}

func TestConsole(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	var mu sync.Mutex
	var texts []string
	p.OnConsole(func(m ConsoleMessage) {
		// Calling the page from here must work.
		if err := p.Evaluate(testContext(t), "1", nil); err != nil && !errors.Is(err, ErrNavigation) {
			t.Error(err)
		}
		mu.Lock()
		defer mu.Unlock()
		texts = append(texts, m.Type+" "+m.Text)
		if m.Text == "located" {
			equal(t, "address", m.URL, s.Prefix+"/log.html")
			equal(t, "line", m.Line, 2)
		}
	})
	s.Handle("/log.html", testserver.Route{Header: htmlHeader, Body: `<script>
console.log('located');
console.log('hello', 5, {foo: 'bar'}, [1, 2], null, undefined, true, NaN);
console.warn('careful'); console.error(new Error('oops').message);
console.debug('fine');
new Worker(URL.createObjectURL(new Blob(['console.log("from worker")'])));
</script><img src="/nothing.png">`})
	openAt(t, p, s.Prefix+"/log.html")
	want := []string{"log located", "log hello 5 {foo: bar} [1, 2] null undefined true NaN", "warning careful", "error oops", "debug fine", "log from worker"}
	eventually(t, "all messages", func() bool { mu.Lock(); defer mu.Unlock(); return len(texts) >= len(want)+1 })
	mu.Lock()
	defer mu.Unlock()
	for _, w := range want {
		if !slices.Contains(texts, w) {
			t.Errorf("no %q in %q", w, texts)
		}
	}
	if !slices.IsSortedFunc(texts[:5], func(a, b string) int { return slices.Index(want, a) - slices.Index(want, b) }) {
		t.Errorf("order: %q", texts)
	}
	if !slices.ContainsFunc(texts, func(s string) bool { return strings.Contains(s, "404") }) {
		t.Errorf("the failed image is missing: %q", texts)
	}
}

func TestPageErrors(t *testing.T) {
	p := openPage(t)
	errs := make(chan string, 10)
	p.OnPageError(func(e PageError) {
		if e.Name != "" {
			e.Message = e.Name + ": " + e.Message
		}
		errs <- e.Message
	})
	for js, want := range map[string]string{
		"setTimeout(() => { throw new TypeError('late') }), 0": "TypeError: late",
		"Promise.reject(new Error('sad :(')), 0":               "Error: sad :(", // ER-010
		"setTimeout(() => { throw 'plain' }), 0":               "plain",
		"setTimeout(() => { nothing.here }), 0":                "ReferenceError: nothing is not defined",
	} {
		script[any](t, p, js)
		select {
		case got := <-errs:
			equal(t, "message", got, want)
		case <-time.After(5 * time.Second):
			t.Errorf("no error for %s", js)
		}
	}
}

// A page that writes faster than the function reads costs a bounded amount of
// memory, and the function learns how many messages it missed.
func TestConsoleFlood(t *testing.T) {
	p := openPage(t)
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	messages, errs := make(chan ConsoleMessage, 5000), make(chan string, 5000)
	first := p.OnConsole(func(m ConsoleMessage) { <-release; messages <- m })
	p.OnPageError(func(e PageError) { <-release; errs <- e.Message })
	waiting := func() (n, bytes int) {
		q := &p.callbacks
		q.mu.Lock()
		defer q.mu.Unlock()
		return len(q.pending), q.bytes
	}
	next := func() ConsoleMessage {
		select {
		case m := <-messages:
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("no message")
		}
		return ConsoleMessage{}
	}

	script[any](t, p, "() => { console.log('x'.repeat(1e6) + 'é'); console.log('\u00e9'.repeat(1e6)) }") // cut in one and in the middle of a character
	script[any](t, p, "() => { for (let i = 0; i < 300; i++) console.log('x'.repeat(1e5)) }")
	script[any](t, p, "() => { setTimeout(() => { throw 'late' }) }")
	eventually(t, "the error is counted", func() bool {
		p.callbacks.mu.Lock()
		defer p.callbacks.mu.Unlock()
		return p.callbacks.missed[errorCalls] == 1
	})
	n, bytes := waiting()
	if bytes > maxCallbackBytes || n > maxCallbackBytes/maxCallbackText {
		t.Errorf("%d messages with %d bytes wait", n, bytes)
	}
	once.Do(func() { close(release) })
	total := 0
	for m := next(); m.Type == "log"; m = next() {
		if len(m.Text) > maxCallbackText || !utf8.ValidString(m.Text) {
			t.Errorf("a text of %d bytes", len(m.Text))
		}
		total++
	}
	equal(t, "messages before the note", total, n+1) // one was with the function
	equal(t, "note about the error", <-errs, "1 errors were dropped: the page made more than can wait for a function")

	script[any](t, p, "() => { console.log('again') }")
	equal(t, "the queue works again", next().Text, "again")

	// One message that is too long for the protocol client. The page goes on.
	script[any](t, p, "() => { const s = 'x'.repeat(1e7); console.log(s, s, s) }")
	equal(t, "note", next(), ConsoleMessage{Type: "warning", Text: "1 messages were dropped: the page made more than can wait for a function", Page: p})
	equal(t, "the page answers", script[int](t, p, "1"), 1)

	first.Stop()
	p.OnConsole(func(m ConsoleMessage) { time.Sleep(time.Millisecond); messages <- m })
	script[any](t, p, "() => { for (let i = 0; i < 4000; i++) console.log(i) }")
	for total = 0; total < 4000; {
		n := 1
		if m := next(); m.Type != "log" {
			if _, err := fmt.Sscan(m.Text, &n); err != nil {
				t.Fatal(m)
			}
		}
		total += n
	}
	equal(t, "seen and lost", total, 4000)
}

// An answer that is too long to keep is an error, and the page works on.
func TestAnswerTooLong(t *testing.T) {
	p := openPage(t)
	err := p.Evaluate(testContext(t), "() => 'x'.repeat(1.5e8)", new(string))
	errorHas(t, err, "evaluate", "longer than 140 MiB")
	equal(t, "the page works", script[int](t, p, "1"), 1)
}

// The browser keeps every logged object until we release it, and the last 1,000
// also for a client that comes later.
func TestLoggedObjectsAreReleased(t *testing.T) {
	b := launchBrowser(t, WithChromium(ChromiumOptions{Args: []string{"--js-flags=--expose-gc"}}))
	for name, report := range map[string]string{
		"console": "for (let i = 0; i < 1200; i++) console.log(i ? {} : first)",
		"errors":  "for (let i = 0; i < 1200; i++) setTimeout(o => { throw o }, 0, i ? {} : first)",
	} {
		work := "() => new Promise(done => { let first = { data: 1 }; const ref = new WeakRef(first); " + report + `; first = null;
			const look = () => { gc(); ref.deref() ? setTimeout(look, 10) : done(true) }; setTimeout(look, 10) })`
		p := pageOf(t, b)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		if err := p.Evaluate(ctx, work, nil); err != nil {
			t.Errorf("%s of a page: %v", name, err)
		}
		inWorker := "work => new Promise(done => { new Worker(URL.createObjectURL(new Blob(['(' + work + ')().then(postMessage)']))).onmessage = done })"
		if err := p.Evaluate(ctx, inWorker, nil, work); err != nil {
			t.Errorf("%s of a worker: %v", name, err)
		}
		cancel()
	}
}

// Chromium refuses the answer to a dialog that opens while the next document commits.
// When both documents share a process, the page never answers again.
func TestDialogWhileThePageIsLeft(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	b := launchBrowser(t)
	const alerts = "() => { for (let i = 0; i < 20; i++) setTimeout(() => alert('session'), i) }"
	leave := func(to string) (*Page, error) {
		p := pageOf(t, b)
		openAt(t, p, s.Prefix+"/title.html")
		script[any](t, p, alerts)
		_, err := p.Goto(testContext(t), to)
		return p, err
	}
	stuck := false
	for i := 0; i < 20 && !stuck; i++ { // nearly always the first one
		p, err := leave(s.Prefix + "/empty.html")
		if stuck = err != nil; stuck {
			errorHas(t, err, "goto", "page crashed", "a dialog (alert) opened while the page was left", "open a new page")
			err = p.Evaluate(testContext(t), "1", nil)
			errorHas(t, err, "evaluate", "page crashed", "a dialog (alert)")
		}
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	}
	equal(t, "a page got stuck", stuck, true)
	// A later navigation that ends without a document does not hide it. With full
	// Chromium that navigation frees the page.
	for stuck = false; !stuck; {
		p := pageOf(t, b)
		openAt(t, p, s.Prefix+"/title.html")
		script[any](t, p, alerts)
		short, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		_, err := p.Goto(short, s.Prefix+"/empty.html")
		cancel()
		if stuck = err != nil; stuck {
			_, err = p.Goto(testContext(t), s.Prefix+"/favicon.ico") // status 204
			errorHas(t, err, "goto")
			if err = p.Evaluate(testContext(t), "1", nil); errors.Is(err, context.DeadlineExceeded) {
				t.Error(err)
			}
		}
	}
	// Another process shows its document all the same, and the page goes on.
	var pages []*Page
	for range 5 {
		p, err := leave(s.Cross + "/empty.html")
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, p)
	}
	time.Sleep(2500 * time.Millisecond) // a page that is stuck has ended by then
	for _, p := range pages {
		equal(t, "a page of another process", script[int](t, p, "1"), 1)
	}
}

// The first click opens a page that the browser shows late. The page of the second
// click is the one that is asked for.
func TestPopupOfAnEarlierClick(t *testing.T) {
	s := startServer(t)
	s.Handle("/file", testserver.Route{Header: map[string]string{"Content-Type": "application/octet-stream"}, Body: "Hello world"})
	p := openPage(t)
	click := func(css string) func(context.Context) error {
		return func(ctx context.Context) error { return p.Locator(css).Click(ctx) }
	}
	for range 10 {
		openAt(t, p, s.Prefix+"/empty.html")
		script[any](t, p, "() => { document.body.innerHTML = '<a id=a href=/empty.html?a target=_blank>a</a> <a id=b href=/empty.html?b target=_blank>b</a> <a id=c href=/file?c target=_blank>c</a> <a id=d href=/file?d target=_blank>d</a>' }")
		if err := p.Locator("#a").Click(testContext(t)); err != nil {
			t.Fatal(err)
		}
		child, err := p.Popup(testContext(t), click("#b"))
		if err != nil {
			t.Fatal(err)
		}
		if err := child.WaitForURL(testContext(t), "**/empty.html?b"); err != nil {
			t.Error(err)
		}
		if err := p.Locator("#c").Click(testContext(t)); err != nil {
			t.Fatal(err)
		}
		d, err := p.Download(testContext(t), click("#d"))
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "file", d.URL(), s.Prefix+"/file?d")
		eventually(t, "both pages are there", func() bool { return len(p.Context().Pages()) == 3 })
		for _, o := range p.Context().Pages()[1:] {
			if err := o.Close(); err != nil {
				t.Error(err)
			}
		}
	}
}
