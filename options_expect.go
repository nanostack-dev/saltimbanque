package saltimbanque

import (
	"fmt"
	"math"
)

type expectConfig struct {
	ratio      float64
	pseudo     string
	innerText  bool
	ignoreCase bool
	err        error
}

// ViewportOption configures ToBeInViewport.
type ViewportOption interface{ applyViewport(*expectConfig) }

// CSSOption configures ToHaveCSS.
type CSSOption interface{ applyCSS(*expectConfig) }

// TextOption configures ToHaveText and ToContainText.
type TextOption interface{ applyText(*expectConfig) }

// MatchOption configures the checks of an attribute, an accessible text or an address.
type MatchOption interface{ applyMatch(*expectConfig) }

// CaseOption works for every check of a text.
type CaseOption interface {
	TextOption
	MatchOption
}

type expectOption func(*expectConfig)

func (o expectOption) applyViewport(c *expectConfig) { o(c) }
func (o expectOption) applyCSS(c *expectConfig)      { o(c) }
func (o expectOption) applyText(c *expectConfig)     { o(c) }
func (o expectOption) applyMatch(c *expectConfig)    { o(c) }

// InViewportRatio asks for more than a corner: this part of the element is on the screen at
// least, from 0 to 1.
func InViewportRatio(r float64) ViewportOption {
	return expectOption(func(c *expectConfig) {
		c.ratio = r
		if math.IsNaN(r) || r < 0 || r > 1 {
			c.err = fmt.Errorf("InViewportRatio goes from 0 to 1, not %g", r)
		}
	})
}

// Pseudo compares the style of the "before" or the "after" part of the element.
func Pseudo(name string) CSSOption {
	return expectOption(func(c *expectConfig) {
		c.pseudo = name
		if name != "before" && name != "after" {
			c.err = fmt.Errorf(`Pseudo is "before" or "after", not %q`, name)
		}
	})
}

// InnerTextOnly compares only the text that is rendered, without what CSS hides. It does
// not look into shadow roots.
func InnerTextOnly() TextOption { return expectOption(func(c *expectConfig) { c.innerText = true }) }

// IgnoreCase compares in any case. It works for a string, for each text of a list, and for
// a Regex.
func IgnoreCase() CaseOption { return expectOption(func(c *expectConfig) { c.ignoreCase = true }) }

func newExpectConfig(opts []expectOption) (c expectConfig, err error) {
	for _, apply := range opts {
		apply(&c)
	}
	if c.err != nil {
		err = fmt.Errorf("%w: %w", ErrInvalid, c.err)
	}
	return c, err
}

// each makes one type of the options of a check.
func each[O any](opts []O, apply func(O, *expectConfig)) []expectOption {
	list := make([]expectOption, len(opts))
	for i, o := range opts {
		list[i] = func(c *expectConfig) { apply(o, c) }
	}
	return list
}
