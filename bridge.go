package saltimbanque

import (
	"context"
	"errors"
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
	bridge.RecordVideo = func(ctx context.Context, page any, v bridge.Video) (func(context.Context, io.Writer) (bridge.VideoFile, error), error) {
		return recordVideo(ctx, page.(*Page), v)
	}
	bridge.WithoutMarks = func(ctx context.Context, page any, fn func() error) error {
		return page.(*Page).withoutMarks(ctx, fn)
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
