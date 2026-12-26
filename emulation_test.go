package saltimbanque

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func TestSettingsThatAreRefused(t *testing.T) {
	t.Parallel()
	b := launchBrowser(t)
	for want, opts := range map[string][]ContextOption{
		`there is no device "Pixel77", did you mean "Pixel 7"?`:                 {Device("Pixel77")},
		"viewport: invalid argument: a page of 0x5 pixels":                      {Viewport(0, 5)},
		"a page of 3000x3000 pixels has no area or more than 25 million pixels": {Viewport(3000, 3000), DeviceScaleFactor(2)},
		"DeviceScaleFactor of NaN":                                              {DeviceScaleFactor(math.NaN())},
		"DeviceScaleFactor of -1":                                               {DeviceScaleFactor(-1)},
		"Screen of 100x0 pixels":                                                {Screen(100, 0)},
		"with NoViewport the window decides, so leave out Device, Mobile":       {Device("Pixel 7"), NoViewport()},
		`color scheme "blue" is none of light, dark, no-preference`:             {ColorScheme("blue")},
		`"X Mine" is not a name of a header`:                                    {Headers(http.Header{"X Mine": {"a"}})},
		"a latitude goes from -90 to 90, not 91":                                {WithGeolocation(Geolocation{Latitude: 91})},
		"a longitude goes from -180 to 180, not NaN":                            {WithGeolocation(Geolocation{Longitude: math.NaN()})},
		"an accuracy of -1 meters":                                              {WithGeolocation(Geolocation{Accuracy: -1})},
		`there is no permission "clipboard", only accelero`:                     {Permissions("camera", "clipboard")},
		"the value of the header X-Mine has a line break":                       {Headers(http.Header{"X-Mine": {"a\r\nb: c"}})},
	} {
		_, err := b.NewContext(t.Context(), opts...)
		failsWith(t, err, ErrInvalid, want)
	}

	p, err := b.NewPage(t.Context(), DeviceScaleFactor(2))
	do(t, err)
	failsWith(t, p.SetViewport(t.Context(), 0, 5), ErrInvalid, "a page of 0x5 pixels")
	failsWith(t, p.SetViewport(t.Context(), 3000, 3000), ErrInvalid, "more than 25 million pixels")
	failsWith(t, p.EmulateMedia(t.Context(), Contrast("less")), ErrInvalid, `emulate media: `, `contrast "less" is none of more, no-preference`)
	failsWith(t, p.SetHeaders(t.Context(), http.Header{"a:b": {"c"}}), ErrInvalid, `set headers: `, `"a:b" is not a name of a header`)
	failsWith(t, p.Context().SetHeaders(t.Context(), http.Header{"": {"c"}}), ErrInvalid, `"" is not a name of a header`)
	failsWith(t, p.Context().GrantPermissions(t.Context(), []string{"camera"}, "shop.test"), ErrInvalid,
		`grant permissions: `, `"shop.test" is not an origin: write one such as https://shop.test`)
	failsWith(t, p.Context().SetGeolocation(t.Context(), Geolocation{Latitude: -91}), ErrInvalid, "set the geolocation: ")
	width, height := p.ViewportSize()
	equal(t, "size after what was refused", fmt.Sprint(width, height), "1280 720")

	c := p.Context()
	do(t, p.Close())
	failsWith(t, p.SetViewport(t.Context(), 100, 100), ErrClosed)
	do(t, c.Close())
	failsWith(t, c.SetHeaders(t.Context(), nil), ErrClosed)
	failsWith(t, c.GrantPermissions(t.Context(), []string{"camera"}), ErrClosed)
	failsWith(t, c.ClearPermissions(t.Context()), ErrClosed)
}

// A page that opens while the settings of its context change must not miss the change.
func TestSettingsWhilePagesOpen(t *testing.T) {
	t.Parallel()
	server, err := testserver.New()
	do(t, err)
	t.Cleanup(server.Close)
	c, err := launchBrowser(t).NewContext(t.Context())
	do(t, err)
	for i := range 10 {
		pages := make(chan *Page, 3)
		failed := make(chan error, 4)
		for range cap(pages) {
			go func() {
				p, err := c.NewPage(t.Context())
				pages <- p
				failed <- err
			}()
		}
		go func() { failed <- c.SetHeaders(t.Context(), http.Header{"X-Round": {fmt.Sprint(i)}}) }()
		for range cap(failed) {
			do(t, <-failed)
		}
		for n := range cap(pages) {
			p := <-pages
			path := fmt.Sprintf("/round-%d-%d", i, n)
			server.Handle(path, testserver.Route{Body: "hi"})
			openAt(t, p, server.Prefix+path)
			equal(t, path, server.Sent(path).Get("X-Round"), fmt.Sprint(i))
			do(t, p.Close())
		}
	}
}

// Pictures and clicks use the pixels of the page, and a phone draws several for each.
func TestPicturesOfAPhone(t *testing.T) {
	t.Parallel()
	p := openPage(t, Device("Pixel 7"))
	content(t, p, `<meta name="viewport" content="width=device-width"><body style="margin:0"><div style="width:100px; height:4000px; background:red">`)
	size := func(opts ...ScreenshotOption) string {
		picture, err := p.Screenshot(testContext(t), opts...)
		do(t, err)
		config, err := png.DecodeConfig(bytes.NewReader(picture))
		do(t, err)
		return fmt.Sprintf("%dx%d", config.Width, config.Height)
	}
	equal(t, "screen", size(), "1082x2202")
	equal(t, "full page", size(FullPage()), "1082x10500")
	content(t, p, `<body style="margin:0; width:3000px; height:9000px">`)
	_, err := p.Screenshot(testContext(t), FullPage())
	failsWith(t, err, ErrInvalid, "million pixels, and the limit is 25 million")
}

// A phone draws a page without a viewport smaller, and the options of a picture count in the
// pixels of its screen, which are 412x839 here.
func TestOptionsOfPicturesOfAPhone(t *testing.T) {
	t.Parallel()
	const secret = "sk_live_1234"
	for name, viewport := range map[string]string{"page of its size": "<meta name=viewport content='width=device-width'>", "wide page": ""} {
		t.Run(name, func(t *testing.T) {
			p := openPage(t, Device("Pixel 7"))
			content(t, p, `<!doctype html>`+viewport+`<style>body { margin: 0; font: 6vw monospace } i { position: absolute; left: 50vw; top: 50vw; width: 25vw; height: 25vw; background: blue }</style><p>`+secret+`</p><i></i>`)
			equal(t, "screen", size(shot(t, p, CSSScale())), [2]int{412, 839})
			for _, options := range [][]ScreenshotOption{nil, {CSSScale()}} {
				part := shot(t, p, append(options, Clip(Rect{206, 206, 103, 50}))...)
				if len(options) > 0 {
					equal(t, "part", size(part), [2]int{103, 50})
				}
				last := part.Bounds().Max
				for _, at := range []image.Point{{2, 2}, {last.X - 3, 2}, {2, last.Y - 3}, {last.X - 3, last.Y - 3}} {
					equal(t, fmt.Sprint("colour at ", at), pixel(part, at.X, at.Y), blue)
				}
				if darkPixels(shot(t, p, options...)) == 0 {
					t.Error("the page does not show the text")
				}
				for _, more := range []ScreenshotOption{Clip(Rect{0, 0, 412, 200}), FullPage(), Transparent()} {
					if n := darkPixels(opaque(shot(t, p, append(options, more, MaskText(secret))...))); n != 0 {
						t.Errorf("%d pixels of the text are left", n)
					}
				}
			}
		})
	}
}

func TestNavigationTimeout(t *testing.T) {
	t.Parallel()
	server, err := testserver.New()
	do(t, err)
	t.Cleanup(server.Close)
	server.Handle("/slow", testserver.Route{Stall: true})
	p := openPage(t, NavigationTimeout(1))
	_, err = p.Goto(context.Background(), server.Prefix+"/slow")
	failsWith(t, err, context.DeadlineExceeded)
	if !strings.Contains(err.Error(), "goto") {
		t.Errorf("the error does not name the call: %v", err)
	}
	do(t, p.Locator("html").Hover(context.Background())) // it has the limit of actions
}

// Nobody has told the position, so a page that may read it must not get that of the machine.
func TestPositionThatNobodyGave(t *testing.T) {
	t.Parallel()
	server, err := testserver.New()
	do(t, err)
	t.Cleanup(server.Close)
	p := openPage(t, Permissions("geolocation"))
	openAt(t, p, server.Prefix+"/empty.html")
	const code = "new Promise(done => navigator.geolocation.getCurrentPosition(() => done(0), e => done(e.code)))"
	equal(t, "error", script[int](t, p, code), 2) // POSITION_UNAVAILABLE
	do(t, p.Context().SetGeolocation(t.Context(), Geolocation{Latitude: 1}))
	equal(t, "error", script[int](t, p, code), 0)
	do(t, p.Context().ClearGeolocation(t.Context()))
	equal(t, "error", script[int](t, p, code), 2)
}

// The browser answers before its network process knows, and a request can be faster.
func TestOfflineHoldsAtOnce(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	for i := range 100 {
		offline := i%2 == 0
		do(t, p.context.SetOffline(testContext(t), offline))
		equal(t, "a request fails", script[bool](t, p, "fetch('/empty.html').then(() => false, () => true)"), offline)
	}
}
