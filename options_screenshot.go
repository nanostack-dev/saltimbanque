package saltimbanque

import (
	"fmt"
	"math"
	"strings"
)

type screenshotConfig struct {
	format  string // png by default
	quality int

	fullPage bool
	clip     *Rect

	masks     []*Locator
	maskColor string // empty: that of maskText
	texts     []string

	style          string
	stopAnimations bool
	keepCaret      bool
	transparent    bool
	cssScale       bool

	threshold     float64
	maxDiffPixels *int
	maxDiffRatio  *float64

	err error // the first mistake
}

// ScreenshotOption configures Screenshot.
type ScreenshotOption interface{ applyScreenshot(*screenshotConfig) }

// CompareOption configures ToHaveScreenshot.
type CompareOption interface{ applyCompare(*screenshotConfig) }

// PictureOption works for Screenshot and for ToHaveScreenshot.
type PictureOption interface {
	ScreenshotOption
	CompareOption
}

// DiffOption works for ToHaveScreenshot and for CompareImages.
type DiffOption interface {
	CompareOption
	applyDiff(*screenshotConfig)
}

type screenshotOption func(*screenshotConfig)

func (o screenshotOption) applyScreenshot(c *screenshotConfig) { o(c) }

type pictureOption func(*screenshotConfig)

func (o pictureOption) applyScreenshot(c *screenshotConfig) { o(c) }
func (o pictureOption) applyCompare(c *screenshotConfig)    { o(c) }

type diffOption func(*screenshotConfig)

func (o diffOption) applyCompare(c *screenshotConfig) { o(c) }
func (o diffOption) applyDiff(c *screenshotConfig)    { o(c) }

func newScreenshotConfig(opts []ScreenshotOption) (c screenshotConfig, err error) {
	for _, o := range opts {
		o.applyScreenshot(&c)
	}
	return c, c.check()
}

// newCompareConfig stops animations, as Playwright does for a picture to compare.
func newCompareConfig(opts []CompareOption) (c screenshotConfig, err error) {
	c = screenshotConfig{stopAnimations: true, threshold: defaultThreshold}
	for _, o := range opts {
		o.applyCompare(&c)
	}
	return c, c.check()
}

func (c *screenshotConfig) fail(format string, args ...any) {
	if c.err == nil {
		c.err = fmt.Errorf(format, args...)
	}
}

func (c *screenshotConfig) check() error {
	if c.transparent && c.format == "jpeg" {
		c.fail("a JPEG is never transparent: use PNG, the default, or WebP with Transparent")
	}
	if c.err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, c.err)
	}
	return nil
}

// checkElement refuses what works only for a page.
func (c *screenshotConfig) checkElement() error {
	switch {
	case c.fullPage:
		return fmt.Errorf("%w: FullPage does not work with an element: use it with the page", ErrInvalid)
	case c.clip != nil:
		return fmt.Errorf("%w: Clip does not work with an element: use it with the page", ErrInvalid)
	}
	return nil
}

func (c *screenshotConfig) encode(format string, quality int) {
	if c.format != "" && c.format != format {
		c.fail("a picture is a JPEG or a WebP, not both")
	}
	c.format, c.quality = format, quality
	if quality < 1 || quality > 100 {
		c.fail("the quality goes from 1 to 100, not %d", quality)
	}
}

// JPEG encodes as JPEG with this quality, 1 to 100. The default is PNG.
func JPEG(quality int) ScreenshotOption {
	return screenshotOption(func(c *screenshotConfig) { c.encode("jpeg", quality) })
}

// WebP encodes as WebP with this quality, 1 to 100. With 100 nothing is lost, and the file
// is smaller than a PNG.
func WebP(quality int) ScreenshotOption {
	return screenshotOption(func(c *screenshotConfig) { c.encode("webp", quality) })
}

// FullPage captures the whole scrollable page. It does not work with an element.
func FullPage() PictureOption {
	return pictureOption(func(c *screenshotConfig) { c.fullPage = true })
}

// Clip captures a part of the page: of what the window shows, or of the whole page together
// with FullPage. What reaches out of it is left out. On a phone the numbers are pixels of its
// screen, also when it draws a wide page smaller. It does not work with an element.
func Clip(r Rect) PictureOption {
	return pictureOption(func(c *screenshotConfig) {
		c.clip = &r
		if !(r.Width > 0 && r.Height > 0) || math.IsInf(r.X+r.Y+r.Width+r.Height, 0) || math.IsNaN(r.X+r.Y) {
			c.fail("Clip needs a width and a height above 0, not %gx%g at %g,%g", r.Width, r.Height, r.X, r.Y)
		}
	})
}

// Mask covers these elements with a solid box.
func Mask(l ...*Locator) PictureOption {
	return pictureOption(func(c *screenshotConfig) {
		for _, one := range l {
			if one == nil {
				c.fail("Mask needs a locator, not nil")
				return
			}
		}
		c.masks = append(c.masks, l...)
	})
}

// MaskColor sets the colour of the boxes of Mask, #FF00FF by default. css is a colour as in a
// style sheet.
func MaskColor(css string) PictureOption {
	return pictureOption(func(c *screenshotConfig) {
		c.maskColor = css
		if css == "" {
			c.fail("MaskColor needs a colour, such as #00FF00")
		}
	})
}

// Style adds a style sheet while the picture is taken, also in open shadow roots and in
// iframes. Use it to hide what differs each time.
//
//	image, err := page.Screenshot(ctx, saltimbanque.Style(`.clock { visibility: hidden }`))
//
// It holds the rules themselves: @import does not work.
func Style(css string) PictureOption {
	return pictureOption(func(c *screenshotConfig) {
		c.style += css + "\n"
		if strings.Contains(strings.ToLower(css), "@import") {
			c.fail("Style does not load a file with @import: write the rules themselves")
		}
	})
}

// Animations tells whether animations run during the picture. Without them, one that ends is
// at its end, and an endless one looks as if it was not there and goes on after the picture. They
// run for Screenshot by default, and not for ToHaveScreenshot.
func Animations(run bool) PictureOption {
	return pictureOption(func(c *screenshotConfig) { c.stopAnimations = !run })
}

// KeepCaret shows the text cursor, which blinks. It is hidden by default.
func KeepCaret() PictureOption {
	return pictureOption(func(c *screenshotConfig) { c.keepCaret = true })
}

// Transparent leaves out the white that the browser draws behind a page without a background
// of its own. It does not work with JPEG.
func Transparent() PictureOption {
	return pictureOption(func(c *screenshotConfig) { c.transparent = true })
}

// CSSScale gives the picture one pixel for each pixel of CSS, also on a screen that has more.
// The pictures of toHaveScreenshot in Playwright have this size.
func CSSScale() PictureOption {
	return pictureOption(func(c *screenshotConfig) { c.cssScale = true })
}

const defaultThreshold = 0.2

// Threshold is the difference between two colours that still counts as equal, from 0 for none
// to 1 for that of black and white. The default is 0.2.
func Threshold(v float64) DiffOption {
	return diffOption(func(c *screenshotConfig) {
		c.threshold = v
		if !(v >= 0 && v < 1) {
			c.fail("Threshold goes from 0 to less than 1, not %g: with 1, all colours are equal", v)
		}
	})
}

// MaxDiffPixels accepts pictures that differ in so many pixels. The default is 0. Together
// with MaxDiffRatio, the smaller number counts.
func MaxDiffPixels(n int) DiffOption {
	return diffOption(func(c *screenshotConfig) {
		c.maxDiffPixels = &n
		if n < 0 {
			c.fail("MaxDiffPixels needs 0 or more, not %d", n)
		}
	})
}

// MaxDiffRatio accepts pictures that differ in this part of their pixels, from 0 to 1.
func MaxDiffRatio(r float64) DiffOption {
	return diffOption(func(c *screenshotConfig) {
		c.maxDiffRatio = &r
		if !(r >= 0 && r < 1) {
			c.fail("MaxDiffRatio goes from 0 to less than 1, not %g: with 1, all pictures are equal", r)
		}
	})
}

// MaskText covers every text of the page that contains one of these, in all frames
// and shadow roots: with a solid box, wherever it reaches. Case and white space do
// not count. It also finds what URLs, HTML, JSON and base64 make of a text, and each
// line of a long one. A form control, a placeholder, a list and an element with such
// text from its style are covered whole. The texts of AddSecrets, and values typed with
// Secret, are always covered in this way, but those with fewer than 4 characters only in
// fields.
//
// What is drawn is not found: the text of a canvas, an image or a video, and one that
// comes from the CSS rules quotes and @counter-style. Nor is a letter that is written
// as its number or name, such as %41 or &eacute;. Cover such an element with Mask.
//
// An iframe that does not answer is covered whole. If a text cannot be covered,
// because the page does not answer or keeps writing it anew, there is no picture.
func MaskText(texts ...string) PictureOption {
	return pictureOption(func(c *screenshotConfig) {
		for _, t := range texts {
			if t != "" {
				c.texts = append(c.texts, t)
			}
		}
	})
}
