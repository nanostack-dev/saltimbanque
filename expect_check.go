package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nanostack-dev/saltimbanque/internal/aria"
	"github.com/nanostack-dev/saltimbanque/internal/glob"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// check polls one of Playwright's matchers.
type check struct {
	op       string
	locator  *Locator
	args     injected.ExpectArgs
	kind     error                                                                            // of the failure
	want     string                                                                           // the expected value, for the error; empty for a state
	private  bool                                                                             // the value can be one that was typed
	template *aria.Template                                                                   // of ToMatchAriaSnapshot
	look     func(context.Context, *spot, injected.ExpectArgs) (injected.ExpectResult, error) // askMatcher when nil
}

// wantedText is how an expected text is compared.
type wantedText struct {
	normalize  bool   // white space
	ignoreCase bool   // of a Regex too
	part       bool   // a part of the text is enough
	classes    bool   // some of them, so a Regex makes no sense
	lists      string // matcher for a list; empty when a list makes no sense
	onlyList   bool
	private    bool
}

func (c *check) compareWith(want any, how wantedText) error {
	c.private = how.private
	list, isList := listOf(want)
	if isList && how.lists != "" {
		c.args.Expression = how.lists
		c.args.ExpectedText = []injected.ExpectedText{}
		texts := make([]string, len(list))
		for i, v := range list {
			if err := c.add(v, how); err != nil {
				return err
			}
			texts[i] = describeWanted(v)
		}
		c.want = shorten("[" + strings.Join(texts, " ") + "]")
		return nil
	}
	if how.onlyList {
		return fmt.Errorf("%w: compare with a list, such as []string{%q}, not %T", ErrInvalid, "red", want)
	}
	c.want = shorten(describeWanted(want))
	return c.add(want, how)
}

func listOf(want any) (list []any, ok bool) {
	switch want := want.(type) {
	case []any:
		return want, true
	case []string:
		for _, v := range want {
			list = append(list, v)
		}
		return list, true
	case []Regex:
		for _, v := range want {
			list = append(list, v)
		}
		return list, true
	}
	return nil, false
}

func describeWanted(want any) string {
	if s, ok := want.(string); ok {
		return strconv.Quote(s)
	}
	return patternText(want)
}

// add adds one text to compare with.
func (c *check) add(want any, how wantedText) error {
	text := injected.ExpectedText{MatchSubstring: how.part, NormalizeWhiteSpace: how.normalize, IgnoreCase: how.ignoreCase}
	switch v := want.(type) {
	case string:
		if how.classes && strings.TrimSpace(v) == "" {
			return fmt.Errorf("%w: name a class: every element contains no class", ErrInvalid)
		}
		text.String = &v
	case Regex:
		if how.classes {
			return fmt.Errorf("%w: ToContainClass takes no Regex: use it with ToHaveClass", ErrInvalid)
		}
		if err := v.validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		text.RegexSource, text.RegexFlags = &v.Source, v.Flags
	default:
		return fmt.Errorf("%w: compare with a string or a saltimbanque.Regex, not %T", ErrInvalid, want)
	}
	c.args.ExpectedText = append(c.args.ExpectedText, text)
	return nil
}

// expect runs the check with the default limit of expectations.
func (c *check) expect(ctx context.Context) error {
	return c.locator.perform(ctx, c.op, func(ctx context.Context) error {
		ctx, cancel := c.locator.page.expectContext(ctx)
		defer cancel()
		return c.run(ctx)
	})
}

func (c *check) run(ctx context.Context) error {
	look := c.look
	if look == nil {
		look = askMatcher
	}
	passesWhenMissing := c.args.PassesWhenMissing()
	err := attempts{op: c.op, locator: c.locator, late: true, quickFrames: passesWhenMissing, overlays: true}.run(ctx, func(ctx context.Context, s *spot) error {
		args := c.args
		args.Query = s.query()
		r, err := look(ctx, s, args)
		if err != nil {
			return err
		}
		if err := s.verdict(r.Result); r.Status != injected.Unmet {
			return err
		}
		o := &obstacle{kind: c.kind, reason: c.reason(&r)}
		if r.Missing {
			o.missing = s
		}
		return o
	})
	if e, ok := errors.AsType[*Error](err); ok && passesWhenMissing && errors.Is(e.Kind, ErrNotFound) {
		return nil // an iframe on the way is not there
	}
	return failedCheck(err, c.kind)
}

// failedCheck gives an error of attempts the kind of a check, unless the check could never
// hold.
func failedCheck(err, kind error) error {
	e, ok := errors.AsType[*Error](err)
	if !ok {
		return err
	}
	own := func(kind error) bool { return errors.Is(e.Kind, kind) }
	if !slices.ContainsFunc([]error{ErrAmbiguous, ErrInvalid, ErrClosed, ErrCrashed}, own) {
		e.Kind = kind
	}
	return e
}

func askMatcher(ctx context.Context, s *spot, args injected.ExpectArgs) (r injected.ExpectResult, err error) {
	return r, s.frame.ask(ctx, injected.Expect, args, &r)
}

// Words for what the matchers report about a state.
var stateWords = map[string]string{
	"inactive": "not focused", "notEmpty": "not empty", "readOnly": "read only", "unchecked": "not checked",
	"mixed": "indeterminate", "attribute present": "there", "attribute not present": "not there",
}

// reason says in one sentence what the page has instead.
func (c *check) reason(r *injected.ExpectResult) string {
	if r.Missing {
		return "no element matches"
	}
	switch c.args.Expression {
	case "to.have.count":
		return fmt.Sprintf("found %d, expected %s", r.Count, c.negated(c.want))
	case "": // of ToHaveJSProperty: JSON, or null
		received := receivedText(r)
		switch {
		case received == "":
			return "the element has no such property, expected " + c.negated(c.want)
		case !c.private:
			return fmt.Sprintf("found %s, expected %s", shorten(received), c.negated(c.want))
		}
	case "to.be.in.viewport":
		return c.ratioReason(r)
	case "to.match.aria":
		return c.ariaReason(r)
	}
	if c.want != "" {
		if c.private {
			return "the field has " + map[bool]string{true: "this value", false: "another value"}[r.Holds]
		}
		return fmt.Sprintf("found %s, expected %s", received(r.Received), c.negated(c.want))
	}
	state := receivedText(r)
	if state == "" {
		return "it is not so"
	}
	if word := stateWords[state]; word != "" {
		state = word
	}
	return "it is " + state
}

func (c *check) ratioReason(r *injected.ExpectResult) string {
	received := receivedText(r)
	ratio, err := strconv.ParseFloat(strings.TrimPrefix(received, "viewport ratio "), 64)
	switch wanted := c.args.ExpectedNumber; {
	case err != nil:
		return "it is " + received // the frame is not drawn
	case ratio == 0:
		return "it is outside of the viewport"
	case wanted == 0:
		return "it is in the viewport"
	default:
		return fmt.Sprintf("%.3g of it is in the viewport, expected %s", ratio, c.negated(fmt.Sprintf("%g or more", wanted)))
	}
}

func receivedText(r *injected.ExpectResult) string {
	var text string
	_ = json.Unmarshal(r.Received, &text) // empty for null
	return text
}

func (c *check) negated(want string) string {
	if c.args.IsNot {
		return "anything but " + want
	}
	return want
}

// received writes a value that the page has.
func received(raw json.RawMessage) string {
	var value any
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return "nothing"
	}
	switch v := value.(type) {
	case string:
		return shorten(strconv.Quote(v))
	case []any:
		return shorten(fmt.Sprintf("%q", v))
	}
	return shorten(string(raw))
}

const maxShown = 300

func shorten(text string) string {
	if utf8.RuneCountInString(text) <= maxShown {
		return text
	}
	return string([]rune(text)[:maxShown]) + "..."
}

func (p *Page) wantedURL(want any, ignoreCase bool) (urlMatcher, error) {
	if want == "" {
		return nil, fmt.Errorf("%w: every address matches an empty text: write the address, or a part of it as in **/cart", ErrInvalid)
	}
	if !ignoreCase {
		return p.urlMatcher(want)
	}
	switch v := want.(type) {
	case string:
		re, err := glob.Compile(p.config().baseURL, v)
		if err == nil {
			re, err = regexp.Compile("(?i)" + re.String())
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		return goMatcher(re), nil
	case Regex:
		if !strings.Contains(v.Flags, "i") {
			v.Flags += "i"
		}
		return p.urlMatcher(v)
	}
	return nil, fmt.Errorf("%w: IgnoreCase works for a string and a Regex, not for %T", ErrInvalid, want)
}

// expectURL looks at the address now, even without time left, and after each
// navigation.
func (p *Page) expectURL(ctx context.Context, op string, want any, not, ignoreCase bool) error {
	target := patternText(want)
	match, err := p.wantedURL(want, ignoreCase)
	if err != nil {
		return p.fail(op, target, ErrInvalid, "", err)
	}
	ctx, cancel := p.expectContext(ctx)
	defer cancel()
	look, stop := lookAnyway(ctx)
	defer stop()
	f := p.mainFrame()
	for {
		p.browser.mu.Lock()
		address, seen, gone := f.url, f.navSeq, p.gone
		p.browser.mu.Unlock()
		if gone != nil {
			return p.fail(op, target, nil, "", gone)
		}
		holds, err := match(look, address)
		if err == nil && holds != not {
			return nil
		}
		look = ctx
		if err == nil {
			err = p.await(ctx, func() bool { return f.navSeq != seen || f.url != address })
		}
		if ended := ctx.Err(); ended != nil && errorKind(err) == nil {
			reason := fmt.Sprintf("the address is %q", address)
			return p.withoutSecrets(&Error{Op: op, Target: target, Kind: ErrExpectation, Reason: reason, URL: address, Err: endOf(ctx)})
		}
		if err != nil {
			return p.fail(op, target, nil, "", err)
		}
	}
}
