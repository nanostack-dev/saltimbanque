package saltimbanque

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/imagediff"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// ImageDiff tells how two pictures differ. The error of ToHaveScreenshot holds one.
//
//	err := saltimbanque.ExpectPage(page).ToHaveScreenshot(ctx, want)
//	if diff, ok := errors.AsType[*saltimbanque.ImageDiff](err); ok {
//		return os.WriteFile("diff.png", diff.Diff, 0o600)
//	}
type ImageDiff struct {
	Pixels    int     // how many differ
	Ratio     float64 // the part of all pixels, 0 to 1
	Got, Want []byte  // PNG
	Diff      []byte  // PNG: Want in pale grey, with the pixels that differ in red

	gotSize, wantSize image.Point
	got, want         *image.NRGBA // until paint
}

func (d *ImageDiff) Error() string {
	differ := fmt.Sprintf("%d pixels differ, %.2g %% of the picture", d.Pixels, 100*d.Ratio)
	if d.gotSize != d.wantSize {
		return fmt.Sprintf("the picture has %dx%d pixels, expected %dx%d: %s", d.gotSize.X, d.gotSize.Y, d.wantSize.X, d.wantSize.Y, differ)
	}
	return differ
}

// paint makes Diff, which is not worth it for a picture that is not the last one.
func (d *ImageDiff) paint(threshold float64) error {
	var out bytes.Buffer
	err := png.Encode(&out, imagediff.Draw(d.got, d.want, threshold))
	d.Diff, d.got, d.want = out.Bytes(), nil, nil
	return err
}

// CompareImages compares two PNG files as ToHaveScreenshot does. It returns nil when they
// are equal enough. Pictures of different sizes never are.
//
//saltimbanquetest:plain
func CompareImages(got, want []byte, opts ...DiffOption) (*ImageDiff, error) {
	list := make([]CompareOption, len(opts))
	for i, o := range opts {
		list[i] = o
	}
	c, err := newPictureCheck(want, list)
	if err != nil {
		return nil, err
	}
	picture, err := decodePicture("got", got)
	if err != nil {
		return nil, err
	}
	pixels, equal := c.compare(picture, c.want, c.cfg.threshold)
	if equal {
		return nil, nil //nolint:nilnil // documented: they are equal enough
	}
	diff := c.difference(got, picture, pixels)
	return diff, diff.paint(c.cfg.threshold)
}

// ToHaveScreenshot compares a picture of the element with want, a PNG file such as one of
// Locator.Screenshot. It passes as soon as a picture is equal enough. When two pictures in a
// row are equal, but not to want, the page is at rest and the check fails. The error holds an
// *ImageDiff.
//
// Animations and the text cursor are off. Letters look different in each browser and on each
// system, so compare with a picture of the same ones. Inverted, it passes as soon as a picture
// differs.
//
//	want, err := os.ReadFile("testdata/chart.png")
//	if err != nil {
//		return err
//	}
//	return saltimbanque.Expect(chart).ToHaveScreenshot(ctx, want, saltimbanque.MaxDiffPixels(20))
func (e *Expectation) ToHaveScreenshot(ctx context.Context, want []byte, opts ...CompareOption) error {
	c, err := newPictureCheck(want, opts)
	if err == nil {
		err = c.cfg.checkElement()
	}
	if err != nil {
		return e.target.invalidOption(expectOp(havePicture, e.not), err)
	}
	c.not = e.not
	return c.expect(ctx, e.target, (*pictureCheck).ofElement)
}

// ToHaveScreenshot compares a picture of the page with want, a PNG file such as one of
// Page.Screenshot. The rest is as for an element.
//
//	err := saltimbanque.ExpectPage(page).ToHaveScreenshot(ctx, want, saltimbanque.Mask(page.GetByTestID("clock")))
func (e *PageExpectation) ToHaveScreenshot(ctx context.Context, want []byte, opts ...CompareOption) error {
	c, err := newPictureCheck(want, opts)
	if err != nil {
		return ofPage(e.page.documentRoot().invalidOption(expectOp(havePicture, e.not), err))
	}
	c.not = e.not
	return ofPage(c.expect(ctx, e.page.documentRoot(), (*pictureCheck).ofPage))
}

const havePicture = "have screenshot"

// pictureCheck takes pictures until one is as expected.
type pictureCheck struct {
	cfg  screenshotConfig
	not  bool
	want *image.NRGBA // nil when any picture will do that is equal to the one before it
	file []byte       // of want

	looks    int
	last     *image.NRGBA
	lastFile []byte
}

func newPictureCheck(want []byte, opts []CompareOption) (*pictureCheck, error) {
	cfg, err := newCompareConfig(opts)
	if err != nil {
		return nil, err
	}
	picture, err := decodePicture("want", want)
	if err != nil {
		return nil, err
	}
	c := &pictureCheck{cfg: cfg, want: picture, file: want}
	if size := picture.Rect.Size(); c.accepts(size.X*size.Y, size) {
		return nil, fmt.Errorf("%w: the expected picture has %dx%d pixels, so with MaxDiffPixels(%d) every other one of this size is equal", ErrInvalid, size.X, size.Y, *cfg.maxDiffPixels)
	}
	return c, nil
}

func decodePicture(name string, file []byte) (*image.NRGBA, error) {
	picture, err := imagediff.Decode(file, maxPixels)
	if err != nil {
		return nil, fmt.Errorf("%w: the picture %s cannot be compared: %w", ErrInvalid, name, err)
	}
	return picture, nil
}

// accepts reports whether pictures of a size are equal when so many pixels differ.
func (c *pictureCheck) accepts(pixels int, size image.Point) bool {
	limit := 0.0
	if c.cfg.maxDiffPixels != nil {
		limit = float64(*c.cfg.maxDiffPixels)
	}
	if r := c.cfg.maxDiffRatio; r != nil {
		part := *r * float64(size.X*size.Y)
		if c.cfg.maxDiffPixels == nil || part < limit {
			limit = part
		}
	}
	return float64(pixels) <= limit
}

// compare counts the pixels that differ.
func (c *pictureCheck) compare(a, b *image.NRGBA, threshold float64) (pixels int, equal bool) {
	if a.Rect == b.Rect && bytes.Equal(a.Pix, b.Pix) {
		return 0, true
	}
	pixels = imagediff.Compare(a, b, threshold)
	return pixels, a.Rect == b.Rect && c.accepts(pixels, a.Rect.Size())
}

func (c *pictureCheck) difference(file []byte, got *image.NRGBA, pixels int) *ImageDiff {
	size := got.Rect.Union(c.want.Rect).Size()
	return &ImageDiff{
		Pixels: pixels, Ratio: float64(pixels) / float64(size.X*size.Y),
		Got: file, Want: c.file, gotSize: got.Rect.Size(), wantSize: c.want.Rect.Size(), got: got, want: c.want,
	}
}

// expect runs the check with the default limit of expectations.
func (c *pictureCheck) expect(ctx context.Context, l *Locator, take func(*pictureCheck, context.Context, *spot) ([]byte, error)) error {
	op := expectOp(havePicture, c.not)
	return l.perform(ctx, op, func(ctx context.Context) error {
		ctx, cancel := l.page.expectContext(ctx)
		defer cancel()
		err := attempts{op: op, locator: l, late: true, overlays: true}.run(ctx, func(ctx context.Context, s *spot) error {
			if err := c.pause(ctx); err != nil {
				return err
			}
			file, err := take(c, ctx, s)
			switch {
			case err != nil && ctx.Err() != nil && c.last != nil:
				return ctx.Err() // the picture before this one says more
			case err != nil:
				return err
			}
			return c.judge(file)
		})
		if diff, ok := errors.AsType[*ImageDiff](err); ok {
			if err := diff.paint(c.cfg.threshold); err != nil {
				return err
			}
		}
		return failedCheck(err, ErrExpectation)
	})
}

// lookPauses are the times between two pictures; the last one repeats. They are those of
// Playwright: no event tells that a page looks different, and each picture costs the page time.
var lookPauses = []time.Duration{0, 100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, time.Second}

func (c *pictureCheck) pause(ctx context.Context) error {
	d := lookPauses[min(c.looks, len(lookPauses)-1)]
	c.looks++
	if d == 0 {
		return nil
	}
	return pause(ctx, d)
}

func (c *pictureCheck) ofElement(ctx context.Context, s *spot) ([]byte, error) {
	return s.picture(ctx, c.cfg)
}

func (c *pictureCheck) ofPage(ctx context.Context, s *spot) ([]byte, error) {
	if s.overlays != nil { // the look for the root also looks for overlays
		if _, err := s.wait(ctx); err != nil {
			return nil, err
		}
	}
	file, err := s.page.screenshotPage(ctx, c.cfg)
	if outside, ok := errors.AsType[*outsideError](err); ok && c.cfg.fullPage {
		return nil, &obstacle{kind: ErrNotReady, reason: outside.Error()} // the page can still grow
	}
	return file, err
}

// judge looks at one picture.
func (c *pictureCheck) judge(file []byte) error {
	picture, err := imagediff.Decode(file, maxPixels)
	if err != nil {
		return err
	}
	previous, isStill := c.last, false
	c.last, c.lastFile = picture, file
	if previous != nil { // without the threshold, because colours can change slowly
		_, isStill = c.compare(picture, previous, 0)
	}
	if c.want == nil {
		if isStill {
			return nil
		}
		return &obstacle{kind: ErrExpectation, reason: "the page still changes"}
	}
	pixels, isEqual := c.compare(picture, c.want, c.cfg.threshold)
	switch {
	case isEqual != c.not:
		return nil
	case isEqual:
		return &obstacle{kind: ErrExpectation, reason: "it looks like the picture"}
	}
	diff := c.difference(file, picture, pixels)
	o := &obstacle{kind: ErrExpectation, reason: diff.Error(), cause: diff, final: isStill}
	if previous != nil && !isStill {
		o.reason += "; the page still changes"
	}
	return o
}

// picture takes one of the element of this try. When animations stop for it, the element must
// be at rest only then.
func (s *spot) picture(ctx context.Context, cfg screenshotConfig) ([]byte, error) {
	states := hoverStates
	if cfg.stopAnimations {
		states = states[:1]
	}
	id, err := s.wait(ctx, states...)
	if err != nil {
		return nil, err
	}
	el, err := s.element(ctx, id)
	if err != nil {
		return nil, err
	}
	defer el.release()
	image, err := el.screenshot(ctx, cfg, func(ctx context.Context) error {
		if !cfg.stopAnimations {
			return nil
		}
		var r injected.TargetResult
		if err := s.frame.ask(ctx, injected.Target, injected.TargetArgs{Query: s.held(id, s.budget()), States: hoverStates}, &r); err != nil {
			return err
		}
		return s.verdict(r.Result)
	})
	if errors.Is(err, errNoLayout) {
		return nil, &obstacle{kind: ErrNotReady, reason: errNoLayout.Error()}
	}
	return image, err
}
