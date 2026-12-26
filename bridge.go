package saltimbanque

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/nanostack-dev/saltimbanque/internal/bridge"
)

func init() {
	bridge.IsNot = func(target any) bool {
		_, not := expected(target)
		return not
	}
	bridge.StillPicture = func(ctx context.Context, target, options any) ([]byte, error) {
		return stillPicture(ctx, target, options.([]CompareOption))
	}
	bridge.StillAria = func(ctx context.Context, target any) (snapshot string, err error) {
		l, _ := expected(target)
		err = Eventually(ctx, func(ctx context.Context) error {
			before := snapshot
			var err error
			if snapshot, err = l.AriaSnapshot(ctx); err == nil && snapshot != before {
				err = errors.New("the accessible content still changes")
			}
			return err
		})
		return snapshot, err
	}
	bridge.HoldsSecret = func(c any, text string) bool {
		return c.(*BrowserContext).secrets.Holds(context.Background(), text)
	}
	bridge.RecordVideo = func(page any, format string, withSecrets bool) (func(context.Context, io.Writer) error, error) {
		return recordVideo(page.(*Page), format, withSecrets)
	}
	bridge.Videos = func(c any) any { return c.(*BrowserContext).allVideos() }
	bridge.DropVideos = func(c any) {
		for _, v := range c.(*BrowserContext).allVideos() {
			v.drop()
		}
	}
	bridge.TempDir = func(c any) (string, func() error, error) { return c.(*BrowserContext).browser.tempDir() }
	bridge.SaveTrace = func(tracing any, path string) {
		t := tracing.(*Tracing)
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.now != nil {
			t.now.atClose = path
		}
	}
}

// expected returns the locator of an expectation, which for a page is the root of its document.
func expected(target any) (l *Locator, not bool) {
	if e, ok := target.(*Expectation); ok {
		return e.target, e.not
	}
	e := target.(*PageExpectation)
	return e.page.documentRoot(), e.not
}

func recordVideo(p *Page, format string, withSecrets bool) (stop func(context.Context, io.Writer) error, err error) {
	kind, program := "."+cmp.Or(format, videoExt[1:]), ""
	if encoders[kind] == nil {
		return nil, fmt.Errorf("%w: a video is mp4, webm or gif, not %q", ErrInvalid, format)
	}
	if kind != videoExt {
		if program, err = findFFmpeg(kind); err != nil {
			return nil, err
		}
	}
	cfg := newVideoConfig(nil)
	cfg.withSecrets = withSecrets
	p.browser.mu.Lock()
	v := p.startVideo(cfg)
	p.browser.mu.Unlock()
	if isClosed(v.over) { // it cannot begin
		return nil, v.err
	}
	return func(ctx context.Context, to io.Writer) error {
		v.end()
		if program != "" {
			return errors.Join(cmp.Or(v.export(ctx, program, to, kind, exportConfig{speed: 1}), v.cut), v.forget(ctx))
		}
		in, err := v.Open(ctx)
		if err != nil {
			return err
		}
		_, err = io.Copy(to, in)
		return errors.Join(cmp.Or(err, in.Close()), v.forget(ctx)) // ErrVideoCut says that all is written
	}, nil
}

func stillPicture(ctx context.Context, target any, options []CompareOption) ([]byte, error) {
	l, _ := expected(target)
	cfg, err := newCompareConfig(options)
	take := (*pictureCheck).ofPage
	if _, ok := target.(*Expectation); ok && err == nil {
		take, err = (*pictureCheck).ofElement, cfg.checkElement()
	}
	if err != nil {
		return nil, l.invalidOption(havePicture, err)
	}
	c := &pictureCheck{cfg: cfg}
	err = c.expect(ctx, l, take)
	return c.lastFile, err
}
