package saltimbanque

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// CoverageOptions changes StartCoverage. The zero value counts scripts and styles.
type CoverageOptions struct {
	SkipJS, SkipCSS bool

	// AnonymousScripts counts scripts without an address too, such as those of eval.
	AnonymousScripts bool
}

// Coverage says what the page has used of its scripts and style sheets.
type Coverage struct {
	JS  []ScriptCoverage
	CSS []StyleCoverage
}

// ScriptCoverage is one script. As JSON it has the format of V8, which tools such as
// v8-to-istanbul read.
type ScriptCoverage struct {
	URL    string `json:"url"`
	ID     string `json:"scriptId"`
	Source string `json:"source,omitempty"` // empty when the page has left it before it was read

	// Functions is a list with functionName, isBlockCoverage and ranges, each with startOffset,
	// endOffset and count. The offsets count UTF-16 units, as in JavaScript.
	Functions json.RawMessage `json:"functions"`
}

// StyleCoverage is one style sheet with an address. Used has the rules that apply to something:
// Text[r.Start:r.End] for each r in Used.
type StyleCoverage struct {
	URL, Text string
	Used      []TextRange
}

// TextRange is a part of a text, in bytes.
type TextRange struct{ Start, End int }

// StartCoverage counts from now on which parts of its scripts and style sheets the page uses, until
// StopCoverage. Only the last document counts, because the browser forgets the counts with the
// document: call StopCoverage before you leave a page that matters. An iframe with a process of its
// own is not counted.
//
//	if err := page.Chromium().StartCoverage(ctx, saltimbanque.CoverageOptions{}); err != nil {
//		return err
//	}
//	if _, err := page.Goto(ctx, "https://example.com"); err != nil {
//		return err
//	}
//	used, err := page.Chromium().StopCoverage(ctx)
func (p *ChromiumPage) StartCoverage(ctx context.Context, o CoverageOptions) error {
	return p.page.do(ctx, "start coverage", "", func(ctx context.Context) error {
		coverer, able := p.page.driver.(driver.Coverer)
		switch {
		case !able:
			return errOnlyChromium
		case o.SkipJS && o.SkipCSS:
			return fmt.Errorf("%w: with SkipJS and SkipCSS there is nothing to count", ErrInvalid)
		}
		c := &p.page.counting
		if err := c.turn.take(ctx); err != nil {
			return err
		}
		defer c.turn.give()
		if c.now != nil {
			return fmt.Errorf("%w: the page counts already: call StopCoverage first", ErrInvalid)
		}
		now, err := coverer.StartCoverage(ctx, driver.Coverage{Scripts: !o.SkipJS, Styles: !o.SkipCSS, Anonymous: o.AnonymousScripts})
		if err != nil {
			return p.page.driverError(ended(err))
		}
		c.now = now
		return nil
	})
}

// StopCoverage ends StartCoverage and returns what was counted.
func (p *ChromiumPage) StopCoverage(ctx context.Context) (*Coverage, error) {
	var found *Coverage
	err := p.page.do(ctx, "stop coverage", "", func(ctx context.Context) error {
		c := &p.page.counting
		if err := c.turn.take(ctx); err != nil {
			return err
		}
		defer c.turn.give()
		if c.now == nil {
			return fmt.Errorf("%w: nothing is counted: call StartCoverage first", ErrInvalid)
		}
		now := c.now
		c.now = nil
		counted, err := now.Stop(ctx)
		if err != nil {
			return p.page.driverError(ended(err))
		}
		found = &Coverage{}
		for _, s := range counted.Scripts {
			found.JS = append(found.JS, ScriptCoverage(s))
		}
		for _, s := range counted.Styles {
			style := StyleCoverage{URL: s.URL, Text: s.Text}
			for _, r := range s.Used {
				style.Used = append(style.Used, TextRange(r))
			}
			found.CSS = append(found.CSS, style)
		}
		return nil
	})
	return found, err
}

// counting is what a page counts. Whoever has the turn may use now.
type counting struct {
	turn turn
	now  driver.Counting // nil when nobody counts
}
