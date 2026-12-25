package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// check polls one of Playwright's matchers.
type check struct {
	op      string
	locator *Locator
	args    injected.ExpectArgs
	kind    error  // of the failure
	want    string // the expected value, for the error; empty for a state
	private bool   // the value can be one that was typed
}

// wantedText is how an expected text is compared.
type wantedText struct {
	normalize bool   // white space
	part      bool   // a part of the text is enough
	lists     string // matcher for a []string; empty when a list makes no sense
	private   bool
}

func (c *check) compareWith(want any, how wantedText) error {
	c.private = how.private
	one := func(v any) error {
		text := injected.ExpectedText{MatchSubstring: how.part, NormalizeWhiteSpace: how.normalize}
		switch v := v.(type) {
		case string:
			text.String = &v
		case Regex:
			if err := v.validate(); err != nil {
				return fmt.Errorf("%w: %w", ErrInvalid, err)
			}
			text.RegexSource, text.RegexFlags = &v.Source, v.Flags
		default:
			return fmt.Errorf("%w: compare with a string or a saltimbanque.Regex, not %T", ErrInvalid, v)
		}
		c.args.ExpectedText = append(c.args.ExpectedText, text)
		return nil
	}
	if list, ok := want.([]string); ok && how.lists != "" {
		c.args.Expression = how.lists
		c.args.ExpectedText = []injected.ExpectedText{}
		for _, v := range list {
			if err := one(v); err != nil {
				return err
			}
		}
		c.want = shorten(fmt.Sprintf("%q", list))
		return nil
	}
	if s, ok := want.(string); ok {
		c.want = shorten(strconv.Quote(s))
	} else {
		c.want = shorten(patternText(want))
	}
	return one(want)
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
	passesWhenMissing := c.args.PassesWhenMissing()
	err := attempts{op: c.op, locator: c.locator, late: true, quickFrames: passesWhenMissing}.run(ctx, func(ctx context.Context, s *spot) error {
		args := c.args
		args.Query = s.query()
		var r injected.ExpectResult
		if err := s.frame.ask(ctx, injected.Expect, args, &r); err != nil {
			return err
		}
		if r.Status != injected.Unmet {
			return s.verdict(r.Result)
		}
		o := &obstacle{kind: c.kind, reason: c.reason(&r)}
		if r.Missing {
			o.missing = s
		}
		return o
	})
	e, ok := errors.AsType[*Error](err)
	if !ok {
		return err
	}
	if passesWhenMissing && errors.Is(e.Kind, ErrNotFound) {
		return nil // an iframe on the way is not there
	}
	own := func(kind error) bool { return errors.Is(e.Kind, kind) }
	if !slices.ContainsFunc([]error{ErrAmbiguous, ErrInvalid, ErrClosed, ErrCrashed}, own) {
		e.Kind = c.kind
	}
	return e
}

// Words for what the matchers report about a state.
var stateWords = map[string]string{
	"inactive": "not focused", "notEmpty": "not empty", "readOnly": "read only", "unchecked": "not checked",
	"viewport ratio 0": "outside of the viewport", "attribute present": "there", "attribute not present": "not there",
}

// reason says in one sentence what the page has instead.
func (c *check) reason(r *injected.ExpectResult) string {
	if r.Missing {
		return "no element matches"
	}
	if c.args.Expression == "to.have.count" {
		return fmt.Sprintf("found %d, expected %s", r.Count, c.negated(c.want))
	}
	if c.want != "" {
		if c.private {
			return "the field has " + map[bool]string{true: "this value", false: "another value"}[r.Holds]
		}
		return fmt.Sprintf("found %s, expected %s", received(r.Received), c.negated(c.want))
	}
	var state string
	if json.Unmarshal(r.Received, &state) != nil || state == "" {
		return "it is not so"
	}
	if strings.HasPrefix(state, "viewport ratio") && state != "viewport ratio 0" {
		return "it is in the viewport"
	}
	if word := stateWords[state]; word != "" {
		state = word
	}
	return "it is " + state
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

// expectURL looks at the address now, even without time left, and after each
// navigation.
func (p *Page) expectURL(ctx context.Context, op string, want any, not bool) error {
	target := patternText(want)
	match, err := p.urlMatcher(want)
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
