package saltimbanque

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/aria"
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

// ToBeInViewport passes when a part of the element is on the screen, also below another
// element. InViewportRatio asks for more than a corner.
func (e *Expectation) ToBeInViewport(ctx context.Context, opts ...ViewportOption) error {
	c := e.check("be in the viewport")
	cfg, err := newExpectConfig(each(opts, ViewportOption.applyViewport))
	if err != nil {
		return c.locator.invalidOption(c.op, err)
	}
	c.args.Expression, c.args.ExpectedNumber = "to.be.in.viewport", cfg.ratio
	return c.expect(ctx)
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

// ToBeIndeterminate passes when a checkbox is neither on nor off, as one above a list of
// which some are on.
func (e *Expectation) ToBeIndeterminate(ctx context.Context) error {
	return e.state(ctx, "be indeterminate", "to.be.indeterminate")
}

// ToBeFocused passes when the element has the focus.
func (e *Expectation) ToBeFocused(ctx context.Context) error {
	return e.state(ctx, "be focused", "to.be.focused")
}

// ToBeEmpty passes when the field has no value, or the element no text.
func (e *Expectation) ToBeEmpty(ctx context.Context) error {
	return e.state(ctx, "be empty", "to.be.empty")
}

// ToHaveText compares the whole text, white space normalised. want is a string or a Regex,
// or a list to compare several elements in order: a []string, or an []any of strings and
// Regex. It takes the options IgnoreCase and InnerTextOnly.
//
//	items := page.GetByRole("listitem")
//	err := saltimbanque.Expect(items).ToHaveText(ctx, []any{saltimbanque.RE(`^Orders \(\d+\)$`), "Help"})
func (e *Expectation) ToHaveText(ctx context.Context, want any, opts ...TextOption) error {
	how := wantedText{normalize: true, lists: "to.have.text.array"}
	return e.text(ctx, "have text", "to.have.text", "", want, how, each(opts, TextOption.applyText)...)
}

// ToContainText looks for a part of the text. With a list, elements that contain these
// texts must be there in this order, with others between them. It takes the options of
// ToHaveText.
func (e *Expectation) ToContainText(ctx context.Context, want any, opts ...TextOption) error {
	how := wantedText{normalize: true, part: true, lists: "to.contain.text.array"}
	return e.text(ctx, "contain text", "to.have.text", "", want, how, each(opts, TextOption.applyText)...)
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
// when the value does not matter. It takes the option IgnoreCase.
func (e *Expectation) ToHaveAttribute(ctx context.Context, name string, want any, opts ...MatchOption) error {
	phrase := "have attribute " + name
	if want == nil {
		return e.target.invalidOption(expectOp(phrase, e.not), fmt.Errorf("%w: nil is no value: ToHaveAttributeSet asks only whether the attribute exists", ErrInvalid))
	}
	return e.text(ctx, phrase, "to.have.attribute.value", name, want, wantedText{private: strings.EqualFold(name, "value")}, each(opts, MatchOption.applyMatch)...)
}

// ToHaveAttributeSet passes when the attribute exists, with any value.
func (e *Expectation) ToHaveAttributeSet(ctx context.Context, name string) error {
	c := e.check("have attribute " + name)
	c.args.Expression, c.args.ExpressionArg = "to.have.attribute", name
	return c.expect(ctx)
}

// ToHaveClass compares the whole class attribute. A list compares several elements in order,
// as in ToHaveText. ToContainClass asks only for some of the classes.
func (e *Expectation) ToHaveClass(ctx context.Context, want any) error {
	return e.text(ctx, "have class", "to.have.class", "", want, wantedText{lists: "to.have.class.array"})
}

// ToContainClass looks for classes in any order, with others between them. want is a string
// with one class or more, or a []string to compare a list of elements in order.
//
//	err := saltimbanque.Expect(page.GetByRole("tab").First()).ToContainClass(ctx, "active large")
func (e *Expectation) ToContainClass(ctx context.Context, want any) error {
	return e.text(ctx, "contain class", "to.contain.class", "", want, wantedText{classes: true, lists: "to.contain.class.array"})
}

// ToHaveID compares the id attribute with a string or a Regex.
func (e *Expectation) ToHaveID(ctx context.Context, want any) error {
	return e.text(ctx, "have id", "to.have.id", "", want, wantedText{})
}

// ToHaveRole compares the ARIA role: that of the attribute, or the one that HTML gives the
// element. A <button> has the role button.
func (e *Expectation) ToHaveRole(ctx context.Context, role string) error {
	const phrase = "have role"
	if !slices.Contains(aria.Roles, role) {
		err := fmt.Errorf("%w: there is no role %q: write one such as button, link, textbox or heading", ErrInvalid, role)
		return e.target.invalidOption(expectOp(phrase, e.not), err)
	}
	return e.text(ctx, phrase, "to.have.role", "", role, wantedText{})
}

// ToHaveValues compares the values of all chosen options of a <select multiple> with a list
// as in ToHaveText. An empty list passes when nothing is chosen.
//
//	err := saltimbanque.Expect(page.GetByLabel("Colours")).ToHaveValues(ctx, []string{"red", "blue"})
func (e *Expectation) ToHaveValues(ctx context.Context, want any) error {
	return e.text(ctx, "have values", "to.have.values", "", want, wantedText{lists: "to.have.values", onlyList: true})
}

// ToHaveCSS compares a computed style, for example "color" with "rgb(1, 2, 3)". The option
// Pseudo compares that of ::before or ::after, which must be there.
func (e *Expectation) ToHaveCSS(ctx context.Context, property string, want any, opts ...CSSOption) error {
	return e.text(ctx, "have CSS "+property, "to.have.css", property, want, wantedText{}, each(opts, CSSOption.applyCSS)...)
}

// ToHaveAccessibleName compares the name that assistive technology reads. It takes the
// option IgnoreCase.
func (e *Expectation) ToHaveAccessibleName(ctx context.Context, want any, opts ...MatchOption) error {
	return e.text(ctx, "have accessible name", "to.have.accessible.name", "", want, wantedText{normalize: true}, each(opts, MatchOption.applyMatch)...)
}

// ToHaveAccessibleDescription compares what assistive technology reads after the name, for
// example the text of aria-describedby. It takes the option IgnoreCase.
func (e *Expectation) ToHaveAccessibleDescription(ctx context.Context, want any, opts ...MatchOption) error {
	how := wantedText{normalize: true}
	return e.text(ctx, "have accessible description", "to.have.accessible.description", "", want, how, each(opts, MatchOption.applyMatch)...)
}

// ToHaveAccessibleErrorMessage compares the text of aria-errormessage. A field has one only
// while aria-invalid says that its value is wrong. It takes the option IgnoreCase.
func (e *Expectation) ToHaveAccessibleErrorMessage(ctx context.Context, want any, opts ...MatchOption) error {
	how := wantedText{normalize: true}
	return e.text(ctx, "have accessible error message", "to.have.accessible.error.message", "", want, how, each(opts, MatchOption.applyMatch)...)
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

// ToHaveURL compares the address with a glob string, a Regex or a func(string) bool. It
// takes the option IgnoreCase.
func (e *PageExpectation) ToHaveURL(ctx context.Context, want any, opts ...MatchOption) error {
	op := expectOp("have URL", e.not)
	return e.page.perform(ctx, op, patternText(want), func(ctx context.Context) error {
		cfg, err := newExpectConfig(each(opts, MatchOption.applyMatch))
		if err != nil {
			return e.page.fail(op, patternText(want), ErrInvalid, "", err)
		}
		return e.page.expectURL(ctx, op, want, e.not, cfg.ignoreCase)
	})
}

// ToHaveTitle compares the title with a string or a Regex.
func (e *PageExpectation) ToHaveTitle(ctx context.Context, want any) error {
	root := &Expectation{e.page.Locator(":root"), e.not}
	return ofPage(root.text(ctx, "have title", "to.have.title", "", want, wantedText{normalize: true}))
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

func (e *Expectation) text(ctx context.Context, phrase, expression, arg string, want any, how wantedText, opts ...expectOption) error {
	c := e.check(phrase)
	c.args.Expression, c.args.ExpressionArg = expression, arg
	cfg, err := newExpectConfig(opts)
	how.ignoreCase, c.args.UseInnerText, c.args.Pseudo = cfg.ignoreCase, cfg.innerText, cfg.pseudo
	if err == nil {
		err = c.compareWith(want, how)
	}
	if err != nil {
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
