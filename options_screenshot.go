package saltimbanque

type screenshotConfig struct {
	fullPage bool
	isJPEG   bool
	jpeg     int // quality
	masks    []*Locator
	texts    []string
}

// ScreenshotOption configures a screenshot.
type ScreenshotOption interface{ applyScreenshot(*screenshotConfig) }

type screenshotOption func(*screenshotConfig)

func (o screenshotOption) applyScreenshot(c *screenshotConfig) { o(c) }

// FullPage captures the whole scrollable page. It does not work with an element.
func FullPage() ScreenshotOption {
	return screenshotOption(func(c *screenshotConfig) { c.fullPage = true })
}

// JPEG encodes as JPEG with this quality, 1 to 100. The default is PNG.
func JPEG(quality int) ScreenshotOption {
	return screenshotOption(func(c *screenshotConfig) { c.isJPEG, c.jpeg = true, quality })
}

// Mask covers these elements with a solid box.
func Mask(l ...*Locator) ScreenshotOption {
	return screenshotOption(func(c *screenshotConfig) { c.masks = append(c.masks, l...) })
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
func MaskText(texts ...string) ScreenshotOption {
	return screenshotOption(func(c *screenshotConfig) {
		for _, t := range texts {
			if t != "" {
				c.texts = append(c.texts, t)
			}
		}
	})
}
