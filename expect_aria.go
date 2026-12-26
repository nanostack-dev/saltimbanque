package saltimbanque

import (
	"context"
	"errors"
	"fmt"

	"github.com/nanostack-dev/saltimbanque/internal/aria"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// ToMatchAriaSnapshot compares the accessible content of the element with a template, in the
// form that AriaSnapshot writes. What the template leaves out is not compared: names,
// attributes and elements before, between and after. The order counts.
//
//	err := saltimbanque.Expect(page.GetByRole("main")).ToMatchAriaSnapshot(ctx, `
//		- heading "Your cart" [level=1]
//		- list:
//			- /children: equal
//			- listitem: /Tea .* \d+/
//		- button "Pay" [disabled=false]
//	`)
//
// A name or a text between slashes is a pattern. "/children: equal" asks for these children
// and no others, and deep-equal for the same at every depth. An element that is hidden from
// assistive technology is not there. The error shows the lines that differ, without the
// values of fields.
func (e *Expectation) ToMatchAriaSnapshot(ctx context.Context, template string) error {
	c := e.check("match aria snapshot")
	t, err := parseTemplate(template)
	if err != nil {
		return c.locator.invalidOption(c.op, err)
	}
	c.args.Expression, c.args.Template, c.template = "to.match.aria", t.Root, t
	return c.expect(ctx)
}

// ToMatchAriaSnapshot compares the accessible content of the page with a template, as the
// method of Expectation with this name.
//
//	err := saltimbanque.ExpectPage(page).ToMatchAriaSnapshot(ctx, `- heading "Thank you"`)
func (e *PageExpectation) ToMatchAriaSnapshot(ctx context.Context, template string) error {
	return ofPage((&Expectation{e.page.documentRoot(), e.not}).ToMatchAriaSnapshot(ctx, template))
}

// documentRoot is the body, or what a document of frames or a picture has instead.
func (p *Page) documentRoot() *Locator { return p.Locator("body,frameset,:root:not(html)").First() }

// ofPage takes the locator out of an error, for what belongs to the page.
func ofPage(err error) error {
	if e, ok := errors.AsType[*Error](err); ok {
		e.Target = ""
	}
	return err
}

func parseTemplate(source string) (*aria.Template, error) {
	t, err := aria.Parse(source)
	if err != nil {
		return nil, fmt.Errorf("%w: aria snapshot: %w", ErrInvalid, err)
	}
	for _, pattern := range t.Patterns {
		if err := (Regex{Source: pattern}).validate(); err != nil {
			return nil, fmt.Errorf("%w: aria snapshot: %w", ErrInvalid, err)
		}
	}
	return t, nil
}

func (c *check) ariaReason(r *injected.ExpectResult) string {
	if r.Holds {
		return "the accessible content matches"
	}
	tree, err := aria.ReadTree(r.Received)
	if err != nil {
		return "the accessible content is different" // the page cannot send this
	}
	return "the accessible content is different (- only in the template, + only on the page)\n" +
		c.template.Difference(tree, c.locator.page.context.hide)
}
