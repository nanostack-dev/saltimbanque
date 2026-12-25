package saltimbanque

import (
	"context"
	"errors"
	"fmt"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// Expectation checks a locator again and again until it holds or time runs out.
//
//saltimbanquetest:wrap
type Expectation struct {
	target *Locator
	not    bool
}

// Expect starts an expectation on an element.
func Expect(l *Locator) *Expectation { return &Expectation{target: l} }

// Not inverts the expectation. On a missing element only ToBeVisible,
// ToBeAttached, ToBeInViewport and ToHaveCount can pass when inverted.
func (e *Expectation) Not() *Expectation { return &Expectation{e.target, !e.not} }

// ToBeVisible passes when the element has a box and is not hidden.
func (e *Expectation) ToBeVisible(ctx context.Context) error {
	return e.state(ctx, "be visible", "to.be.visible")
}

// ToBeHidden passes when the element is hidden or missing.
func (e *Expectation) ToBeHidden(ctx context.Context) error {
	return e.state(ctx, "be hidden", "to.be.hidden")
}

// ToBeAttached passes when the element is in the page, visible or not.
func (e *Expectation) ToBeAttached(ctx context.Context) error {
	return e.state(ctx, "be attached", "to.be.attached")
}

// ToBeInViewport passes when a part of the element is on the screen.
func (e *Expectation) ToBeInViewport(ctx context.Context) error {
	return e.state(ctx, "be in the viewport", "to.be.in.viewport")
}

// ToBeEnabled passes when the control is not disabled.
func (e *Expectation) ToBeEnabled(ctx context.Context) error {
	return e.state(ctx, "be enabled", "to.be.enabled")
}

// ToBeDisabled passes when the control is disabled, by itself or by a fieldset.
func (e *Expectation) ToBeDisabled(ctx context.Context) error {
	return e.state(ctx, "be disabled", "to.be.disabled")
}

// ToBeEditable passes when the field is enabled and not read only.
func (e *Expectation) ToBeEditable(ctx context.Context) error {
	return e.state(ctx, "be editable", "to.be.editable")
}

// ToBeChecked passes when the checkbox, radio button or switch is on.
func (e *Expectation) ToBeChecked(ctx context.Context) error {
	return e.state(ctx, "be checked", "to.be.checked")
}

// ToBeFocused passes when the element has the focus.
func (e *Expectation) ToBeFocused(ctx context.Context) error {
	return e.state(ctx, "be focused", "to.be.focused")
}

// ToBeEmpty passes when the field has no value, or the element no text.
func (e *Expectation) ToBeEmpty(ctx context.Context) error {
	return e.state(ctx, "be empty", "to.be.empty")
}

// ToHaveText compares the whole text, white space normalised. want is a string,
// a Regex, or a []string to compare a list of elements in order.
func (e *Expectation) ToHaveText(ctx context.Context, want any) error {
	return e.text(ctx, "have text", "to.have.text", "", want, wantedText{normalize: true, lists: "to.have.text.array"})
}

// ToContainText looks for a part of the text. With a []string, elements that
// contain these texts must be there in this order, with others between them.
func (e *Expectation) ToContainText(ctx context.Context, want any) error {
	return e.text(ctx, "contain text", "to.have.text", "", want, wantedText{normalize: true, part: true, lists: "to.contain.text.array"})
}

// ToHaveValue compares the value of a field with a string or a Regex. The error
// does not show the value.
func (e *Expectation) ToHaveValue(ctx context.Context, want any) error {
	return e.text(ctx, "have value", "to.have.value", "", want, wantedText{private: true})
}

// ToHaveCount compares the number of elements that match.
func (e *Expectation) ToHaveCount(ctx context.Context, n int) error {
	c := e.check("have count")
	if n < 0 {
		return c.locator.invalidOption(c.op, fmt.Errorf("%w: a count of %d", ErrInvalid, n))
	}
	c.args.Expression, c.args.ExpectedNumber = "to.have.count", float64(n)
	c.want = fmt.Sprint(n)
	return c.expect(ctx)
}

// ToHaveAttribute compares an attribute with a string or a Regex. Use ToHaveAttributeSet
// when the value does not matter.
func (e *Expectation) ToHaveAttribute(ctx context.Context, name string, want any) error {
	phrase := "have attribute " + name
	if want == nil {
		return e.target.invalidOption(expectOp(phrase, e.not), fmt.Errorf("%w: nil is no value: ToHaveAttributeSet asks only whether the attribute exists", ErrInvalid))
	}
	return e.text(ctx, phrase, "to.have.attribute.value", name, want, wantedText{private: name == "value"})
}

// ToHaveAttributeSet passes when the attribute exists, with any value.
func (e *Expectation) ToHaveAttributeSet(ctx context.Context, name string) error {
	c := e.check("have attribute " + name)
	c.args.Expression, c.args.ExpressionArg = "to.have.attribute", name
	return c.expect(ctx)
}

// ToHaveClass compares the class attribute. A []string compares a list of elements.
func (e *Expectation) ToHaveClass(ctx context.Context, want any) error {
	return e.text(ctx, "have class", "to.have.class", "", want, wantedText{lists: "to.have.class.array"})
}

// ToHaveCSS compares a computed style, for example "color" with "rgb(1, 2, 3)".
func (e *Expectation) ToHaveCSS(ctx context.Context, property string, want any) error {
	return e.text(ctx, "have CSS "+property, "to.have.css", property, want, wantedText{})
}

// ToHaveAccessibleName compares the name that assistive technology reads.
func (e *Expectation) ToHaveAccessibleName(ctx context.Context, want any) error {
	return e.text(ctx, "have accessible name", "to.have.accessible.name", "", want, wantedText{normalize: true})
}

// PageExpectation checks the page itself.
//
//saltimbanquetest:wrap
type PageExpectation struct {
	page *Page
	not  bool
}

// ExpectPage starts an expectation on a page.
func ExpectPage(p *Page) *PageExpectation { return &PageExpectation{page: p} }

// Not inverts the expectation.
func (e *PageExpectation) Not() *PageExpectation { return &PageExpectation{e.page, !e.not} }

// ToHaveURL compares the address with a glob string or a Regex.
func (e *PageExpectation) ToHaveURL(ctx context.Context, want any) error {
	op := expectOp("have URL", e.not)
	return e.page.perform(ctx, op, patternText(want), func(ctx context.Context) error {
		return e.page.expectURL(ctx, op, want, e.not)
	})
}

// ToHaveTitle compares the title with a string or a Regex.
func (e *PageExpectation) ToHaveTitle(ctx context.Context, want any) error {
	root := &Expectation{e.page.Locator(":root"), e.not}
	err := root.text(ctx, "have title", "to.have.title", "", want, wantedText{normalize: true})
	if e, ok := errors.AsType[*Error](err); ok {
		e.Target = "" // the title belongs to the page, not to an element
	}
	return err
}

func (e *Expectation) check(phrase string) *check {
	return &check{
		op: expectOp(phrase, e.not), locator: e.target, kind: ErrExpectation,
		args: injected.ExpectArgs{IsNot: e.not},
	}
}

func (e *Expectation) state(ctx context.Context, phrase, expression string) error {
	c := e.check(phrase)
	c.args.Expression = expression
	return c.expect(ctx)
}

func (e *Expectation) text(ctx context.Context, phrase, expression, arg string, want any, how wantedText) error {
	c := e.check(phrase)
	c.args.Expression, c.args.ExpressionArg = expression, arg
	if err := c.compareWith(want, how); err != nil {
		return c.locator.invalidOption(c.op, err)
	}
	return c.expect(ctx)
}

func expectOp(phrase string, not bool) string {
	if not {
		return "expect not to " + phrase
	}
	return "expect to " + phrase
}
