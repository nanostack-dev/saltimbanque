package saltimbanque

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func TestScreencastOptions(t *testing.T) {
	p := openPage(t)
	for name, opts := range map[string][]ScreencastOption{
		"nothing gets the pictures": nil,
		"add VideoFile or OnFrame":  {FPS(3)},
		`"a.avi": the video`:        {VideoFile("a.avi")},
		"FrameQuality of 101":       {VideoFile("a.mp4"), FrameQuality(101)},
		"FPS of 0":                  {VideoFile("a.mp4"), FPS(0)},
		"VideoSize of 1 by 5":       {VideoFile("a.mp4"), VideoSize(1, 5)},
		`Position "middle"`:         {VideoFile("a.mp4"), VideoActions(ActionStyle{Position: "middle"})},
		"Duration of -1s":           {VideoFile("a.mp4"), VideoActions(ActionStyle{Duration: -time.Second})},
	} {
		failsWith(t, p.Screencast().Start(testContext(t), opts...), ErrInvalid, name)
	}
	_, err := p.Screencast().ShowActions(testContext(t), ActionStyle{Position: "middle"})
	failsWith(t, err, ErrInvalid, "top-left")
	_, err = p.Screencast().ShowOverlay(testContext(t), "x", -1)
	failsWith(t, err, ErrInvalid)
	failsWith(t, p.Screencast().ShowChapter(testContext(t), "x", "", -1), ErrInvalid)
	do(t, p.Screencast().Stop(testContext(t)))
}

// A page can have a trace with pictures, the video of its context and a screencast at once.
func TestTraceVideoAndScreencastTogether(t *testing.T) {
	p := openPage(t, Viewport(320, 240), RecordVideo())
	dir, ctx := t.TempDir(), testContext(t)
	do(t, p.Context().Tracing().Start(ctx))
	var last atomic.Pointer[ScreencastFrame]
	do(t, p.Screencast().Start(ctx, VideoFile(filepath.Join(dir, "deep/cast.mp4")), OnFrame(func(f ScreencastFrame) { last.Store(&f) })))
	content(t, p, "<body style='background: red'>")
	eventually(t, "the last picture is red", func() bool {
		f := last.Load()
		if f == nil {
			return false
		}
		image, err := jpeg.Decode(bytes.NewReader(f.JPEG))
		do(t, err)
		r, g, _, _ := image.At(160, 120).RGBA()
		return r>>8 > 200 && g>>8 < 60
	})
	do(t, p.Screencast().Stop(ctx))
	content(t, p, "<body style='background: blue'>")
	do(t, p.Context().Tracing().Stop(ctx, filepath.Join(dir, "trace.zip")))
	do(t, p.Close())
	do(t, p.Video().SaveAs(ctx, filepath.Join(dir, "all.mp4")))
	equal(t, "videos that are left", len(p.Context().allVideos()), 1)
	z, err := zip.OpenReader(filepath.Join(dir, "trace.zip"))
	do(t, err)
	defer z.Close()
	equal(t, "pictures in the trace", slices.ContainsFunc(z.File, func(f *zip.File) bool { return strings.HasSuffix(f.Name, ".jpeg") }), true)
}

func TestScreencastEndsWithASecret(t *testing.T) {
	p, ctx := openPage(t), testContext(t)
	path := filepath.Join(t.TempDir(), "a.mp4")
	var calls atomic.Int64
	count := OnFrame(func(ScreencastFrame) { calls.Add(1) })

	do(t, p.Screencast().Start(ctx, VideoFile(path)))
	p.Context().AddSecrets("correct horse")
	errorHas(t, p.Screencast().Stop(ctx), "VideoWithSecrets")
	equal(t, "a file", exists(path), false)

	errorHas(t, p.Screencast().Start(ctx, count), "VideoWithSecrets")
	equal(t, "calls", calls.Load(), 0)
	do(t, p.Screencast().Start(ctx, count, VideoFile(path), VideoWithSecrets()))
	content(t, p, "correct horse")
	eventually(t, "a picture", func() bool { return calls.Load() > 0 })
	do(t, p.Screencast().Stop(ctx))
	equal(t, "a file", exists(path), true)

	other := openPage(t)
	calls.Store(0)
	do(t, other.Screencast().Start(ctx, count))
	eventually(t, "a picture", func() bool { return calls.Load() > 0 })
	other.Context().AddSecrets("correct horse")
	content(t, other, "correct horse")
	eventually(t, "the end", func() bool {
		c := other.cast.now
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.over
	})
	errorHas(t, other.Screencast().Stop(ctx), "VideoWithSecrets")
}

func TestStopInOnFrame(t *testing.T) {
	p, ctx := openPage(t), testContext(t)
	stopped := make(chan error, 9)
	do(t, p.Screencast().Start(ctx, OnFrame(func(ScreencastFrame) { stopped <- p.Screencast().Stop(ctx) })))
	do(t, <-stopped)
	content(t, p, "<body style='background: red'>")
	do(t, p.Screencast().Start(ctx, OnFrame(func(ScreencastFrame) {}))) // it is free again
	equal(t, "more calls", len(stopped), 0)
	do(t, p.Close())
	do(t, p.Screencast().Stop(ctx))
	failsWith(t, p.Screencast().Start(ctx, OnFrame(func(ScreencastFrame) {})), ErrClosed)
}

// marked returns what is shown now of an action.
func marked(p *Page) (title string, isShown bool) {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	if p.scene.mark == nil {
		return "", false
	}
	return p.scene.mark.Title, true
}

func TestShowActions(t *testing.T) {
	p, ctx := openPage(t), testContext(t)
	p.Context().AddSecrets("correct horse")
	content(t, p, `<body style="margin:0"><iframe style="border:0;position:absolute;left:100px;top:100px" srcdoc='<body style="margin:0"><button>correct horse</button>'></iframe><input>`)
	p.Context().observe(&observer{aimed: func(context.Context, *action, *aimed, point) {
		_, isShown := marked(p)
		equal(t, "it is over before the action", isShown, false)
	}})
	marks, err := p.Screencast().ShowActions(ctx, ActionStyle{Duration: 300 * time.Millisecond, Highlight: "outline: 1px solid red"})
	do(t, err)
	for want, act := range map[string]func() error{
		`click frameLocator("iframe").getByRole("button", "***")`: func() error { return p.FrameLocator("iframe").GetByRole("button", Name("correct horse")).Click(ctx) },
		`fill locator("input")`:                                   func() error { return p.Locator("input").Fill(ctx, "typed") },
		"type":                                                    func() error { return p.Keyboard().Type(ctx, "typed") },
		"mouse wheel":                                             func() error { return p.Mouse().Wheel(ctx, 0, 1) },
	} {
		done := make(chan error, 1)
		began := time.Now()
		go func() { done <- act() }()
		eventually(t, want, func() bool { _, isShown := marked(p); return isShown })
		title, _ := marked(p)
		if !strings.HasPrefix(title, strings.SplitN(want, "(", 2)[0]) || strings.Contains(title, "horse") || strings.Contains(title, "typed") {
			t.Errorf("%q, want %q", title, want)
		}
		do(t, <-done)
		if took := time.Since(began); took < 300*time.Millisecond {
			t.Errorf("%s: only %v", want, took)
		}
	}
	// A look or a trial is no action.
	const limit = 300 * time.Millisecond
	if took := quickest(limit, func() {
		do(t, p.Locator("input").Click(ctx, Trial()))
		_, err = p.Locator("input").Count(ctx)
		do(t, err)
	}); took > limit {
		t.Errorf("%v for a look", took)
	}
	marks.Stop()
	marks.Stop()
	if took := quickest(limit, func() { do(t, p.Locator("input").Click(ctx)) }); took > limit {
		t.Errorf("%v after Stop", took)
	}
}

// An element that is not there yet, and one that jumps while it is shown.
func TestShowActionsOfRestlessElements(t *testing.T) {
	p, ctx := openPage(t), testContext(t)
	_, err := p.Screencast().ShowActions(ctx, ActionStyle{Duration: 300 * time.Millisecond})
	do(t, err)
	content(t, p, `<body><script>
		setTimeout(() => { document.body.innerHTML = '<input id=a>'; }, 400);
	</script>`)
	done := make(chan error, 1)
	go func() { done <- p.Locator("input").Fill(ctx, "x") }()
	eventually(t, "the mark", func() bool { _, isShown := marked(p); return isShown })
	equal(t, "the element is there then", script[int](t, p, "document.querySelectorAll('input').length"), 1)
	do(t, <-done)

	content(t, p, `<body><button style="position:absolute;left:0;top:0" onclick="window.clicked = true">x</button><script>
		setTimeout(() => { document.querySelector('button').style.left = '300px'; }, 200);
	</script>`)
	do(t, p.Locator("button").Click(ctx))
	equal(t, "clicked", script[bool](t, p, "window.clicked"), true)
}

func TestVideoActions(t *testing.T) {
	p := openPage(t, RecordVideo(VideoActions(ActionStyle{Duration: 300 * time.Millisecond})))
	ctx := testContext(t)
	content(t, p, `<button onclick="window.open('about:blank')">x</button>`)
	began := time.Now()
	popup, err := p.Popup(ctx, func(ctx context.Context) error { return p.Locator("button").Click(ctx) })
	do(t, err)
	content(t, popup, "<button>x</button>")
	do(t, popup.Locator("button").Click(ctx))
	if took := time.Since(began); took < 600*time.Millisecond {
		t.Errorf("only %v", took)
	}
	alone := openPage(t)
	content(t, alone, "<button>x</button>")
	do(t, alone.Screencast().Start(ctx, VideoFile(filepath.Join(t.TempDir(), "a.mp4")), VideoActions(ActionStyle{Duration: 300 * time.Millisecond})))
	began = time.Now()
	do(t, alone.Locator("button").Click(ctx))
	do(t, alone.Screencast().Stop(ctx))
	if took := time.Since(began); took < 300*time.Millisecond {
		t.Errorf("only %v", took)
	}
	const limit = 300 * time.Millisecond
	if took := quickest(limit, func() { do(t, alone.Locator("button").Click(ctx)) }); took > limit {
		t.Errorf("%v after Stop", took)
	}
}

// The page allows no script, no style and no HTML from a text, and nothing is left at the end.
func TestOverlaysOnAStrictPage(t *testing.T) {
	p, srv := openPage(t, Viewport(300, 300)), startServer(t)
	ctx := testContext(t)
	srv.Handle("/strict", testserver.Route{Header: map[string]string{
		"Content-Type": "text/html", "Content-Security-Policy": "default-src 'none'; require-trusted-types-for 'script'",
	}, Body: "<!doctype html><body>x"})
	if _, err := p.Goto(ctx, srv.Prefix+"/strict"); err != nil {
		t.Fatal(err)
	}
	before := script[string](t, p, "document.documentElement.outerHTML")
	overlay, err := p.Screencast().ShowOverlay(ctx, `<style>.a { background: red }</style><div class="a" style="position:absolute;inset:0"></div>`, 0)
	do(t, err)
	equal(t, "over it", pixel(shot(t, p), 150, 150), red)
	overlay.Stop()
	overlay.Stop()
	do(t, p.Screencast().ShowChapter(ctx, "a", "b", time.Millisecond))
	equal(t, "nothing is left", script[string](t, p, "document.documentElement.outerHTML"), before)
}

func TestOverlayFailures(t *testing.T) {
	p, ctx := openPage(t), testContext(t)
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	err := p.Screencast().ShowChapter(short, "a", "", time.Minute)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > 10*time.Second {
		t.Error(err)
	}
	equal(t, "layers", len(p.scene.layers), 0)
	ended := make(chan error, 1)
	go func() { ended <- p.Screencast().ShowChapter(ctx, "a", "", time.Minute) }()
	eventually(t, "the chapter", func() bool {
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		return p.scene.drawn && len(p.scene.layers) == 1
	})
	do(t, p.Close())
	failsWith(t, <-ended, ErrClosed)
	_, err = p.Screencast().ShowOverlay(ctx, "x", 0)
	failsWith(t, err, ErrClosed)
}

// Overlays come back however fast the documents follow each other.
func TestOverlayAfterManyDocuments(t *testing.T) {
	p, srv := openPage(t, Viewport(300, 300)), startServer(t)
	ctx := testContext(t)
	_, err := p.Screencast().ShowOverlay(ctx, `<div style="position:absolute;inset:0;background:red"></div>`, 0)
	do(t, err)
	for range 20 {
		if _, err := p.Goto(ctx, srv.Prefix+"/empty.html"); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "the overlay", func() bool { return pixel(shot(t, p), 150, 150) == red })
}
