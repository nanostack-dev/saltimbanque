package saltimbanque

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

const recorder = `<input id=i><textarea id=t></textarea><div id=d style="width:200px;height:100px;background:#ccc">box</div><script>
	window.log = [];
	for (const type of ['keydown', 'keypress', 'keyup', 'mousedown', 'mouseup', 'click', 'dblclick', 'contextmenu', 'auxclick'])
		window.addEventListener(type, e => log.push(type + ':' + (e.key ?? e.button) + (e.shiftKey ? '+S' : '') + (e.ctrlKey ? '+C' : '')), true);
</script>`

func take(t *testing.T, p *Page) string {
	t.Helper()
	return script[string](t, p, "log.splice(0).join(' ')")
}

func TestKeyboard(t *testing.T) {
	p := openPage(t)
	content(t, p, recorder)
	ctx := testContext(t)
	focus := func(id string) {
		script[any](t, p, "id => { const e = document.getElementById(id); e.value = ''; e.focus(); return 0 }", id)
	}
	value := func(id string) string {
		return script[string](t, p, "id => document.getElementById(id).value", id)
	}
	for chord, want := range map[string]string{
		"a": "a", "A": "A", "Shift+a": "a", "Shift+A": "A", "Shift+KeyA": "A", "Shift+Digit3": "#", "Space": " ", "+": "+", "Shift++": "+", "Numpad5": "", "Shift+Numpad5": "5", "Control+b": "",
	} {
		focus("i")
		if err := p.Keyboard().Press(ctx, chord); err != nil {
			t.Fatal(err)
		}
		equal(t, chord, value("i"), want)
	}
	if err := p.Keyboard().Press(ctx, "Hello"); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown key: %v", err)
	}

	focus("t")
	text := "Hello, World! 1~\nline é 漢 🙂"
	if err := p.Keyboard().Type(ctx, text); err != nil {
		t.Fatal(err)
	}
	equal(t, "typed", value("t"), text)

	focus("i")
	take(t, p)
	if err := p.Keyboard().Press(ctx, "Control+Shift+x"); err != nil {
		t.Fatal(err)
	}
	equal(t, "events", take(t, p), "keydown:Control+C keydown:Shift+S+C keydown:x+S+C keyup:x+S+C keyup:Shift+C keyup:Control")

	// Editing keys, which need commands on macOS.
	focus("i")
	for _, step := range []string{"h", "e", "l", "l", "o", "ArrowLeft", "ArrowLeft", "Backspace", "Delete", "Home", "x"} {
		if err := p.Keyboard().Press(ctx, step); err != nil {
			t.Fatal(err)
		}
	}
	if got := value("i"); got != "xheo" && (!isDarwin || got != "hexo") { // Home does not move the caret there
		t.Errorf("after editing: %q", got)
	}
	if err := p.Keyboard().Press(ctx, "ControlOrMeta+a"); err != nil {
		t.Fatal(err)
	}
	if err := p.insertText(ctx, "all new"); err != nil {
		t.Fatal(err)
	}
	equal(t, "select all", value("i"), "all new")
}

func TestMouse(t *testing.T) {
	p := openPage(t)
	content(t, p, recorder)
	ctx := testContext(t)
	at := center(t, element(t, p.mainFrame(), "#d"))
	if err := p.Mouse().Click(ctx, at.X, at.Y); err != nil {
		t.Fatal(err)
	}
	equal(t, "click", take(t, p), "mousedown:0 mouseup:0 click:0")
	if err := p.clickAt(ctx, nil, at, "left", 2); err != nil {
		t.Fatal(err)
	}
	equal(t, "double click", take(t, p), "mousedown:0 mouseup:0 click:0 mousedown:0 mouseup:0 click:0 dblclick:0")
	if err := p.clickAt(ctx, nil, at, "middle", 1); err != nil {
		t.Fatal(err)
	}
	equal(t, "middle", take(t, p), "mousedown:1 mouseup:1 auxclick:1")
	if err := p.clickAt(ctx, nil, at, "right", 1); err != nil {
		t.Fatal(err)
	}
	if got := take(t, p); !strings.Contains(got, "contextmenu:2") {
		t.Errorf("right: %s", got)
	}
	if err := p.clickAt(ctx, nil, at, "side", 1); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown button: %v", err)
	}
	err := p.withModifiers(ctx, []string{"Shift", "Control"}, func() error { return p.clickAt(ctx, nil, at, "left", 1) })
	if err != nil {
		t.Fatal(err)
	}
	if got := take(t, p); !strings.Contains(got, "mousedown:0+S+C") || !strings.HasSuffix(got, "keyup:Shift") {
		t.Errorf("with modifiers: %s", got)
	}
	if err := p.withModifiers(ctx, []string{"a"}, func() error { return nil }); !errors.Is(err, ErrInvalid) {
		t.Errorf("a letter as modifier: %v", err)
	}
	script[any](t, p, "document.body.style.height = '5000px', 0")
	if err := p.Mouse().Wheel(ctx, 0, 300); err != nil {
		t.Fatal(err)
	}
	eventually(t, "scrolled", func() bool { return script[float64](t, p, "scrollY") == 300 })
}

// Whatever ends a step, no button or modifier stays down for the next one.
func TestInputIsReleased(t *testing.T) {
	p := openPage(t)
	content(t, p, recorder)
	at := center(t, element(t, p.mainFrame(), "#d"))
	failure := errors.New("stop")
	if err := p.withModifiers(testContext(t), []string{"Shift"}, func() error { return failure }); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	script[any](t, p, "document.querySelector('#d').onmousedown = () => { const end = Date.now() + 300; while (Date.now() < end); }, 0")
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err := p.withModifiers(short, []string{"Shift"}, func() error { return p.clickAt(short, nil, at, "left", 1) })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	if err := p.pressMouse(testContext(t), "left", 1); err != nil {
		t.Fatal(err)
	}
	p.releaseInput() // does not wait for the page
	eventually(t, "the button is up", func() bool { return strings.HasSuffix(script[string](t, p, "log.join(' ')"), "mouseup:0 click:0") })
	take(t, p)
	script[any](t, p, "document.querySelector('#d').onmousedown = null, 0")
	if err := p.clickAt(testContext(t), nil, at, "left", 1); err != nil {
		t.Fatal(err)
	}
	equal(t, "clean click", take(t, p), "mousedown:0 mouseup:0 click:0")
	equal(t, "modifiers", p.input.modifiers, 0)
	equal(t, "buttons", len(p.input.buttons), 0)
	done, cancelDone := context.WithCancel(t.Context())
	cancelDone()
	if err := p.clickAt(done, nil, at, "left", 1); err == nil {
		t.Error("a click after the end of its context")
	}
	equal(t, "nothing arrived", take(t, p), "")
}

func TestNativeDrag(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/drag-n-drop.html")
	ctx := testContext(t)
	from, to := center(t, element(t, p.mainFrame(), "#source")), center(t, element(t, p.mainFrame(), "#target"))
	m := p.Mouse()
	for _, err := range []error{m.Move(ctx, from.X, from.Y), m.Down(ctx), m.Move(ctx, to.X, to.Y), m.Move(ctx, to.X+2, to.Y), m.Up(ctx)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	equal(t, "dropped", script[bool](t, p, "document.querySelector('#target').contains(document.querySelector('#source'))"), true) // DD-001
	// A page that moves things by mouse events still works.
	content(t, p, "<div id=d style='position:absolute;width:50px;height:50px;background:red'></div><script>d.onmousedown = () => { onmousemove = e => { d.style.left = e.clientX + 'px' }; onmouseup = () => { onmousemove = null } }</script>")
	for _, err := range []error{m.Move(ctx, 20, 20), m.Down(ctx), m.Move(ctx, 200, 20), m.Up(ctx), m.Move(ctx, 400, 20)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	equal(t, "moved", script[string](t, p, "d.style.left"), "200px")
}

func shot(t *testing.T, p *Page, opts ...ScreenshotOption) image.Image {
	t.Helper()
	data, err := p.Screenshot(testContext(t), opts...)
	if err != nil {
		t.Fatal(err)
	}
	return picture(t, data)
}

func picture(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func size(img image.Image) [2]int { return [2]int{img.Bounds().Dx(), img.Bounds().Dy()} }

func pixel(img image.Image, x, y int) color.RGBA {
	return color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
}

func near(a, b color.RGBA) bool {
	d := func(x, y uint8) int { return max(int(x)-int(y), int(y)-int(x)) }
	return d(a.R, b.R) < 12 && d(a.G, b.G) < 12 && d(a.B, b.B) < 12
}

var (
	red     = color.RGBA{255, 0, 0, 255}
	green   = color.RGBA{0, 128, 0, 255}
	blue    = color.RGBA{0, 0, 255, 255}
	magenta = color.RGBA{255, 0, 255, 255}
)

const stripes = `<body style="margin:0"><div style="height:400px;background:red"></div><div style="height:400px;background:green"></div><div id=last style="height:400px;width:900px;background:blue"></div>`

func TestScreenshot(t *testing.T) {
	p := openPage(t, Viewport(500, 500))
	content(t, p, stripes)
	img := shot(t, p) // SS-001
	equal(t, "size", size(img), [2]int{500, 500})
	equal(t, "top", pixel(img, 10, 10), red)
	equal(t, "bottom", pixel(img, 10, 450), green)

	script[any](t, p, "scrollTo(0, 500), 0")
	img = shot(t, p)
	equal(t, "scrolled top", pixel(img, 10, 10), green)
	equal(t, "scrolled bottom", pixel(img, 10, 450), blue)

	img = shot(t, p, FullPage()) // SS-011
	equal(t, "full size", size(img), [2]int{900, 1200})
	equal(t, "full top", pixel(img, 10, 10), red)
	equal(t, "full middle", pixel(img, 10, 600), green)
	equal(t, "full end", pixel(img, 890, 1190), blue)
	equal(t, "viewport is kept", script[string](t, p, "innerWidth + 'x' + innerHeight + '@' + scrollY"), "500x500@500")

	data, err := p.Screenshot(testContext(t), JPEG(90))
	if err != nil || !bytes.HasPrefix(data, []byte{0xff, 0xd8}) {
		t.Fatalf("no JPEG: %v", err)
	}
	if c := pixel(picture(t, data), 10, 450); !near(c, blue) {
		t.Errorf("JPEG shows %v", c)
	}
	for _, quality := range []int{-1, 0, 101} {
		if _, err := p.Screenshot(testContext(t), JPEG(quality)); !errors.Is(err, ErrInvalid) {
			t.Errorf("quality %d: %v", quality, err)
		}
	}

	data, err = element(t, p.mainFrame(), "#last").screenshot(testContext(t)) // EH-079: larger than the viewport
	if err != nil {
		t.Fatal(err)
	}
	img = picture(t, data)
	equal(t, "element size", size(img), [2]int{900, 400})
	equal(t, "element", pixel(img, 899, 399), blue)
	content(t, p, "<div style='width:50px;height:0'></div>")
	if _, err := element(t, p.mainFrame(), "div").screenshot(testContext(t)); !errors.Is(err, errNoLayout) { // EH-084
		t.Errorf("flat element: %v", err)
	}
}

func TestScreenshotOfIframe(t *testing.T) {
	s := startServer(t)
	s.Handle("/inner.html", testserver.Route{Header: htmlHeader, Body: "<body style='margin:0;background:red'><div style='margin:20px;width:30px;height:30px;background:blue'></div>"})
	p := isolatedPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, "u => new Promise(done => { const f = document.createElement('iframe'); f.style = 'border:10px solid green;position:absolute;left:100px;top:50px'; f.src = u; f.onload = () => done(0); document.body.append(f) })", s.Cross+"/inner.html")
	eventually(t, "the iframe is drawn", func() bool { return pixel(shot(t, p), 115, 65) == red })
	equal(t, "border", pixel(shot(t, p), 105, 65), green)
	data, err := element(t, p.frames()[1], "div").screenshot(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	img := picture(t, data)
	equal(t, "size", size(img), [2]int{30, 30})
	equal(t, "corner", pixel(img, 0, 0), blue)
	equal(t, "other corner", pixel(img, 29, 29), blue)
}

func TestScreenshotWaits(t *testing.T) {
	s := startServer(t)
	s.Handle("/webfont/iconfont.woff2", testserver.Route{Stall: true})
	s.Handle("/font.html", testserver.Route{Header: htmlHeader, Body: "<style>@font-face { font-family: f; src: url(/webfont/iconfont.woff2) } p { font-family: f }</style><p>x"})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/font.html", Until(DOMContentLoaded))
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := p.Screenshot(ctx) // SS-064
	errorHas(t, err, "screenshot", "web font", "timed out")
	s.Release("/webfont/iconfont.woff2")
	shot(t, p)

	_, _ = p.Goto(testContext(t), s.Prefix+"/redirectloop1.html", Until(Commit)) // SS-027
	for range 10 {
		shot(t, p, FullPage())
	}
}

// What the browser or saltimbanque refuses is an answer, not a page that changes.
func TestScreenshotTooLarge(t *testing.T) {
	b := launchBrowser(t)
	for _, c := range []struct {
		width, height int
		reason        string
	}{{1280, 200_000, "256 million pixels"}, {60, 200_000, "too large"}} {
		p := pageOf(t, b, Viewport(c.width, 100))
		content(t, p, fmt.Sprintf("<body style='margin:0'><div style='height:%dpx'>x", c.height))
		captured := false
		p.hooks.beforeScreenshot = func() { captured = true }
		start := time.Now()
		_, err := p.Screenshot(testContext(t), FullPage())
		_, elementErr := p.Locator("div").Screenshot(testContext(t))
		for _, err := range []error{err, elementErr} {
			if err == nil && c.width == 60 {
				continue // Chromium 148 draws it, 161 refuses it
			}
			errorHas(t, err, "screenshot", c.reason)
			equal(t, "an argument to change", errors.Is(err, ErrInvalid), c.width == 1280)
		}
		if d := time.Since(start); d > 5*time.Second || !captured {
			t.Errorf("two refusals took %s", d)
		}
	}
}

// The page does not answer, and the call still ends with its context.
func TestScreenshotIsCancelled(t *testing.T) {
	b := launchBrowser(t)
	for name, js := range map[string]string{
		"busy":   "() => { setTimeout(() => { for (;;) {} }) }",
		"dialog": "() => { setTimeout(() => { for (;;) alert(1) }) }",
	} {
		p := pageOf(t, b)
		content(t, p, "<p>x")
		script[any](t, p, js)
		time.Sleep(50 * time.Millisecond)
		for _, options := range [][]ScreenshotOption{nil, {FullPage()}, {MaskText("x")}} {
			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			start := time.Now()
			_, err := p.Screenshot(ctx, options...)
			cancel()
			errorHas(t, err, "screenshot", "timed out")
			if strings.Contains(err.Error(), "font") {
				t.Errorf("%s: %v", name, err)
			}
			if d := time.Since(start); d > time.Second {
				t.Errorf("%s: ended after %s", name, d)
			}
		}
	}
}

// Without an answer the picture is tried again, but not when no answer can come.
func TestScreenshotOfAClosedPage(t *testing.T) {
	p := openPage(t)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := p.Screenshot(testContext(t), MaskText("x")); !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("ended after %s", d)
	}
}

func TestScreenshotHidesSecrets(t *testing.T) {
	p := openPage(t, Viewport(600, 400))
	const field = "position:absolute;border:0;padding:0;margin:0;width:200px;height:40px;font:40px monospace;color:black;"
	content(t, p, `<body style="margin:0;background:white"><style>input:focus { outline: none }</style>
		<input id=secret style="`+field+`left:0;top:0;"><input id=copy style="`+field+`left:0;top:100px"><input id=plain style="`+field+`left:300px;top:0">
		<div id=mask style="position:absolute;left:300px;top:200px;width:100px;height:50px;background:blue">text</div>
		<div id=host style="position:absolute;left:0;top:300px"></div>
		<script>host.attachShadow({mode: 'open'}).innerHTML = '<input id=deep style="`+field+`">'</script>`)
	ctx := testContext(t)
	secret := element(t, p.mainFrame(), "#secret")
	if err := secret.markSecret(ctx, "hunter2"); err != nil {
		t.Fatal(err)
	}
	script[any](t, p, "for (const e of [secret, copy, plain, host.shadowRoot.querySelector('input')]) e.value = 'hunter2'; plain.value = 'visible'; secret.focus(); 0")
	style := script[string](t, p, "secret.outerHTML + document.documentElement.childElementCount")
	img := shot(t, p)
	solid := func(name string, x0, y0, w, h int, want bool) {
		same := true
		for x := x0; x < x0+w; x++ {
			for y := y0; y < y0+h; y++ {
				same = same && pixel(img, x, y) == magenta
			}
		}
		if same != want {
			t.Errorf("%s covered: %t", name, same)
		}
	}
	solid("secret", 0, 0, 200, 40, true)
	solid("copy of the secret", 0, 100, 200, 40, true)
	solid("copy in a shadow root", 0, 300, 200, 40, true)
	solid("another field", 300, 0, 200, 40, false)
	equal(t, "the page is as before", script[string](t, p, "secret.outerHTML + document.documentElement.childElementCount"), style)
	img = shot(t, p, FullPage())
	solid("secret in full page", 0, 0, 200, 40, true)

	// A page with a secret that does not answer: no picture at all.
	go func() { _ = p.Evaluate(ctx, "{ const end = Date.now() + 2000; while (Date.now() < end); }", nil) }()
	time.Sleep(50 * time.Millisecond)
	short, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_, err := p.Screenshot(short)
	errorHas(t, err, "texts to cover", "timed out")
}

// darkPixels counts what is left of the black text of a page.
func darkPixels(img image.Image) int {
	plain := image.NewRGBA(img.Bounds())
	draw.Draw(plain, plain.Bounds(), img, img.Bounds().Min, draw.Src)
	n := 0
	for p := range slices.Chunk(plain.Pix, 4) {
		if p[0] < 90 && p[1] < 90 && p[2] < 90 {
			n++
		}
	}
	return n
}

// The only black pixels of each page are those of the text.
func TestMaskText(t *testing.T) {
	const token = "sk_live_9f8e7d6c5b4a"
	const style = `<!doctype html><style>body{margin:20px;font:30px monospace}</style>`
	s := startServer(t)
	page := func(path, body string) {
		s.Handle(path, testserver.Route{Header: htmlHeader, Body: style + body})
	}
	pages := map[string]string{
		"plain":            `<p>` + token + `</p>`,
		"other case":       `<p style="text-transform:uppercase">` + strings.ToUpper(token[:9]) + token[9:] + `</p>`,
		"narrow":           `<div style="width:60px">` + token + `</div>`,
		"cell":             `<table style="table-layout:fixed;width:200px"><tr><td>` + token + `<td></table>`,
		"lines":            `<div style="width:60px;word-break:break-all">` + token + `</div>`,
		"line height":      `<div style="line-height:0;margin-top:60px">` + token + `</div>`,
		"inline elements":  `<p><b>` + token[:8] + `</b><i>` + token[8:] + `</i></p>`,
		"blocks":           `<div style="display:inline-block">` + token[:8] + `</div> <div style="display:inline-block">` + token[8:] + `</div>`,
		"soft breaks":      `<p>` + token[:8] + `&shy;` + token[8:14] + `<wbr>&#8203;` + token[14:] + `</p>`,
		"svg":              `<svg width=700 height=60><text y=40>` + token + `</text></svg>`,
		"field":            `<input style="font:30px monospace;width:600px;border:0" value="` + token + `">`,
		"button":           `<input type=button style="font:30px monospace;width:600px;border:0;color:black" value="` + token + `">`,
		"placeholder":      `<style>::placeholder{color:black}</style><input style="font:30px monospace;width:600px;border:0" placeholder="` + token + `">`,
		"list":             `<select style="font:30px monospace;border:0;appearance:none;color:black"><option>` + token + `</select>`,
		"open list":        `<select multiple style="font:30px monospace;border:0;color:black;overflow:hidden"><option>` + token + `</select>`,
		"before":           `<style>p::before{content:"` + token[:5] + `" "` + token[5:] + `"}</style><p></p>`,
		"before, far away": `<style>p::after{content:"` + token + `";position:absolute;left:300px;top:300px}</style><p></p>`,
		"attribute":        `<style>p::before{content:attr(data-x)}</style><p data-x="` + token + `"></p>`,
		"alternative text": `<img src=/missing.png style="color:black;width:600px;height:90px" alt="` + token + `">`,
		"open root":        `<div id=h></div><script>h.attachShadow({mode:'open'}).innerHTML='<p>` + token + `</p>'</script>`,
		"closed root":      `<div id=h></div><script>h.attachShadow({mode:'closed'}).innerHTML='<p>` + token + `</p>'</script>`,
		"nested roots":     `<div id=h></div><script>{const a=h.attachShadow({mode:'closed'});a.innerHTML='<div><slot></slot></div>';const b=a.firstChild.attachShadow({mode:'closed'});b.innerHTML='<p>` + token + `</p><input style="font:30px monospace;width:600px;border:0" value="` + token + `">'}</script>`,
		"deep root":        `<div id=h></div><script>{let at=h;for(let i=0;i<300;i++)at=at.appendChild(document.createElement('div'));at.attachShadow({mode:'closed'}).innerHTML='<p>` + token + `</p>'}</script>`,
		"declared root":    `<div><template shadowrootmode=closed><p>` + token + `</p></template></div>`,
		"iframe":           `<iframe src=/inner.html width=700 height=200 style="border:0"></iframe>`,
		"other process":    `<iframe src="` + s.Cross + `/inner.html" width=700 height=200 style="border:0"></iframe>`,
		"sandbox":          `<iframe sandbox src=/inner.html width=700 height=200 style="border:0"></iframe>`,
		"nested iframes":   `<iframe src="` + s.Cross + `/outer.html" width=700 height=200 style="border:0"></iframe>`,
		"always replaced":  `<p id=a></p><script>setInterval(()=>{a.replaceWith(Object.assign(document.createElement('p'),{id:'a',textContent:'` + token + `'}))},1)</script>`,
		"dialog":           `<dialog id=d style="border:0;outline:0">` + token + `</dialog><script>d.showModal()</script>`,
		"names of forms":   `<form><input name=getAttribute style="border:0"><input name=style style="border:0"><p>` + token + `</form><style>form::before{content:"` + token + `"}</style>`,
		"picture file":     `<iframe src=/picture.svg width=700 height=200 style="border:0"></iframe>`,
		"XML file":         `<iframe src=/file.xhtml width=700 height=200 style="border:0"></iframe>`,
		"zoom":             `<style>html{zoom:2}</style><p>` + token + `</p><iframe src=/inner.html style="border:0"></iframe>`,
		"list marker":      `<style>li::marker{content:"` + token + `"}</style><ul style="margin-left:500px"><li>.</ul>`,
		"list style":       `<ul style="margin-left:500px;list-style-type:'` + token + `'"><li>.</ul>`,
		"option label":     `<select style="font:30px monospace;border:0;appearance:none;color:black"><option label="` + token + `">.</select>`,
		"group label":      `<select multiple style="font:30px monospace;border:0;color:black;overflow:hidden"><optgroup label="` + token + `"><option>.</select>`,
		"stubborn style":   `<style>#a#a::after{content:"` + token + `";position:absolute;left:300px;top:300px;visibility:visible!important}</style><p id=a></p>`,
		"late dialog":      `<p>` + token + `</p><dialog id=d style="border:0;outline:0">` + token + `</dialog><script>new MutationObserver(() => { document.querySelector('saltimbanque-mask') ? d.open || d.showModal() : d.close() }).observe(document.documentElement, { childList: true })</script>`,
		"longer capitals":  `<meta charset=utf-8><style>div::first-line{text-transform:uppercase}</style><div style="font-family:serif"><p><span>ßßßßßßßß` + token + `</span></div>`,
		"initial letter":   `<style>p::first-letter{initial-letter:3}</style><p>` + token + `</p>`,
		"below":            `<div style="height:1500px"></div><p>` + token + `</p>`,
	}
	page("/inner.html", `<p>`+token+`</p><div id=h></div><script>h.attachShadow({mode:'closed'}).innerHTML='<p>`+token+`</p>'</script>`)
	s.Handle("/picture.svg", testserver.Route{Header: map[string]string{"Content-Type": "image/svg+xml"}, Body: `<svg xmlns="http://www.w3.org/2000/svg" width="700" height="100"><text y="40" font-size="30">` + token + `</text></svg>`})
	s.Handle("/file.xhtml", testserver.Route{Header: map[string]string{"Content-Type": "application/xhtml+xml"}, Body: `<html xmlns="http://www.w3.org/1999/xhtml"><body style="font:30px monospace">` + token + `</body></html>`})
	page("/outer.html", `<iframe src="`+s.Prefix+`/inner.html" width=600 height=150 style="border:0"></iframe>`)
	b := launchBrowser(t, WithChromium(ChromiumOptions{Args: []string{"--site-per-process"}}))
	var group sync.WaitGroup
	turns := make(chan struct{}, 4)
	for name, body := range pages {
		group.Go(func() {
			turns <- struct{}{}
			defer func() { <-turns }()
			path := "/" + strings.ReplaceAll(name, " ", "-") + ".html"
			page(path, body)
			p := pageOf(t, b)
			openAt(t, p, s.Prefix+path)
			// An iframe of another process can take a moment until it is drawn.
			eventually(t, name+": the text is visible", func() bool { return darkPixels(shot(t, p, FullPage())) > 500 })
			before := ""
			if name != "always replaced" {
				before = script[string](t, p, "document.documentElement.outerHTML")
			}
			for _, options := range [][]ScreenshotOption{{MaskText(token)}, {MaskText("", "nothing", "SK_live_9f8e 7d6c5b4A"), FullPage()}} {
				if n := darkPixels(shot(t, p, options...)); n > 0 {
					t.Errorf("%s: %d pixels of the text are visible (%d options)", name, n, len(options))
				}
			}
			if before != "" {
				equal(t, name+": the page is as before", script[string](t, p, "document.documentElement.outerHTML"), before)
			}
			if err := p.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
}

// A page can show a secret in the form in which it was sent.
func TestMaskTextInOtherForms(t *testing.T) {
	const secret = `S3cr&t/p@ss word"9`
	const key = "-----KEY-----\nMIIEvQIBADANBg/kq=\n-----END-----"
	s := startServer(t)
	s.Handle("/form.html", testserver.Route{Header: htmlHeader, Body: `<!doctype html><style>body, input{font:20px monospace;border:0}</style><input id=i><p id=out></p>`})
	b := launchBrowser(t)
	for _, c := range []struct{ name, text, js string }{
		{"address", secret, "location.href"},
		{"part of an address", secret, "encodeURIComponent(v)"},
		{"form", secret, "new URLSearchParams({ v })"},
		{"JSON", secret, "JSON.stringify({ v })"},
		{"JSON of Go", secret, "JSON.stringify({ v }).replaceAll('&', '\\\\u0026')"},
		{"HTML", secret, "Object.assign(document.createElement('i'), { title: v }).outerHTML"},
		{"HTML with numbers", secret, "v.replace(/\\W/g, c => '&#' + c.charCodeAt() + ';')"},
		{"password of a header", secret, "'Basic ' + btoa('ada:' + v)"},
		{"field", secret, "(i.value = btoa(v), '')"},
		{"one line of a key", key, "'MIIEvQIBADANBg/kq='"},
	} {
		js := "v => { i.value = ''; history.replaceState(0, '', '?v=' + v + '&x#' + v); out.textContent = " + c.js + " }"
		p := pageOf(t, b, Viewport(1200, 300))
		openAt(t, p, s.Prefix+"/form.html")
		script[any](t, p, js, c.text)
		if darkPixels(shot(t, p)) == 0 {
			t.Fatalf("%s: the page shows nothing", c.name)
		}
		equal(t, c.name+": MaskText", darkPixels(shot(t, p, MaskText("other", c.text))), 0)
		if err := p.Locator("input").Fill(testContext(t), c.text, Secret()); err != nil {
			t.Fatal(err)
		}
		script[any](t, p, js, c.text)
		equal(t, c.name+": Secret", darkPixels(shot(t, p)), 0)
	}
	p := pageOf(t, b)
	_, err := p.Screenshot(testContext(t), MaskText(strings.Repeat("&", maxExpression/20)))
	errorHas(t, err, "too many or too long")
}

// What was typed with Secret is covered on every page of the context.
func TestTypedSecretsAreMasked(t *testing.T) {
	s := startServer(t)
	s.Handle("/form.html", testserver.Route{Header: htmlHeader, Body: `<style>body{font:30px monospace}</style><input oninput="out.textContent = this.value + ' 7'"><p id=out></p>`})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/form.html")
	fill := func(value string) {
		if err := p.Locator("input").Fill(testContext(t), value, Secret()); err != nil {
			t.Fatal(err)
		}
	}
	other, err := p.Context().NewPage(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	fill("hunter2")
	content(t, other, `<body style="font:30px monospace">hunter2`)
	equal(t, "shown on the page", darkPixels(shot(t, p, Mask(p.Locator("css=nothing")))), 0)
	equal(t, "shown on another page", darkPixels(shot(t, other)), 0)
	fill("7") // a digit of a code is covered in the field, not in all texts
	img := shot(t, p)
	if darkPixels(img) == 0 {
		t.Error("the whole page is covered for the sake of one digit")
	}
	equal(t, "field with one digit", pixel(img, 30, 30), magenta)
}

// A picture counts only if every frame says that nothing new appeared.
func TestMaskTextBehindDialog(t *testing.T) {
	p := openPage(t)
	content(t, p, "<p id=a>x")
	answered := make(chan struct{})
	p.OnDialog(func(*Dialog) error { <-answered; return nil })
	c, err := p.cover(testContext(t), screenshotConfig{texts: []string{"secret-1"}}, []string{"secret-1"})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "exposed", p.exposed(testContext(t), c), false)
	script[any](t, p, "() => { setTimeout(() => { a.textContent = 'secret-1'; alert(1) }) }")
	eventually(t, "the dialog is open", func() bool { p.browser.mu.Lock(); defer p.browser.mu.Unlock(); return p.dialog != nil })
	equal(t, "exposed behind a dialog", p.exposed(testContext(t), c), true)
	close(answered)
}

// A page that hides from the search is not shown.
func TestMaskTextThatCannotBeFound(t *testing.T) {
	s := startServer(t)
	s.Handle("/inner.html", testserver.Route{Header: htmlHeader, Body: `<body style="background:#0f0">secret-1`})
	s.Handle("/never.html", testserver.Route{Stall: true})
	p := isolatedPage(t, Viewport(600, 400))
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, `u => new Promise(done => { document.body.innerHTML = '<iframe style="position:absolute;left:0;top:0;border:0;width:200px;height:100px"></iframe>'; const f = document.querySelector('iframe'); f.onload = () => done(0); f.src = u })`, s.Cross+"/inner.html")
	eventually(t, "the iframe is drawn", func() bool { return near(pixel(shot(t, p), 190, 90), color.RGBA{0, 255, 0, 255}) })

	f := p.frames()[1]
	go func() {
		_ = f.eval(testContext(t), mainWorld, "{ const end = Date.now() + 6000; while (Date.now() < end); }", nil)
	}()
	time.Sleep(50 * time.Millisecond)
	img := shot(t, p, MaskText("secret-1"))
	equal(t, "an iframe that does not answer", pixel(img, 190, 90), magenta)
	equal(t, "beside it", pixel(img, 210, 90), color.RGBA{255, 255, 255, 255})

	// A stalled navigation leaves the old document on the screen.
	content(t, p, `<iframe srcdoc="<body style='font:30px monospace'>secret-1"></iframe>`)
	script[any](t, p, "u => { frames[0].location.href = u }", s.Prefix+"/never.html")
	if err := s.WaitRequest(testContext(t), "/never.html"); err != nil {
		t.Fatal(err)
	}
	if darkPixels(shot(t, p)) == 0 {
		t.Error("the old document is gone")
	}
	equal(t, "during a navigation", darkPixels(shot(t, p, MaskText("secret-1"))), 0)
	s.Release("/never.html")

	// New text each time: the search is always too late.
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, `() => { let x = 0; setInterval(() => { document.body.innerHTML = '<p style="position:absolute;top:' + (x = (x + 50) % 400) + 'px">secret-1' }, 1) }`)
	short, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for {
		data, err := p.Screenshot(short, MaskText("secret-1"))
		if err != nil {
			errorHas(t, err, "timed out")
			break
		}
		equal(t, "new text", darkPixels(picture(t, data)), 0)
	}
}

func TestMaskFollowsMovingText(t *testing.T) {
	const style = `<!doctype html><body style="margin:0;font:30px monospace"><style>@keyframes run{from{left:0}to{left:900px}} p{position:absolute;margin:0}</style><p>secret-1</p>`
	b := launchBrowser(t)
	for name, move := range map[string]string{
		"timer":     `<script>let x=0; const e=document.querySelector('p'); setInterval(()=>{ e.style.left=(x=(x+50)%900)+'px' },1)</script>`,
		"frame":     `<script>let x=0; const e=document.querySelector('p'); const step=()=>{ e.style.left=(x=(x+50)%900)+'px'; requestAnimationFrame(step) }; step()</script>`,
		"animation": `<style>p{animation:run .5s linear infinite}</style>`,
	} {
		p := pageOf(t, b)
		content(t, p, style+move)
		for i := range 8 {
			var options []ScreenshotOption
			if i%2 == 1 {
				options = append(options, FullPage())
			}
			equal(t, name, darkPixels(shot(t, p, append(options, MaskText("secret-1"))...)), 0)
		}
	}
}

func TestStorageState(t *testing.T) {
	s := startServer(t)
	s.Handle("/login", testserver.Route{Header: map[string]string{"Set-Cookie": "session=abc; Path=/; HttpOnly; Max-Age=3600", "Content-Type": "text/html"}, Body: "<script>localStorage.setItem('k', 'v')</script>"})
	b := launchBrowser(t)
	p := pageOf(t, b)
	openAt(t, p, s.Prefix+"/login")
	script[any](t, p, "document.cookie = 'plain=1', 0")
	openAt(t, p, s.Cross+"/empty.html")
	script[any](t, p, "localStorage.setItem('other', '2'), 0")
	hits := s.Requests("/")
	state, err := p.Context().StorageState(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "requests for the state", s.Requests("/"), hits)
	equal(t, "pages", len(p.Context().Pages()), 1)
	equal(t, "cookies", len(state.Cookies), 2)
	equal(t, "origins", len(state.Origins), 2)
	i := slices.IndexFunc(state.Cookies, func(c Cookie) bool { return c.Name == "session" })
	if c := state.Cookies[i]; c.Value != "abc" || !c.HTTPOnly || c.Expires < float64(time.Now().Unix()) || c.SameSite != "Lax" {
		t.Errorf("cookie %+v", c)
	}
	for i, k := range state.Cookies {
		equal(t, fmt.Sprint("domain of cookie ", i), k.Domain, "localhost")
	}
	i = slices.IndexFunc(state.Origins, func(o OriginStorage) bool { return o.Origin == s.Prefix })
	if i < 0 || !slices.Equal(state.Origins[i].LocalStorage, []NameValue{{Name: "k", Value: "v"}}) {
		t.Errorf("local storage %+v", state.Origins)
	}

	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var again StorageState
	if err := json.Unmarshal(raw, &again); err != nil {
		t.Fatal(err)
	}
	p2 := pageOf(t, b, WithStorageState(&again))
	equal(t, "requests to restore", s.Requests("/"), hits)
	openAt(t, p2, s.Prefix+"/empty.html")
	equal(t, "local storage", script[string](t, p2, "localStorage.getItem('k')"), "v")
	equal(t, "cookie for scripts", script[string](t, p2, "document.cookie"), "plain=1")
	state2, err := p2.Context().StorageState(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	raw2, _ := json.Marshal(state2)
	equal(t, "same state", string(raw2), string(raw))
	p3 := pageOf(t, b)
	openAt(t, p3, s.Prefix+"/empty.html")
	equal(t, "another context is empty", script[string](t, p3, "document.cookie + localStorage.length"), "0")
	if _, err := b.NewPage(testContext(t), WithStorageState(&StorageState{Cookies: []Cookie{{Name: "", Value: "x"}}})); err == nil {
		t.Error("a cookie without a domain is accepted")
	}
}

func TestTestIDAttributeOfAPage(t *testing.T) {
	b := launchBrowser(t)
	for _, c := range []struct {
		opts []ContextOption
		want string
	}{{nil, "first"}, {[]ContextOption{TestIDAttribute("data-qa")}, "second"}} {
		p := pageOf(t, b, c.opts...)
		content(t, p, `<p data-testid=a>first</p><p data-qa=a>second</p>`)
		got, err := p.GetByTestID("a").TextContent(testContext(t))
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "text", got, c.want)
	}
}

func TestContextOptions(t *testing.T) {
	s := startServer(t)
	p := isolatedPage(t, Viewport(800, 600), Locale("fr-FR"), Timezone("Asia/Tokyo"), UserAgent("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Test/1"), ColorScheme("dark"), Headers(http.Header{"X-Extra": {"yes"}}))
	openAt(t, p, s.Prefix+"/dynamic-oopif.html")
	for _, f := range p.frames() { // the options reach other processes too
		equal(t, "language", frameEval[string](t, f, "navigator.languages.join()"), "fr-FR")
		equal(t, "number", frameEval[string](t, f, "(1.5).toLocaleString()"), "1,5")
		equal(t, "time zone", frameEval[string](t, f, "Intl.DateTimeFormat().resolvedOptions().timeZone"), "Asia/Tokyo")
		equal(t, "user agent", frameEval[string](t, f, "navigator.userAgent"), "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Test/1")
		equal(t, "dark", frameEval[bool](t, f, "matchMedia('(prefers-color-scheme: dark)').matches"), true)
		equal(t, "hover", frameEval[bool](t, f, "matchMedia('(hover: hover)').matches"), true)
	}
	equal(t, "viewport", script[string](t, p, "innerWidth + 'x' + innerHeight + ' ' + screen.width"), "800x600 800")
	equal(t, "focus", script[bool](t, p, "document.hasFocus()"), true)
	worker := "l => new Promise(done => { new Worker(URL.createObjectURL(new Blob(['postMessage(navigator.language)']))).onmessage = e => done(e.data) })"
	equal(t, "language of a worker", script[string](t, p, worker), "fr-FR")

	b := p.browser
	light := pageOf(t, b)
	equal(t, "default size", script[string](t, light, "innerWidth + 'x' + innerHeight"), "1280x720")
	equal(t, "light", script[bool](t, light, "matchMedia('(prefers-color-scheme: light)').matches"), true)
	equal(t, "both pages have focus", script[bool](t, p, "document.hasFocus()") && script[bool](t, light, "document.hasFocus()"), true)

	_, err := light.Goto(testContext(t), s.HTTPS+"/empty.html")
	errorHas(t, err, "ERR_CERT_AUTHORITY_INVALID")
	trusting := pageOf(t, b, IgnoreHTTPSErrors())
	openAt(t, trusting, s.HTTPS+"/empty.html")

	for name, opt := range map[string]ContextOption{"time zone": Timezone("Mars/Base"), "viewport": Viewport(0, 10), "large viewport": Viewport(5001, 5000), "color": ColorScheme("pink"), "locale": Locale("not a locale")} {
		if _, err := b.NewPage(testContext(t), opt); !errors.Is(err, ErrInvalid) {
			t.Errorf("wrong %s: %v", name, err)
		}
	}
}

func TestPagesAreIndependent(t *testing.T) {
	s := startServer(t)
	b := launchBrowser(t)
	c, err := b.NewContext(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 12)
	for range cap(done) {
		go func() {
			p, err := c.NewPage(testContext(t))
			if err == nil {
				_, err = p.Goto(testContext(t), s.Prefix+"/grid.html")
			}
			if err == nil {
				err = p.Close()
			}
			done <- err
		}()
	}
	for range cap(done) {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	equal(t, "pages", len(c.Pages()), 0)
	if err := c.Close(); err != nil {
		t.Error(err)
	}
	if err := c.Close(); err != nil {
		t.Error(err)
	}
	if _, err := c.NewPage(testContext(t)); err == nil {
		t.Error("new page of a closed context")
	}
}

func TestGlob(t *testing.T) {
	for _, c := range []struct {
		base, glob, address string
		want                bool
	}{
		{"", "**/a.html", "http://x/y/a.html", true},
		{"", "http://x/*", "http://x/a", true},
		{"", "http://x/*", "http://x/a/b", false},
		{"", "http://x/**", "http://x/a/b", true},
		{"", "http://x/**/b", "http://x/b", true},
		{"", "http://x", "http://x/", true},
		{"", "**/{a,b}.html", "http://x/b.html", true},
		{"", "**/{a,b}.html", "http://x/c.html", false},
		{"", "**/a?b=1", "http://x/a?b=1", true},
		{"", "**/a?b=1", "http://x/axb=1", false},
		{"", `**/\*`, "http://x/*", true},
		{"", `**/\*`, "http://x/a", false},
		{"", "**/a b/é", "http://x/a%20b/%C3%A9", true},
		{"http://x/app/", "/login", "http://x/login", true},
		{"http://x/app/", "login?next=*", "http://x/app/login?next=1", true},
		{"http://x/app/", "./{a,b}/*", "http://x/app/b/c", true},
		{"http://x/app/", "http://y/", "http://y/", true},
		{"http://x", "about:blank", "about:blank", true},
		{"", "http*://x/", "https://x/", true},
		{"", "**/a.html", "http://x/aXhtml", false},
	} {
		re, err := globRegexp(resolveGlob(c.base, c.glob))
		if err != nil {
			t.Fatal(err)
		}
		if got := re.MatchString(c.address); got != c.want {
			t.Errorf("%q with base %q on %s: %t (%s)", c.glob, c.base, c.address, got, re)
		}
	}
	for _, bad := range []string{"{a", "a}", "{a{b}}"} {
		if _, err := globRegexp(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestPortableRegexp(t *testing.T) {
	for source, ok := range map[string]bool{
		`/a/\d+$`: true, `^https?:\/\/x\.y`: true, `(?:a|b)`: true, `[^/]+`: true, `(a)(\w)`: true, `\bword\b`: true,
		`(?=a)`: false, `(?<n>a)`: false, `(a)\1`: false, `\u0041`: false, `[]`: false, `[^]`: false, `[[:alpha:]]`: false, `[\b]`: false, `(\Aa)`: false, `\`: false, `[a`: false,
	} {
		if got := portableRegexp(Regex{Source: source}) != nil; got != ok {
			t.Errorf("%s: %t", source, got)
		}
	}
	if portableRegexp(Regex{Source: "a", Flags: "y"}) != nil {
		t.Error("the sticky flag does not exist in Go")
	}
	if !portableRegexp(Regex{Source: "ABC", Flags: "gi"}).MatchString("xabc") {
		t.Error("the flag i is lost")
	}
}
