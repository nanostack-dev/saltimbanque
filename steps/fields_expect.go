package steps

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/nanostack-dev/saltimbanque"
	"gopkg.in/yaml.v3"
)

// The verb expect.

var expectFields = []field[Step]{
	{
		name: "expect", doc: "Wait until an element, or the page, is as described.",
		schema: ref("target"), templates: true,
		set: func(d *decoder, n *yaml.Node, path string, s *Step) { s.Expect = d.subject(n, path) },
		get: func(s *Step) any { return unlessNil(s.Expect) },
		rewrite: func(r *rewriter, s *Step) {
			if s.Expect != nil {
				subject := *s.Expect
				r.target(&subject.Target)
				s.Expect = &subject
			}
		},
	},

	{
		name: "state", doc: "Condition of the element. The default is visible.",
		schema: object{"enum": states}, enum: states,
		set: func(d *decoder, n *yaml.Node, path string, s *Step) { s.State = State(d.nonEmpty(n, path)) },
		get: func(s *Step) any { return unlessZero(string(s.State)) },
	},
	optionalStr("text", "The whole text of the element.", func(s *Step) **string { return &s.Text }).withTemplates(),
	str("contains", "A part of the text of the element.", func(s *Step) *string { return &s.Contains }).withTemplates(),
	expression("matches", "Regular expression for the text. In read, its one group is saved.", func(s *Step) *string { return &s.Matches }),
	text("url", "Address of the page. Query and fragment count only when written.", "comparison", func(s *Step) **Text { return &s.URL }),
	text("title", "Title of the page.", "comparison", func(s *Step) **Text { return &s.Title }),
}

var (
	states        = []string{"visible", "hidden", "enabled", "disabled", "checked", "unchecked", "focused"}
	expectOptions = []string{"state", "text", "contains", "matches", "value", "count", "aria"}
	pageChecks    = []string{"url", "title", "aria"}
)

var expectVerbs = []verbSpec{
	{name: Expect, options: join(expectOptions, elementOptions), atMost: expectOptions, looks: true, check: (*validator).expect, do: (*runner).expect},
	{name: Expect, form: "page", options: join(pageChecks, pageOptions), oneOf: pageChecks, looks: true, check: (*validator).expect, do: (*runner).expectPage},
}

var wildcard = regexp.MustCompile(`\*\*|/\*(/|$)`)

func (v *validator) expect(s *Step, path string) {
	switch {
	case s.URL == nil || s.URL.Is == "":
	case wildcard.MatchString(s.URL.Is):
		v.report(path+".url", `* is not a wildcard: write a part of the address, {contains: "/dashboard"}, or a pattern, {matches: "/orders/\\d+$"}`)
	default:
		v.address(path+".url", s.URL.Is, true)
	}
	if t := s.Expect.Target; (t != nil) == s.Expect.Page {
		v.report(path+".expect", `expect needs "page" or a target`)
	} else if t != nil {
		v.target(path+".expect", t)
	}
}

func (r *runner) expectPage(ctx context.Context, p page, a *action) error {
	if a.URL != nil {
		return r.expectURL(ctx, p, a.URL)
	}
	if a.Aria != "" {
		return p.expectAria(ctx, a.Aria)
	}
	return p.expectTitle(ctx, a.Title)
}

func (r *runner) expect(ctx context.Context, p page, a *action) error {
	want := assertion{kind: string(Visible)}
	switch {
	case a.State != "":
		want.kind = string(a.State)
	case a.Text != nil:
		want = assertion{kind: hasText, text: *a.Text}
	case a.Contains != "":
		want = assertion{kind: containsText, text: a.Contains}
	case a.Matches != "":
		want = assertion{kind: matchesText, text: a.Matches}
	case a.Value != nil:
		want = assertion{kind: hasValue, text: *a.Value}
	case a.Aria != "":
		want = assertion{kind: hasAria, text: a.Aria}
	case a.Count != nil:
		want = assertion{kind: hasCount, n: *a.Count}
	}
	element := p.find(pathTo(&a.Step))
	switch want.kind {
	case hasText, containsText, matchesText:
		return r.expectText(ctx, p, a, element, want)
	}
	return element.expect(ctx, want)
}

func (r *runner) expectText(ctx context.Context, p page, a *action, element element, want assertion) error {
	failed := &saltimbanque.Error{Op: "expect to have text", Target: a.Subject(), Kind: saltimbanque.ErrExpectation}
	expected := quote(r.short(want.text, longestQuote))
	switch want.kind {
	case containsText:
		failed.Op = "expect to contain text"
	case matchesText:
		expected = "/" + r.short(want.text, longestQuote) + "/"
	}
	err := lookAgain(ctx, func() (bool, error) {
		holds, text, err := element.look(ctx, want)
		if err == nil && !holds {
			failed.Reason = fmt.Sprintf("found %s, expected %s", quote(r.short(text, longestQuote)), expected)
		}
		return holds && err == nil, err
	})
	if err == nil {
		return nil
	}
	if failed.Reason != "" && ctx.Err() != nil && !errors.Is(err, saltimbanque.ErrNotFound) {
		failed.URL, failed.Err = p.address(), ctx.Err()
		return failed
	}
	if e, ok := errors.AsType[*saltimbanque.Error](err); ok {
		c := *e
		c.Op = failed.Op
		if errors.Is(c.Kind, saltimbanque.ErrNotFound) || errors.Is(c.Kind, saltimbanque.ErrNotReady) {
			c.Kind = saltimbanque.ErrExpectation
		}
		return &c
	}
	return err
}

func (r *runner) expectURL(ctx context.Context, p page, want *Text) error {
	var pattern, expected string
	var err error
	switch {
	case want.Matches != "":
		pattern, expected = want.Matches, "one that matches /"+r.short(want.Matches, longestQuote)+"/"
	case want.Contains != "":
		pattern, expected = partPattern(want.Contains), "one that contains "+quote(r.short(want.Contains, longestQuote))
	default:
		if pattern, err = addressPattern(r.script.BaseURL, want.Is); err != nil {
			return err
		}
		address, _ := resolveAddress(r.script.BaseURL, want.Is)
		expected = quote(r.short(address, longestQuote))
	}
	err = p.expectURL(ctx, pattern)
	if e, ok := errors.AsType[*saltimbanque.Error](err); ok && errors.Is(e.Kind, saltimbanque.ErrExpectation) {
		c := *e
		c.Reason = fmt.Sprintf("the address is %s, expected %s", quote(r.short(c.URL, longestQuote)), expected)
		return &c
	}
	return err
}
