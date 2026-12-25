package saltimbanque

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func TestFramesOfAPage(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/frames/nested-frames.html")
	inner := p.Frame("uno")
	if inner == nil || inner.ParentFrame() != p.Frame("2frames") || inner.Page() != p {
		t.Fatalf("frame uno is %v", inner)
	}
	if p.Frame("nobody") != nil || p.MainFrame().Owner() != nil || p.MainFrame() != p.Frames()[0] {
		t.Error("the main frame is another one")
	}
	found, err := p.FrameByURL(testContext(t), "**/two-frames.html")
	if err != nil || found != p.Frame("2frames") {
		t.Errorf("by address: %v %v", found, err)
	}
	// This expression runs in the page, because Go does not have it.
	if found, err = p.FrameByURL(testContext(t), Regex{Source: "(?<!-)frame\\.html$"}); err != nil || !strings.HasSuffix(found.URL(), "/frames/frame.html") {
		t.Errorf("by expression: %v %v", found, err)
	}
	_, err = p.FrameByURL(testContext(t), "**/other")
	errorHas(t, err, "find frame **/other: no frame has this address", "/frames/two-frames.html")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("not ErrNotFound: %v", err)
	}
	if _, err = p.FrameByURL(testContext(t), 7); !errors.Is(err, ErrInvalid) {
		t.Errorf("not ErrInvalid: %v", err)
	}
	children := p.MainFrame().ChildFrames()
	children[0] = nil // it is a copy
	equal(t, "children", p.MainFrame().ChildFrames()[0] != nil, true)
}

func TestLocatorOfAFrame(t *testing.T) {
	s := startServer(t)
	p := isolatedPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	content(t, p, `<button>outside</button><iframe name=one src="`+s.Cross+`/empty.html"></iframe><iframe id=two srcdoc="<p>text</p>"></iframe>`)
	one, two := p.Frame("one"), p.Frame("two")
	ctx := testContext(t)
	if err := one.SetContent(ctx, "<div><button>inside</button></div><button>other</button>"); err != nil {
		t.Fatal(err)
	}
	// What is built on the page means the same in the frame, as with a FrameLocator.
	button := one.GetByRole("button").And(p.GetByText("inside"))
	text, err := button.TextContent(ctx)
	if err != nil || text != "inside" {
		t.Errorf("text %q, %v", text, err)
	}
	equal(t, "written", button.String(), `frame("one").getByRole("button").and(getByText("inside"))`)
	equal(t, "owner written", two.Owner().String(), `frame("two").owner()`)
	if _, err := one.GetByRole("button").And(two.GetByText("inside")).Count(ctx); err == nil || !strings.Contains(err.Error(), "another frame") {
		t.Errorf("a locator of another frame: %v", err)
	}
	image, err := two.Owner().Screenshot(ctx, Mask(two.GetByText("text")))
	if err != nil || len(image) == 0 {
		t.Errorf("no picture: %v", err)
	}
	for _, l := range []*Locator{one.Owner(), p.Locator("body").Locator("iframe").And(one.Owner()), p.Locator("button").Or(one.Owner()).Last()} {
		name, _, err := l.GetAttribute(ctx, "name")
		if err != nil {
			t.Error(err)
		}
		if l != one.Owner() && name != "one" && name != "" {
			t.Errorf("%v is %q", l, name)
		}
	}
	inside, err := one.Owner().ContentFrame().GetByText("inside").Count(ctx)
	if err != nil || inside != 1 {
		t.Errorf("through its owner: %d, %v", inside, err)
	}
	if ok, err := two.Owner().Locator("p").IsVisible(ctx); ok || err != nil {
		t.Errorf("an element is in the iframe element: %v %v", ok, err)
	}

	script[any](t, p, "document.querySelector('iframe').remove()")
	for what, err := range map[string]error{
		"click":       one.GetByRole("button").Click(ctx),
		"is hidden":   Expect(one.GetByRole("button")).ToBeHidden(ctx),
		"is visible":  second(one.GetByRole("button").IsVisible(ctx)),
		"owner":       second(one.Owner().Count(ctx)),
		"title":       second(one.Title(ctx)),
		"load state":  one.WaitForLoadState(ctx, Load),
		"set content": one.SetContent(ctx, "x"),
	} {
		if !errors.Is(err, ErrClosed) || !strings.HasSuffix(err.Error(), ": the frame is gone") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if len(one.ChildFrames()) != 0 || one.ParentFrame() != nil || !one.Detached() || two.Detached() {
		t.Error("the frame does not know that it is gone")
	}
}

func second[T any](_ T, err error) error { return err }

// What waits in a frame ends with it, and not with its own time.
func TestFrameGoesWhileSomethingWaits(t *testing.T) {
	s := startServer(t)
	s.Handle("/stall", testserver.Route{Stall: true})
	p := openPage(t)
	for what, wait := range map[string]func(context.Context, *Frame) error{
		"evaluate":    func(ctx context.Context, f *Frame) error { return f.Evaluate(ctx, "new Promise(() => {})", nil) },
		"wait":        func(ctx context.Context, f *Frame) error { return f.WaitForURL(ctx, "**/other") },
		"click":       func(ctx context.Context, f *Frame) error { return f.Locator("#other").Click(ctx) },
		"expect":      func(ctx context.Context, f *Frame) error { return Expect(f.Locator("#other")).ToBeVisible(ctx) },
		"set content": func(ctx context.Context, f *Frame) error { return f.SetContent(ctx, "<img src=/stall>") },
	} {
		openAt(t, p, s.Prefix+"/frames/one-frame.html")
		done := make(chan error, 1)
		go func() { done <- wait(testContext(t), p.Frames()[1]) }()
		script[any](t, p, "new Promise(done => setTimeout(done, 100)).then(() => document.querySelector('iframe').remove())")
		select {
		case err := <-done:
			if !errors.Is(err, ErrClosed) || !strings.Contains(err.Error(), "the frame is gone") {
				t.Errorf("%s: %v", what, err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s still waits", what)
		}
	}
}

func errorOf(_ *Response, err error) error { return err }

func TestOptionsOfNavigations(t *testing.T) {
	s := startServer(t)
	p := openPage(t, Headers(http.Header{"referer": {"https://example.com/"}}))
	_, err := p.Goto(testContext(t), s.Prefix+"/empty.html", Referer("https://example.org/"))
	errorHas(t, err, "goto", "has a Referer already")
	for what, err := range map[string]error{
		"set content": p.SetContent(testContext(t), "x", Referer("https://example.com/")),
		"wait":        p.WaitForURL(testContext(t), "**", KeepBody()),
		"state":       p.WaitForURL(testContext(t), "**", Until("idle")),
		"reload":      errorOf(p.Reload(testContext(t), Referer("https://example.com/"))),
		"go back":     errorOf(p.GoBack(testContext(t), Referer("https://example.com/"))),
	} {
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := p.WaitForURL(testContext(t), "**", Until(Commit)); err != nil {
		t.Error(err)
	}
}
