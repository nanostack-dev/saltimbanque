package saltimbanque

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func TestOptionsOfPictures(t *testing.T) {
	p := openPage(t, Viewport(300, 300))
	content(t, p, "<body style='margin:0'><div style='width:100px;height:100px;background:blue'></div>")
	for name, c := range map[string]struct {
		opts []ScreenshotOption
		says string
	}{
		"quality":        {[]ScreenshotOption{WebP(0)}, "from 1 to 100"},
		"two formats":    {[]ScreenshotOption{JPEG(50), WebP(50)}, "not both"},
		"clear JPEG":     {[]ScreenshotOption{Transparent(), JPEG(50)}, "never transparent"},
		"flat clip":      {[]ScreenshotOption{Clip(Rect{0, 0, 10, 0})}, "above 0"},
		"endless clip":   {[]ScreenshotOption{Clip(Rect{0, 0, math.Inf(1), 10})}, "above 0"},
		"no number":      {[]ScreenshotOption{Clip(Rect{math.NaN(), 0, 10, 10})}, "above 0"},
		"clip outside":   {[]ScreenshotOption{Clip(Rect{300, 0, 10, 10})}, "outside of the picture, which has 300x300"},
		"no mask":        {[]ScreenshotOption{Mask(nil)}, "Mask needs a locator"},
		"no colour":      {[]ScreenshotOption{MaskColor("")}, "MaskColor needs a colour"},
		"strange colour": {[]ScreenshotOption{MaskColor("var(--x)")}, "is not a colour"},
		"import":         {[]ScreenshotOption{Style("@IMPORT 'a.css'; p {}")}, "@import"},
	} {
		_, err := p.Screenshot(testContext(t), c.opts...)
		if !strings.HasPrefix(name, "clip") {
			failsWith(t, err, ErrInvalid, c.says)
		}
		_, err = p.Locator("div").Screenshot(testContext(t), c.opts...)
		if name == "clip outside" {
			failsWith(t, err, ErrInvalid, "Clip does not work with an element")
			continue
		}
		failsWith(t, err, ErrInvalid, c.says)
	}
	_, err := p.Screenshot(testContext(t), Clip(Rect{300, 0, 10, 10}))
	failsWith(t, err, ErrInvalid, "outside of the picture, which has 300x300")

	// Nothing stays in the page after a picture, nor after one that failed.
	before := script[string](t, p, "document.documentElement.outerHTML + document.adoptedStyleSheets.length")
	shot(t, p, Style("div { background: red }"), Mask(p.Locator("div")), Animations(false), Transparent())
	_, err = p.Screenshot(testContext(t), Style("div { background: red }"), Transparent(), MaskColor("none of them"))
	failsWith(t, err, ErrInvalid)
	equal(t, "the page", script[string](t, p, "document.documentElement.outerHTML + document.adoptedStyleSheets.length"), before)
	img := shot(t, p)
	equal(t, "the element", pixel(img, 50, 50), blue)
	equal(t, "the white is back", pixel(img, 200, 200).A, uint8(255))
}

// SS-055: an animation that starts between the preparation and the picture.
func TestAnimationsThatStartDuringThePicture(t *testing.T) {
	p := openPage(t, Viewport(300, 300))
	content(t, p, `<body style="margin:0"><style>@keyframes go { from { background: red } to { background: blue } }
		.endless { animation: go 100s infinite linear } .finite { transition: margin-left 100s; margin-left: 100px !important }</style>
		<div id=a style="width:100px;height:100px;background:lime"></div><div id=b style="width:100px;height:100px;background:lime"></div>`)
	p.hooks.beforeScreenshot = func() {
		script[any](t, p, "new Promise(done => { a.className = 'endless'; b.className = 'finite'; requestAnimationFrame(() => requestAnimationFrame(() => done(0))) })")
	}
	img := shot(t, p, Animations(false))
	p.hooks.beforeScreenshot = nil
	lime := pixel(img, 50, 50)
	equal(t, "endless", [2]uint8{lime.R, lime.G}, [2]uint8{0, 255})
	equal(t, "finite is at its end", pixel(img, 150, 150), lime)
	eventually(t, "it goes on", func() bool { return script[float64](t, p, "a.getAnimations()[0].currentTime") > 0 })
}

// Transparent sets the background of the whole page. A picture that never comes must take it
// back.
func TestTransparentIsTakenBack(t *testing.T) {
	p := openPage(t, Viewport(200, 200))
	content(t, p, "text")
	ctx, cancel := context.WithCancel(testContext(t))
	p.hooks.beforeScreenshot = cancel
	if _, err := p.Screenshot(ctx, Transparent()); err == nil {
		t.Fatal("a picture without time")
	}
	p.hooks.beforeScreenshot = nil
	equal(t, "white", pixel(shot(t, p), 150, 150).A, uint8(255))
}

// A style can show what the page hides, and it can write texts itself.
func TestStyleShowsNoSecret(t *testing.T) {
	const token = "sk_live_9f8e7d6c5b4a"
	s := startServer(t)
	s.Handle("/", testserver.Route{Header: htmlHeader, Body: `<!doctype html><style>body{margin:20px;font:30px monospace}</style><p hidden>` + token + `</p><i></i>`})
	p := openPage(t, Viewport(700, 200))
	openAt(t, p, s.Prefix+"/")
	for name, css := range map[string]string{
		"hidden":    "p { display: block !important }",
		"generated": "i::before { content: '" + token + "' }",
		"boxes":     "p { display: block !important } saltimbanque-mask { display: none !important; opacity: 0 !important } * { filter: none !important }",
	} {
		img := shot(t, p, Style(css))
		if n := darkPixels(img); n == 0 {
			t.Errorf("%s: the style has no effect", name)
		}
		covered := shot(t, p, Style(css), MaskText(token), Transparent())
		if n := darkPixels(opaque(covered)); n != 0 {
			t.Errorf("%s: %d pixels of the secret are left", name, n)
		}
	}
}

// opaque puts a picture in front of white.
func opaque(img image.Image) image.Image {
	out := image.NewRGBA(img.Bounds())
	draw.Draw(out, out.Rect, image.White, image.Point{}, draw.Src)
	draw.Draw(out, out.Rect, img, img.Bounds().Min, draw.Over)
	return out
}

func whitePicture(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Rect, image.White, image.Point{}, draw.Src)
	var out bytes.Buffer
	do(t, png.Encode(&out, img))
	return out.Bytes()
}

func differs(t *testing.T, err error) *ImageDiff {
	t.Helper()
	diff, ok := errors.AsType[*ImageDiff](err)
	if !ok {
		t.Fatalf("the error has no ImageDiff: %v", err)
	}
	return diff
}

func TestToHaveScreenshotCoversSecrets(t *testing.T) {
	p := openPage(t, Viewport(400, 200))
	content(t, p, `<!doctype html><style>body{margin:20px;font:30px monospace}</style><p>sk_live_1234</p>`)
	p.Context().AddSecrets("sk_live_1234")
	white := whitePicture(t, 400, 200)
	diff := differs(t, ExpectPage(p).ToHaveScreenshot(testContext(t), white))
	if n := darkPixels(picture(t, diff.Got)); n != 0 {
		t.Errorf("%d pixels of the secret are left", n)
	}
	if !bytes.Equal(diff.Want, white) {
		t.Error("Want is not the picture that was given")
	}
}

func TestToHaveScreenshot(t *testing.T) {
	p := openPage(t, Viewport(200, 100))
	content(t, p, "<body style='margin:0'><div style='width:100px;height:100px;background:blue'></div>")
	ctx := testContext(t)
	want, err := p.Screenshot(ctx)
	do(t, err)

	for name, c := range map[string]struct {
		want []byte
		opts []CompareOption
		says string
	}{
		"nothing":       {nil, nil, "it is empty"},
		"a text":        {[]byte("not a png"), nil, "it is no PNG file"},
		"half":          {want[:len(want)-20], nil, "it is no whole PNG file"},
		"less than all": {want, []CompareOption{MaxDiffPixels(-1)}, "MaxDiffPixels needs 0 or more"},
		"all pixels":    {want, []CompareOption{MaxDiffPixels(200 * 100)}, "every other one of this size is equal"},
		"all colours":   {want, []CompareOption{Threshold(1)}, "all colours are equal"},
		"no threshold":  {want, []CompareOption{Threshold(math.NaN())}, "Threshold goes from 0"},
		"ratio":         {want, []CompareOption{MaxDiffRatio(1)}, "all pictures are equal"},
	} {
		start := time.Now()
		for _, not := range []bool{false, true} {
			page, element := ExpectPage(p), Expect(p.Locator("div"))
			if not {
				page, element = page.Not(), element.Not()
			}
			failsWith(t, page.ToHaveScreenshot(ctx, c.want, c.opts...), ErrInvalid, c.says)
			failsWith(t, element.ToHaveScreenshot(ctx, c.want, c.opts...), ErrInvalid, c.says)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("%s: it took %s", name, d)
		}
	}
	failsWith(t, Expect(p.Locator("div")).ToHaveScreenshot(ctx, want, FullPage()), ErrInvalid, "FullPage does not work with an element")
	failsWith(t, Expect(p.Locator("div")).ToHaveScreenshot(ctx, want, Clip(Rect{0, 0, 5, 5})), ErrInvalid, "Clip does not work with an element")

	// The page is at rest, so the check does not use all its time.
	script[any](t, p, "document.querySelector('div').style.background = 'red', 0")
	start := time.Now()
	err = ExpectPage(p).ToHaveScreenshot(ctx, want)
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("it took %s", d)
	}
	failsWith(t, err, ErrExpectation, "expect to have screenshot: 10000 pixels differ, 50 % of the picture")
	diff := differs(t, err)
	equal(t, "pixels", diff.Pixels, 10000)
	equal(t, "ratio", diff.Ratio, 0.5)
	equal(t, "got", pixel(picture(t, diff.Got), 50, 50), red)
	equal(t, "want", pixel(picture(t, diff.Want), 50, 50), blue)
	equal(t, "drawn", pixel(picture(t, diff.Diff), 50, 50), red)
	equal(t, "drawn beside", pixel(picture(t, diff.Diff), 150, 50).G, uint8(255))

	diff = differs(t, Expect(p.Locator("div")).ToHaveScreenshot(ctx, want))
	errorHas(t, diff, "the picture has 100x100 pixels, expected 200x100")
	equal(t, "drawn", size(picture(t, diff.Diff)), [2]int{200, 100})

	// Without time left there is still one look, as for the other checks.
	over, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	do(t, ExpectPage(p).Not().ToHaveScreenshot(over, want))

	// A closed page is not a picture that differs.
	do(t, p.Close())
	failsWith(t, ExpectPage(p).Not().ToHaveScreenshot(ctx, want), ErrClosed)
}

// A colour that changes slowly is not at rest, though two pictures of it are nearly equal.
func TestToHaveScreenshotWaitsForASlowChange(t *testing.T) {
	p := openPage(t, Viewport(200, 100))
	content(t, p, "<body style='margin:0;background:rgb(0,0,200)'>")
	want, err := p.Screenshot(testContext(t))
	do(t, err)
	script[any](t, p, "{ let i = 0; document.body.style.background = 'black'; const id = setInterval(() => { i += 1; document.body.style.background = `rgb(0,0,${Math.min(i, 200)})` }, 10) }")
	do(t, ExpectPage(p).ToHaveScreenshot(testContext(t), want))
}

func TestCompareImages(t *testing.T) {
	p := openPage(t, Viewport(200, 100))
	content(t, p, "<body style='margin:0'><div style='width:100px;height:100px;background:rgb(0,0,255)'></div>")
	want, err := p.Screenshot(testContext(t))
	do(t, err)
	script[any](t, p, "document.querySelector('div').style.background = 'rgb(20,20,255)', 0")
	got, err := p.Screenshot(testContext(t))
	do(t, err)

	diff, err := CompareImages(got, want)
	if diff != nil || err != nil {
		t.Errorf("pictures that are nearly equal: %v, %v", diff, err)
	}
	diff, err = CompareImages(got, want, Threshold(0.01))
	do(t, err)
	equal(t, "pixels", diff.Pixels, 10000)
	if len(diff.Diff) == 0 {
		t.Error("Diff is missing")
	}
	diff, err = CompareImages(got, want, Threshold(0.01), MaxDiffRatio(0.5))
	if diff != nil || err != nil {
		t.Errorf("half of the pixels may differ: %v, %v", diff, err)
	}
	_, err = CompareImages(nil, want)
	failsWith(t, err, ErrInvalid, "the picture got cannot be compared: it is empty")
	_, err = CompareImages(got, []byte("text"))
	failsWith(t, err, ErrInvalid, "the picture want cannot be compared")
}

// The scale of a screen belongs to the driver: CSSScale only asks for another one.
func TestZoomOfAPicture(t *testing.T) {
	p := openPage(t, Viewport(200, 100))
	content(t, p, "<body style='margin:0;background:blue'>")
	data, err := p.driver.Screenshot(testContext(t), driver.Shot{Region: driver.Rect{Width: 200, Height: 100}, Zoom: 0.5, Format: "png"})
	do(t, err)
	equal(t, "size", size(picture(t, data)), [2]int{100, 50})
	equal(t, "with one pixel for one", size(shot(t, p, CSSScale())), [2]int{200, 100})
}
