package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

var htmlHeader = map[string]string{"Content-Type": "text/html"}

// processes counts the iframes that live in their own process.
func processes(p *Page) int {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	n := 0
	for _, f := range p.frameIDs {
		if f != p.main && f.ownViewport {
			n++
		}
	}
	return n
}

func frameAt(t *testing.T, p *Page, end string) *Frame {
	t.Helper()
	var found *Frame
	err := p.await(testContext(t), func() bool {
		for _, f := range p.main.subtree() {
			if strings.HasSuffix(f.url, end) && f.loaded {
				found = f
				return true
			}
		}
		return false
	})
	if err != nil {
		t.Fatalf("frame %s: %v", end, err)
	}
	return found
}

func frameEval[T any](t *testing.T, f *Frame, js string) T {
	t.Helper()
	var v T
	if err := f.eval(testContext(t), mainWorld, js, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestFrameTree(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/frames/nested-frames.html")
	equal(t, "frames", len(p.frames()), 5)
	for _, f := range p.frames() {
		equal(t, "address", frameEval[string](t, f, "location.href"), f.currentURL())
	}
	equal(t, "name", frameAt(t, p, "/two-frames.html").name, "2frames")
	openAt(t, p, s.Prefix+"/empty.html")
	equal(t, "frames after navigation", len(p.frames()), 1)

	script[any](t, p, "document.body.innerHTML = '<iframe></iframe>', 0")
	eventually(t, "an iframe without address", func() bool { return len(p.frames()) == 2 })
	equal(t, "its address", frameEval[string](t, p.frames()[1], "location.href"), "about:blank")
	child := p.frames()[1]
	script[any](t, p, "document.querySelector('iframe').remove(), 0")
	eventually(t, "it is gone", func() bool { return len(p.frames()) == 1 })
	if err := child.eval(testContext(t), utilityWorld, "1", nil); !errors.Is(err, errFrameGone) {
		t.Errorf("script in a removed frame: %v", err)
	}
}

func TestOtherProcess(t *testing.T) {
	s := startServer(t)
	p := isolatedPage(t)
	openAt(t, p, s.Prefix+"/dynamic-oopif.html") // OO-001
	equal(t, "processes", processes(p), 1)
	equal(t, "frames", len(p.frames()), 2)
	f := p.frames()[1]
	equal(t, "address", frameEval[string](t, f, "location.href"), s.Cross+"/grid.html")

	// OO-005: remote, local, remote. The frame object stays.
	for range 5 {
		script[any](t, p, "goLocal(), 0")
		eventually(t, "local", func() bool { return processes(p) == 0 && f.currentURL() == s.Prefix+"/grid.html" })
		equal(t, "address", evalWhenStable(t, f, "location.href"), s.Prefix+"/grid.html")
		script[any](t, p, "goRemote(), 0")
		eventually(t, "remote", func() bool { return processes(p) == 1 && f.currentURL() == s.Cross+"/grid.html" })
		equal(t, "address", evalWhenStable(t, f, "location.href"), s.Cross+"/grid.html")
		equal(t, "same frame", p.frames()[1], f)
	}

	script[any](t, p, "document.querySelector('iframe').remove(), 0") // OO-002
	eventually(t, "removed", func() bool { return processes(p) == 0 && len(p.frames()) == 1 })
}

// evalWhenStable reads in the isolated world, again while the document changes.
func evalWhenStable(t *testing.T, f *Frame, js string) string {
	t.Helper()
	ctx := testContext(t)
	for {
		var v string
		err := f.eval(ctx, utilityWorld, js, &v)
		if err == nil {
			return v
		}
		if !retriable(err) || pause(ctx, retryPause) != nil {
			t.Fatal(err)
		}
	}
}

func TestOtherProcessRemovedAtOnce(t *testing.T) {
	s := startServer(t)
	p := isolatedPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, `async url => {
		for (let delay = 0; delay < 20; delay += 0.5) {
			const iframe = document.createElement('iframe');
			iframe.src = url;
			document.body.appendChild(iframe);
			await new Promise(f => setTimeout(f, 0));
			const start = performance.now();
			while (performance.now() - start < delay) {}
			iframe.remove();
		}
	}`, s.Cross+"/grid.html") // OO-030
	eventually(t, "no ghost frame", func() bool { return len(p.frames()) == 1 && processes(p) == 0 })
	openAt(t, p, s.Prefix+"/dynamic-oopif.html")
	equal(t, "frames", len(p.frames()), 2)
}

func TestFrameGoto(t *testing.T) {
	s := startServer(t)
	p := isolatedPage(t)
	openAt(t, p, s.Prefix+"/frames/one-frame.html") // OO-027
	f := p.frames()[1]
	for _, base := range []string{s.Cross, s.Prefix, s.Cross} {
		res, err := f.goTo(testContext(t), base+"/grid.html", "", Load)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "response", res.URL(), base+"/grid.html")
		equal(t, "address", evalWhenStable(t, f, "location.href"), base+"/grid.html")
		equal(t, "frames", len(p.frames()), 2)
	}
}

func TestNestedProcesses(t *testing.T) {
	s := startServer(t)
	s.Handle("/top.html", testserver.Route{Header: htmlHeader, Body: "<iframe src='" + s.Cross + "/b.html'></iframe>"})
	s.Handle("/b.html", testserver.Route{Header: htmlHeader, Body: "<iframe src='/c.html'></iframe>"})
	s.Handle("/c.html", testserver.Route{Header: htmlHeader, Body: "<iframe src='" + s.Prefix + "/d.html'></iframe><iframe sandbox='allow-scripts' srcdoc='<p>D</p>'></iframe>"})
	s.Handle("/d.html", testserver.Route{Header: htmlHeader, Body: "<script>new Worker(URL.createObjectURL(new Blob(['postMessage(1)']))).onmessage = () => { window.worker = 1 }</script>"})
	p := isolatedPage(t)
	for range 3 {
		openAt(t, p, s.Prefix+"/top.html")
		equal(t, "frames", len(p.frames()), 5)
		for _, f := range p.frames() {
			equal(t, "address", frameEval[string](t, f, "location.href"), f.currentURL())
		}
		d := frameAt(t, p, "/d.html")
		eventually(t, "the worker of a nested process runs", func() bool { return frameEval[int](t, d, "window.worker || 0") == 1 })
		openAt(t, p, s.Cross+"/empty.html")
		equal(t, "frames", len(p.frames()), 1)
	}
}

func TestStalledFrame(t *testing.T) {
	s := startServer(t)
	s.Handle("/stall.html", testserver.Route{Stall: true})
	s.Handle("/two.html", testserver.Route{Header: htmlHeader, Body: "<iframe src=/title.html></iframe><iframe src=/stall.html></iframe>"})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/two.html", Until(DOMContentLoaded))
	f := frameAt(t, p, "/title.html") // LO-050
	if err := f.eval(testContext(t), utilityWorld, "1", nil); err != nil {
		t.Error(err)
	}
	if err := p.settle(testContext(t)); err != nil {
		t.Error("a stalled iframe holds back the page:", err)
	}
	if _, err := p.Screenshot(testContext(t)); err != nil { // SS-047
		t.Error(err)
	}
}

func TestContentFrameAndOwner(t *testing.T) {
	s := startServer(t)
	p := isolatedPage(t)
	openAt(t, p, s.Prefix+"/dynamic-oopif.html")
	ctx := testContext(t)
	el := element(t, p.mainFrame(), "iframe")
	f, err := el.contentFrame(ctx)
	if err != nil || f != p.frames()[1] {
		t.Fatalf("content frame %v, %v", f, err)
	}
	if none, err := element(t, p.mainFrame(), "body").contentFrame(ctx); none != nil || err != nil {
		t.Errorf("content frame of body: %v, %v", none, err)
	}
	owner, err := f.owner(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var same bool
	if err := owner.call(ctx, "function(o) { return this === o }", &same, el); err != nil || !same {
		t.Errorf("owner is another element (%v)", err)
	}
	inMain, err := el.adopt(ctx, mainWorld)
	if err != nil {
		t.Fatal(err)
	}
	script[any](t, p, "document.querySelector('iframe').mark = 3, 0")
	var mark int
	if err := inMain.call(ctx, "function() { return this.mark }", &mark); err != nil || mark != 3 {
		t.Errorf("mark %d, %v", mark, err)
	}
	// Each node gets a mark of ours. That of a child is not the one of its parent.
	body, err := element(t, p.mainFrame(), "body").adopt(ctx, mainWorld)
	if err != nil {
		t.Fatal(err)
	}
	if err := body.call(ctx, "function(o) { return this === document.body && this.contains(o) }", &same, inMain); err != nil || !same {
		t.Errorf("body is another element (%v)", err)
	}
	if err := el.call(ctx, "function(o) {}", nil, inMain); err == nil || retriable(err) {
		t.Errorf("handles of two worlds in one call: %v", err)
	}
}

func TestFrameVisible(t *testing.T) {
	s := startServer(t)
	p := isolatedPage(t)
	openAt(t, p, s.Prefix+"/dynamic-oopif.html")
	f := p.frames()[1]
	for style, want := range map[string]bool{"": true, "visibility:hidden": false, "display:none": false, "opacity:0": true, "width:0": false} {
		script[any](t, p, "s => { document.querySelector('iframe').style = s; return 0 }", style)
		got, err := f.visible(testContext(t))
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "visible with "+style, got, want)
	}
}

// A click must land on a button inside iframes with borders, padding and
// transforms, in one process or several. Playwright 1.66.1 misses these when the
// iframe has its own process.
func TestPointsThroughFrames(t *testing.T) {
	s := startServer(t)
	s.Handle("/target.html", testserver.Route{Header: htmlHeader, Body: `<body style="margin:0;height:3000px">
		<button style="position:absolute;left:170px;top:90px;width:12px;height:10px;padding:0;border:0" onclick="window.hit = [event.clientX, event.clientY]"></button>`})
	inner := func(base string) string {
		return `<body style="margin:0"><iframe src="` + base + `/target.html" style="margin:15px 0 0 7px;border:9px solid red;padding:5px 11px;width:260px;height:150px"></iframe>`
	}
	s.Handle("/same.html", testserver.Route{Header: htmlHeader, Body: inner("")})
	s.Handle("/cross.html", testserver.Route{Header: htmlHeader, Body: inner(s.Prefix)})
	styles := map[string]string{
		"plain":       "",
		"border":      "border:20px solid blue;padding:13px 4px 6px 30px;box-sizing:content-box",
		"border box":  "border:20px solid blue;padding:10px;box-sizing:border-box",
		"scaled":      "border:8px solid blue;transform:scale(.5)",
		"stretched":   "transform:scale(1.4, .8) translate(40px, 30px);transform-origin:0 0",
		"rotated":     "border:3px solid blue;transform:rotate(30deg) scale(.7)",
		"skewed":      "transform:skewX(20deg);transform-origin:0 0",
		"fractional":  "margin:10.3px 0 0 20.7px;width:400.5px",
		"scrolled to": "margin-top:1500px;border:5px solid",
	}
	b := launchBrowser(t, WithChromium(ChromiumOptions{Args: []string{"--site-per-process"}}))
	for name, style := range styles {
		for _, path := range []string{"/target.html", "/same.html", "/cross.html"} {
			for _, base := range []string{s.Prefix, s.Cross} {
				t.Run(name+path+" "+strings.Split(base, ":")[1], func(t *testing.T) {
					t.Parallel()
					p := pageOf(t, b)
					openAt(t, p, s.Prefix+"/empty.html")
					script[any](t, p, `(src, style) => new Promise(done => {
						const f = document.createElement('iframe');
						f.style = 'width:420px;height:300px;' + style;
						f.src = src;
						f.onload = () => done(0);
						document.body.append(f);
					})`, base+path, style)
					checkHit(t, frameAt(t, p, "/target.html"))
				})
			}
		}
	}
}

func checkHit(t *testing.T, f *Frame) {
	t.Helper()
	ctx := testContext(t)
	p := f.page
	button := element(t, f, "button")
	// A new iframe in its own process has no layout for some milliseconds.
	err := button.scrollIntoView(ctx)
	for errors.Is(err, errNoLayout) && ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
		err = button.scrollIntoView(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	at := center(t, button)
	err = p.clickAt(ctx, f, at, "left", 1, 0)
	for errors.Is(err, errNotRouted) && ctx.Err() == nil { // nothing was pressed: a busy browser learns late of the iframe
		at = center(t, button)
		err = p.clickAt(ctx, f, at, "left", 1, 0)
	}
	if err != nil {
		t.Fatal(err)
	}
	hit := frameEval[[]float64](t, f, "window.hit || null")
	if hit == nil {
		t.Fatalf("the click at %v missed", at)
	}
	m, err := f.mapping(ctx)
	if err != nil {
		t.Fatal(err)
	}
	local := m.fromMain(at)
	if math.Abs(local.X-hit[0]) > 1.5 || math.Abs(local.Y-hit[1]) > 1.5 {
		t.Errorf("the page saw the click at %v, the mapping says %v", hit, local)
	}
	if back := m.toMain(local); math.Hypot(back.X-at.X, back.Y-at.Y) > 1e-6 {
		t.Errorf("there and back: %v, %v", at, back)
	}
}

func TestPerspectiveIsRefused(t *testing.T) {
	s := startServer(t)
	p := isolatedPage(t)
	openAt(t, p, s.Prefix+"/dynamic-oopif.html")
	script[any](t, p, "document.querySelector('iframe').style.transform = 'perspective(400px) rotateY(40deg)', 0")
	if _, err := element(t, p.frames()[1], ".box").box(testContext(t)); !errors.Is(err, errPerspective) {
		t.Errorf("got %v", err)
	}
	script[any](t, p, "document.querySelector('iframe').style.display = 'none', 0")
	if _, err := element(t, p.frames()[1], ".box").box(testContext(t)); !errors.Is(err, errNoLayout) {
		t.Errorf("hidden iframe: %v", err)
	}
}

func TestLazyObject(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	ctx := testContext(t)
	const source = "(() => { globalThis.built = (globalThis.built || 0) + 1; return { add(a, b) { return a + b }, count: globalThis.built } })()"
	results := make(chan error, 8)
	for range cap(results) {
		go func() {
			h, err := p.mainFrame().object(ctx, utilityWorld, "helper", source)
			if err == nil {
				var count int
				if err = h.call(ctx, "function() { return this.count }", &count); err == nil && count != 1 {
					err = fmt.Errorf("built %d times", count)
				}
			}
			results <- err
		}()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	equal(t, "the page does not see it", script[bool](t, p, "'built' in window"), false)
	old, err := p.mainFrame().object(ctx, utilityWorld, "helper", source)
	if err != nil {
		t.Fatal(err)
	}
	openAt(t, p, s.Prefix+"/title.html")
	if err := old.call(ctx, "function() { return this.add(1, 2) }", nil); !retriable(err) {
		t.Errorf("helper of the old document: %v", err)
	}
	h, err := p.mainFrame().object(ctx, utilityWorld, "helper", source)
	if err != nil {
		t.Fatal(err)
	}
	var sum int
	if err := h.call(ctx, "function(a, b) { return this.add(a, b) }", &sum, 0, 2); err != nil || sum != 2 {
		t.Errorf("sum %d, %v", sum, err)
	}
	if _, err := p.mainFrame().object(ctx, utilityWorld, "broken", "(() => { throw new Error('bad') })()"); err == nil || retriable(err) {
		t.Errorf("a helper that throws: %v", err)
	}
	// A caller that gives up does not spoil the object for the next one.
	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	const slow = "new Promise(done => setTimeout(() => done({ n: 1 }), 100))"
	if _, err := p.mainFrame().object(short, utilityWorld, "slow", slow); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	if _, err := p.mainFrame().object(ctx, utilityWorld, "slow", slow); err != nil {
		t.Error(err)
	}
}

func TestHandleValues(t *testing.T) {
	p := openPage(t)
	content(t, p, "<div id=a></div>")
	ctx := testContext(t)
	f := p.mainFrame()
	for js, want := range map[string]string{
		"function() { return 'text' }": `"text"`, "function() { return null }": "null", "function() { return 0 }": "0", "function() { }": "",
	} {
		h, raw, err := f.evalHandle(ctx, utilityWorld, js)
		if h != nil || err != nil || string(raw) != want {
			t.Errorf("%s: %v, %s, %v", js, h, raw, err)
		}
	}
	h, err := element(t, f, "div").callHandle(ctx, "function() { return this.parentNode }")
	if err != nil || h == nil {
		t.Fatal(err)
	}
	h.release()
	eventually(t, "released", func() bool { return h.call(ctx, "function() {}", nil) != nil })
}
