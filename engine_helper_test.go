package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// stepLimit bounds every test: many of them only prove that a call returns.
const stepLimit = 30 * time.Second

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), stepLimit)
	t.Cleanup(cancel)
	return ctx
}

// processOf returns the process of a browser that Launch has started.
func processOf(b *Browser) *process { return b.host.(*process) }

// launchTest is Launch for a test. See testserver.Launch.
func launchTest(ctx context.Context, opts ...LaunchOption) (*Browser, error) {
	return testserver.Launch(func() (*Browser, error) { return Launch(ctx, opts...) })
}

func launchBrowser(t *testing.T, opts ...LaunchOption) *Browser {
	t.Helper()
	testserver.Browser(t)
	b, err := launchTest(testContext(t), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := b.Close(); err != nil {
			t.Error(err)
		}
	})
	return b
}

func openPage(t *testing.T, opts ...ContextOption) *Page {
	t.Helper()
	return pageOf(t, launchBrowser(t), opts...)
}

func pageOf(t *testing.T, b *Browser, opts ...ContextOption) *Page {
	t.Helper()
	p, err := b.NewPage(testContext(t), opts...)
	if err != nil {
		t.Fatal(err)
	}
	traceTest(t, p)
	return p
}

// traceTest keeps a trace of the test in the directory that SALTIMBANQUE_TEST_TRACES names, to
// see that the recorder changes nothing and that Playwright opens all of them. Tests that count
// commands or record a trace themselves fail then.
func traceTest(t *testing.T, p *Page) {
	dir := os.Getenv("SALTIMBANQUE_TEST_TRACES")
	if dir == "" {
		return
	}
	tracing := p.Context().Tracing()
	if err := tracing.Start(testContext(t), TraceTitle(t.Name())); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), stepLimit)
		defer cancel()
		name := fmt.Sprintf("%s-%s.zip", strings.ReplaceAll(t.Name(), "/", "-"), randomID())
		if err := tracing.Stop(ctx, filepath.Join(dir, name)); err != nil && !errors.Is(err, ErrClosed) {
			t.Errorf("the trace: %v", err)
		}
	})
}

// isolatedPage puts frames of another site in their own process.
func isolatedPage(t *testing.T, opts ...ContextOption) *Page {
	t.Helper()
	return pageOf(t, launchBrowser(t, WithChromium(ChromiumOptions{Args: []string{"--site-per-process"}})), opts...)
}

func openAt(t *testing.T, p *Page, address string, opts ...GotoOption) *Response {
	t.Helper()
	res, err := p.Goto(testContext(t), address, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func content(t *testing.T, p *Page, html string) {
	t.Helper()
	if err := p.SetContent(testContext(t), html); err != nil {
		t.Fatal(err)
	}
}

func script[T any](t *testing.T, p *Page, js string, args ...any) T {
	t.Helper()
	var v T
	if err := p.Evaluate(testContext(t), js, &v, args...); err != nil {
		t.Fatal(err)
	}
	return v
}

// eventually waits for something that has no event.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

func equal[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func errorHas(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want one with %q", parts)
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err, part)
		}
	}
}

// element returns the first match of a CSS selector in the isolated world.
func element(t *testing.T, f *Frame, css string) *handle {
	t.Helper()
	h, _, err := f.evalHandle(testContext(t), utilityWorld, "function(s) { return document.querySelector(s) }", css)
	if err != nil || h == nil {
		t.Fatalf("element %s: %v", css, err)
	}
	return h
}

func center(t *testing.T, h *handle) point {
	t.Helper()
	box, err := h.box(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	r := box.bounds()
	return point{r.X + r.Width/2, r.Y + r.Height/2}
}

// press clicks the centre of an element, waiting as an action does, without its checks.
func press(ctx context.Context, t *testing.T, h *handle) error {
	t.Helper()
	p := h.frame().page
	if err := p.settle(ctx); err != nil {
		return err
	}
	b := p.beginBarrier()
	defer b.end()
	if err := p.clickAt(ctx, h.frame(), center(t, h), "left", 1, 0); err != nil {
		return err
	}
	return b.wait(ctx)
}

func pressCSS(t *testing.T, p *Page, css string) {
	t.Helper()
	if err := press(testContext(t), t, element(t, p.mainFrame(), css)); err != nil {
		t.Fatal(err)
	}
}

func startServer(t *testing.T) *testserver.Server { return testserver.Start(t) }

// quickest returns the shortest time of a few runs. A slow machine makes one of them late, what is
// wrong with the engine all of them. It stops at the first one within the limit.
func quickest(limit time.Duration, run func()) time.Duration {
	best := time.Duration(math.MaxInt64)
	for tries := 0; tries < 5 && best > limit; tries++ {
		began := time.Now()
		run()
		best = min(best, time.Since(began))
	}
	return best
}
