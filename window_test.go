package saltimbanque

import (
	"context"
	"os"
	"runtime"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// The windows would come up in front of whoever sits at a Mac or at Windows. On Linux, run the
// tests under xvfb-run.
func needsDisplay(t *testing.T) LaunchOption {
	t.Helper()
	if runtime.GOOS != "linux" || os.Getenv("DISPLAY") == "" {
		t.Skip("needs Linux and a display")
	}
	return Executable(testserver.FullBrowser(t))
}

const sizes = "() => [innerWidth, innerHeight, screen.width, screen.height, devicePixelRatio]"

func TestWindow(t *testing.T) {
	full := needsDisplay(t)
	s := startServer(t)
	b, err := launchTest(testContext(t), full, Headed())
	do(t, err)
	t.Cleanup(func() { do(t, b.Close()) })
	open := func(opts ...ContextOption) *Page {
		t.Helper()
		p, err := b.NewPage(testContext(t), opts...)
		do(t, err)
		openAt(t, p, s.Prefix+"/empty.html")
		return p
	}

	p := open(Viewport(800, 600), Screen(1000, 900))
	equal(t, "sizes", script[[5]float64](t, p, sizes), [5]float64{800, 600, 1000, 900, 1})
	do(t, p.SetViewport(testContext(t), 640, 480))
	equal(t, "size after SetViewport", script[[2]int](t, p, "() => [innerWidth, innerHeight]"), [2]int{640, 480})
	around := script[[2]int](t, p, "() => [outerWidth - innerWidth, outerHeight - innerHeight]")
	if around[0] < 0 || around[0] > 40 || around[1] < 40 || around[1] > 160 {
		t.Errorf("the window is %v larger than the page", around)
	}
	popup, err := p.Popup(testContext(t), func(ctx context.Context) error {
		return p.Evaluate(ctx, "() => { open('about:blank', '', 'width=300,height=200') }", nil)
	})
	do(t, err)
	equal(t, "size of a popup", script[[2]int](t, popup, "() => [innerWidth, innerHeight]"), [2]int{300, 200})

	phone := open(Device("Pixel 7"))
	equal(t, "scale and touch", script[[2]float64](t, phone, "() => [devicePixelRatio, navigator.maxTouchPoints]"), [2]float64{2.625, 1})
	do(t, phone.SetContent(testContext(t), `<meta name="viewport" content="width=device-width"><button onclick="this.textContent = 'done'">go</button>`))
	do(t, phone.Locator("button").Click(testContext(t)))
	equal(t, "button", script[string](t, phone, "document.querySelector('button').textContent"), "done")

	natural := script[[2]int](t, open(NoViewport()), "() => [innerWidth, innerHeight]")
	if natural[0] < 200 || natural[1] < 200 {
		t.Errorf("a page without a viewport is %v", natural)
	}
}

// A browser with a window has the clipboard of the machine. A page can write to it, but not read it.
func TestClipboardOfTheMachine(t *testing.T) {
	full := needsDisplay(t)
	b, err := launchTest(testContext(t), full, Headed())
	do(t, err)
	t.Cleanup(func() { do(t, b.Close()) })
	_, err = b.NewPage(testContext(t), Permissions("clipboard-read"))
	failsWith(t, err, ErrInvalid, "clipboard of the machine", "clipboard-write")
	p, err := b.NewPage(testContext(t), Permissions("clipboard-write"))
	do(t, err)
	openAt(t, p, startServer(t).Prefix+"/empty.html")
	failsWith(t, p.Context().GrantPermissions(testContext(t), []string{"clipboard-read"}), ErrInvalid, "clipboard of the machine")
	content(t, p, `<button onclick="navigator.clipboard.writeText('hello').then(() => this.textContent = 'copied')">Copy</button>`)
	do(t, p.Locator("button").Click(testContext(t)))
	do(t, Expect(p.Locator("button")).ToHaveText(testContext(t), "copied"))
	equal(t, "read", script[bool](t, p, "() => navigator.clipboard.readText().then(() => true, () => false)"), false)
}

func TestWindowOfProfile(t *testing.T) {
	c := launchPersistent(t, t.TempDir(), needsDisplay(t), Headed(), Viewport(500, 400))
	p := c.Pages()[0]
	equal(t, "size", script[[2]int](t, p, "() => [innerWidth, innerHeight]"), [2]int{500, 400})
	do(t, p.Close()) // the last window: the browser stays
	p, err := c.NewPage(testContext(t))
	do(t, err)
	equal(t, "size of the next page", script[[2]int](t, p, "() => [innerWidth, innerHeight]"), [2]int{500, 400})
}

func TestWindowWithoutDisplay(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	_, err := Launch(testContext(t), Executable(testserver.FullBrowser(t)), Headed())
	errorHas(t, err, "there is no display: drop the Headed option or run under xvfb-run")
}
