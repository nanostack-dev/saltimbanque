package saltimbanque

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

const expectPage = `<title>My  shop</title>
	<h1 id=h class="big red" style="color:rgb(1, 2, 3)" data-x="">Hello   <b>World</b></h1>
	<input id=i value=v aria-label="First name" aria-description="As in your passport"><input id=r readonly><input id=e><input id=c type=checkbox checked><input id=u type=checkbox>
	<button id=d disabled>off</button><button id=b>on</button><p id=hid style="display:none">x</p><p id=far style="margin-top:3000px">far</p>
	<ul><li class=a>one</li><li class="b c">two</li><li>three</li></ul>
	<style>#pseudo::before { content: 'x'; color: rgb(1, 2, 3) } #pseudo::after { color: rgb(1, 2, 3) }</style><p id=pseudo>x</p><p id=mixed>seen <span hidden>hidden</span></p>
	<select id=many multiple><option value=r selected><option value=g><option value=b selected></select><select id=fewer multiple><option value=r></select>
	<input type=checkbox id=half><input id=wrong aria-invalid=true aria-errormessage=why><p id=why>It is too long</p>
	<div id=tall style="position: absolute; top: 0; width: 1px; height: 250vh"></div>`

type matcher func(*Expectation, context.Context) error

func with[T any](fn func(*Expectation, context.Context, T) error, want T) matcher {
	return func(e *Expectation, ctx context.Context) error { return fn(e, ctx, want) }
}

// using is with for a check that has options.
func using[O any](fn func(*Expectation, context.Context, any, ...O) error, want any, opts ...O) matcher {
	return func(e *Expectation, ctx context.Context) error { return fn(e, ctx, want, opts...) }
}

func inViewport(opts ...ViewportOption) matcher {
	return func(e *Expectation, ctx context.Context) error { return e.ToBeInViewport(ctx, opts...) }
}

func property(name string, want any) matcher {
	return func(e *Expectation, ctx context.Context) error { return e.ToHaveJSProperty(ctx, name, want) }
}

func attribute(name string, want any, opts ...MatchOption) matcher {
	return func(e *Expectation, ctx context.Context) error { return e.ToHaveAttribute(ctx, name, want, opts...) }
}

func attributeSet(name string) matcher {
	return func(e *Expectation, ctx context.Context) error { return e.ToHaveAttributeSet(ctx, name) }
}

func colored(want any, opts ...CSSOption) matcher {
	return func(e *Expectation, ctx context.Context) error { return e.ToHaveCSS(ctx, "color", want, opts...) }
}

func TestExpectations(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	content(t, p, expectPage)
	script[any](t, p, `() => { h.state = { step: 3, at: new Date(1627503992000), list: [1, null, { a: 'b' }], none: null }; half.indeterminate = true; }`)
	short := func() context.Context { return within(t, 60*time.Millisecond) }
	for _, c := range []struct {
		name, selector string
		holds          matcher // passes, and fails when inverted
		fails          matcher // the other way round
		reason         string  // of fails
	}{
		{"visible", "#h", (*Expectation).ToBeVisible, (*Expectation).ToBeHidden, "it is visible"},
		{"hidden", "#hid", (*Expectation).ToBeHidden, (*Expectation).ToBeVisible, "it is hidden"},
		{"attached", "#hid", (*Expectation).ToBeAttached, inViewport(), "it is outside of the viewport"},
		{"viewport", "#h", inViewport(), (*Expectation).ToBeHidden, ""},
		{"enabled", "#b", (*Expectation).ToBeEnabled, (*Expectation).ToBeDisabled, "it is enabled"},
		{"disabled", "#d", (*Expectation).ToBeDisabled, (*Expectation).ToBeEnabled, "it is disabled"},
		{"editable", "#i", (*Expectation).ToBeEditable, (*Expectation).ToBeEmpty, "it is not empty"},
		{"read only", "#r", (*Expectation).ToBeEmpty, (*Expectation).ToBeEditable, "it is read only"},
		{"checked", "#c", (*Expectation).ToBeChecked, (*Expectation).ToBeFocused, "it is not focused"},
		{"unchecked", "#u", (*Expectation).ToBeEnabled, (*Expectation).ToBeChecked, "it is not checked"},
		{"text", "#h", using((*Expectation).ToHaveText, "Hello World"), using((*Expectation).ToHaveText, "Hello"), `found "Hello   World", expected "Hello"`},
		{"text regex", "#h", using((*Expectation).ToHaveText, RE("^hello\\s+w", "i")), using((*Expectation).ToHaveText, RE("^w")), "expected /^w/"},
		{"contains", "#h", using((*Expectation).ToContainText, "lo Wo"), using((*Expectation).ToContainText, "lo  wo"), "expected"},
		{"list", "li", using((*Expectation).ToHaveText, []string{"one", "two", "three"}), using((*Expectation).ToHaveText, []string{"one", "three"}), `found ["one" "two" "three"], expected ["one" "three"]`},
		{"part of a list", "li", using((*Expectation).ToContainText, []string{"on", "thr"}), using((*Expectation).ToContainText, []string{"thr", "on"}), ""},
		{"empty list", ".none", using((*Expectation).ToHaveText, []string{}), using((*Expectation).ToHaveText, []string{"x"}), "found [], expected"},
		{"value", "#i", with((*Expectation).ToHaveValue, any("v")), with((*Expectation).ToHaveValue, any("w")), "the field has another value"},
		{"count", "li", with((*Expectation).ToHaveCount, 3), with((*Expectation).ToHaveCount, 2), "found 3, expected 2"},
		{"no elements", ".none", with((*Expectation).ToHaveCount, 0), with((*Expectation).ToHaveCount, 1), "found 0, expected 1"},
		{"attribute", "#h", attribute("data-x", ""), attribute("data-x", "1"), `found "", expected "1"`},
		{"attribute exists", "#h", attributeSet("data-x"), attributeSet("data-y"), "it is not there"},
		{"missing attribute", "#h", attribute("id", RE("^h$")), attribute("data-y", ""), "found nothing"},
		{"class", "#h", with((*Expectation).ToHaveClass, any("big red")), with((*Expectation).ToHaveClass, any("big")), `found "big red", expected "big"`},
		{"classes", "li", with((*Expectation).ToHaveClass, any([]string{"a", "b c", ""})), with((*Expectation).ToHaveClass, any([]string{"a"})), ""},
		{"css", "#h", colored("rgb(1, 2, 3)"), colored("red"), `found "rgb(1, 2, 3)", expected "red"`},
		{"accessible name", "#i", using((*Expectation).ToHaveAccessibleName, "First name"), using((*Expectation).ToHaveAccessibleName, "First"), `found "First name"`},
		{"text in any case", "#h", using((*Expectation).ToHaveText, "HELLO world", TextOption(IgnoreCase())), using((*Expectation).ToHaveText, "HELLO world"), ""},
		{"regex in any case", "#h", using((*Expectation).ToContainText, RE("^HELLO"), TextOption(IgnoreCase())), using((*Expectation).ToContainText, RE("^HELLO")), "expected /^HELLO/"},
		{"list of both", "li", using((*Expectation).ToHaveText, []any{"ONE", RE("^T"), "three"}, TextOption(IgnoreCase())), using((*Expectation).ToHaveText, []any{"one", RE("^T"), "three"}), `expected ["one" /^T/ "three"]`},
		{"rendered text", "#mixed", using((*Expectation).ToHaveText, "seen", InnerTextOnly()), using((*Expectation).ToHaveText, "seen"), `found "seen hidden"`},
		{"attribute in any case", "#h", attribute("class", "BIG red", IgnoreCase()), attribute("class", "BIG red"), ""},
		{"some classes", "#h", with((*Expectation).ToContainClass, any("red  big")), with((*Expectation).ToContainClass, any("red bi")), `found "big red", expected "red bi"`},
		{"some classes of a list", "li[class]", with((*Expectation).ToContainClass, any([]string{"a", "c"})), with((*Expectation).ToContainClass, any([]string{"c", "a"})), `found ["a" "b c"], expected ["c" "a"]`},
		{"id", "#h", with((*Expectation).ToHaveID, any("h")), with((*Expectation).ToHaveID, any("H")), `found "h", expected "H"`},
		{"role", "#h", with((*Expectation).ToHaveRole, "heading"), with((*Expectation).ToHaveRole, "banner"), `found "heading", expected "banner"`},
		{"no role", "#hid", with((*Expectation).ToHaveID, any("hid")), with((*Expectation).ToHaveRole, "button"), `expected "button"`},
		{"values", "#many", with((*Expectation).ToHaveValues, any([]string{"r", "b"})), with((*Expectation).ToHaveValues, any([]string{"b", "r"})), `found ["r" "b"], expected ["b" "r"]`},
		{"values of a pattern", "#many", with((*Expectation).ToHaveValues, any([]any{RE("^r"), "b"})), with((*Expectation).ToHaveValues, any([]string{"r"})), ""},
		{"no values", "#fewer", with((*Expectation).ToHaveValues, any([]string{})), with((*Expectation).ToHaveValues, any([]string{"r"})), "found []"},
		{"indeterminate", "#half", (*Expectation).ToBeIndeterminate, (*Expectation).ToBeChecked, "it is not checked"},
		{"not indeterminate", "#u", (*Expectation).ToBeEnabled, (*Expectation).ToBeIndeterminate, "it is not checked"},
		{"part in the viewport", "#tall", inViewport(InViewportRatio(0.2)), inViewport(InViewportRatio(0.9)), "of it is in the viewport, expected 0.9 or more"},
		{"pseudo element", "#pseudo", colored("rgb(1, 2, 3)", Pseudo("before")), colored("rgb(3, 2, 1)", Pseudo("before")), `found "rgb(1, 2, 3)"`},
		{"description", "#i", using((*Expectation).ToHaveAccessibleDescription, "as in YOUR passport", MatchOption(IgnoreCase())), using((*Expectation).ToHaveAccessibleDescription, "as in YOUR passport"), `found "As in your passport"`},
		{"error message", "#wrong", using((*Expectation).ToHaveAccessibleErrorMessage, RE("too long")), using((*Expectation).ToHaveAccessibleErrorMessage, ""), `found "It is too long"`},
		{"property", "#h", property("state.step", 3), property("state.step", "3"), `found 3, expected "3"`},
		{"date property", "#h", property("state.at", time.UnixMilli(1627503992000)), property("state.at", time.UnixMilli(1627503992001)), `found "2021-07-28T20:26:32.000Z"`},
		{"object property", "#h", property("state.list", []any{1, nil, map[string]any{"a": "b"}}), property("state.list", []any{1}), `found [1,null,{"a":"b"}], expected [1]`},
		{"property null", "#h", property("state.none", nil), property("state.lost", nil), "the element has no such property"},
		{"property of the browser", "#i", property("tagName.length", 5), property("value", "w"), "the field has another value"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := Expect(p.Locator(c.selector))
			do(t, c.holds(e, short()))
			do(t, c.fails(e.Not(), short()))
			failsWith(t, c.fails(e, short()), ErrExpectation, "expect to ", c.reason, "(timed out)")
			failsWith(t, c.holds(e.Not(), short()), ErrExpectation, "expect not to ")
		})
	}
	t.Run("invalid", func(t *testing.T) {
		e := Expect(p.Locator("#h"))
		for _, err := range []error{
			e.ToHaveText(short(), 5), e.ToHaveValue(short(), []string{"a"}), e.ToHaveCount(short(), -1),
			e.ToHaveText(short(), Regex{Source: "("}), Expect(p.Locator("")).ToBeVisible(short()),
			e.ToHaveValue(short(), "x"), e.ToBeChecked(short()), ExpectPage(p).ToHaveURL(short(), 3),
		} {
			failsWith(t, err, ErrInvalid)
		}
		failsWith(t, e.ToHaveAttribute(short(), "id", nil), ErrInvalid, "ToHaveAttributeSet")
		// The inverted check of a mistake must not pass either.
		for _, e := range []*Expectation{e, e.Not()} {
			for reason, err := range map[string]error{
				`there is no role "buton"`:                e.ToHaveRole(short(), "buton"),
				`there is no role ""`:                     e.ToHaveRole(short(), ""),
				"name a class":                            e.ToContainClass(short(), " "),
				"ToContainClass takes no Regex":           e.ToContainClass(short(), []any{"a", RE("b")}),
				"compare with a list":                     e.ToHaveValues(short(), "r"),
				"Not a select element with a multiple":    e.ToHaveValues(short(), []string{}),
				"no CSS property colour":                  e.ToHaveCSS(short(), "colour", "red"),
				"write background-color":                  e.ToHaveCSS(short(), "backgroundColor", "red"),
				`"before" or "after", not "::before"`:     e.ToHaveCSS(short(), "color", "red", Pseudo("::before")),
				"goes from 0 to 1, not 50":                e.ToBeInViewport(short(), InViewportRatio(50)),
				"goes from 0 to 1, not NaN":               e.ToBeInViewport(short(), InViewportRatio(math.NaN())),
				`"a..b" is not the name of a property`:    e.ToHaveJSProperty(short(), "a..b", 1),
				"a property is compared with a value":     e.ToHaveJSProperty(short(), "a", RE("b")),
				"unsupported value: NaN":                  e.ToHaveJSProperty(short(), "a", math.NaN()),
				"compare with a string or a":              e.ToHaveText(short(), []any{"a", 5}),
				"compare with a string or a saltimbanque": e.ToHaveID(short(), []string{"h"}),
			} {
				failsWith(t, err, ErrInvalid, reason)
			}
		}
		failsWith(t, Expect(p.Locator("li")).ToBeVisible(within(t, time.Second)), ErrAmbiguous, "3 elements match", "one")
	})
	t.Run("a missing element shows near matches", func(t *testing.T) {
		failsWith(t, Expect(p.GetByRole("button", Name("onn"))).ToBeVisible(within(t, 200*time.Millisecond)),
			ErrExpectation, "no element matches", `getByRole("button", Name("on"`)
	})
	t.Run("after the deadline and after a cancel", func(t *testing.T) {
		late, cancel := context.WithDeadline(testContext(t), time.Now().Add(-time.Second))
		defer cancel()
		do(t, Expect(p.Locator("#h")).ToBeVisible(late))
		failsWith(t, Expect(p.Locator("#h")).ToBeHidden(late), ErrExpectation, "it is visible")
		do(t, ExpectPage(p).ToHaveURL(late, "about:blank"))
		cancelled, stop := context.WithCancel(testContext(t))
		stop()
		failsWith(t, Expect(p.Locator("#h")).ToBeVisible(cancelled), context.Canceled)
	})
}

// Neither a check nor its opposite holds for something that is not there, and what a page
// calls its fields does not matter.
func TestChecksAreNotFooled(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	content(t, p, `<form id=f class="a b" title=T><input name=id><input name=classList><input name=getAttribute><input name=hasAttribute><input name=innerText></form>
		<svg id=s><text>drawn</text></svg><p id=p>x</p><select id=one><option value=r></select><button id=b hidden>b</button><script>
		p.map = new Map([[1, 2]]); p.list = new Array(2); p.date = new Date(0); p.self = p; p.self2 = { me: null }; p.self2.me = p.self2;
		Object.defineProperty(p, 'broken', { get() { throw new Error('not now'); } });</script>`)
	short := func() context.Context { return within(t, 60*time.Millisecond) }
	never := func(name, selector string, m matcher, reason string) {
		t.Helper()
		e := Expect(p.Locator(selector))
		for _, e := range []*Expectation{e, e.Not()} {
			err := m(e, short())
			if err == nil {
				t.Errorf("%s of %s holds, inverted: %v", name, selector, e.not)
			} else {
				errorHas(t, err, reason)
			}
		}
	}
	checks := map[string]matcher{
		"class": with((*Expectation).ToContainClass, any("a")), "id": with((*Expectation).ToHaveID, any("a")),
		"role": with((*Expectation).ToHaveRole, "button"), "values": with((*Expectation).ToHaveValues, any([]string{"a"})),
		"no values": with((*Expectation).ToHaveValues, any([]string{})), "property": property("id", "a"), "indeterminate": (*Expectation).ToBeIndeterminate,
		"description": using((*Expectation).ToHaveAccessibleDescription, ""), "error": using((*Expectation).ToHaveAccessibleErrorMessage, ""),
		"css": colored("red", Pseudo("before")), "text": using((*Expectation).ToHaveText, "", InnerTextOnly()),
	}
	for name, m := range checks {
		never(name, "#none", m, "no element matches")
	}
	never("pseudo", "#p", colored("rgb(0, 0, 0)", Pseudo("before")), "found nothing")
	never("inner text", "#s", using((*Expectation).ToHaveText, "drawn", InnerTextOnly()), "not an HTML element")
	never("inner text of a list", "#s", using((*Expectation).ToHaveText, []string{"drawn"}, InnerTextOnly()), "not an HTML element")
	never("values", "#one", checks["values"], "Not a select element")
	never("indeterminate", "#p", checks["indeterminate"], "Not a checkbox")
	never("broken property", "#p", property("broken", 1), "the page fails when somebody reads it: Error: not now")

	// An element without a box is nowhere, also with a ratio of 0.
	failsWith(t, Expect(p.Locator("#b")).ToBeInViewport(short(), InViewportRatio(0)), ErrExpectation, "outside of the viewport")

	for selector, list := range map[string][2][]matcher{
		"#f": {{
			with((*Expectation).ToHaveID, any("f")), with((*Expectation).ToHaveClass, any("a b")), with((*Expectation).ToContainClass, any("b a")),
			with((*Expectation).ToContainClass, any([]string{"b"})), attribute("title", "T"), attributeSet("title"),
			using((*Expectation).ToHaveText, "", InnerTextOnly()), using((*Expectation).ToHaveText, []string{""}, InnerTextOnly()),
		}, {with((*Expectation).ToContainClass, any("c")), attributeSet("name"), attribute("title", "t")}},
		"#p": {{property("date", "1970-01-01T00:00:00Z"), property("map.size", 1)}, {
			property("map", map[string]any{}), property("list", []any{}), property("list", []any{nil, nil}), property("date", 0), property("date", "1970"),
			property("self", map[string]any{}), property("self2", map[string]any{"me": 1}), property("a.b", nil),
			attribute("id", "P"),
		}},
	} {
		e := Expect(p.Locator(selector))
		for i, m := range list[0] {
			if err, inverted := m(e, short()), m(e.Not(), short()); err != nil || inverted == nil {
				t.Errorf("%s, check %d: %v, inverted %v", selector, i, err, inverted)
			}
		}
		for i, m := range list[1] {
			if err, inverted := m(e, short()), m(e.Not(), short()); err == nil || inverted != nil {
				t.Errorf("%s, wrong check %d: %v, inverted %v", selector, i, err, inverted)
			}
		}
	}
}

func TestChecksCoverSecrets(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	const secret = "correct-horse-battery"
	p.Context().AddSecrets(secret)
	content(t, p, `<p id=`+secret+` class=`+secret+` aria-description=`+secret+`>x</p><select multiple><option selected value=`+secret+`></select>`)
	short := func() context.Context { return within(t, 60*time.Millisecond) }
	script[any](t, p, `() => { document.querySelector('p').state = { token: '`+secret+`' }; }`)
	e := Expect(p.Locator("p"))
	for _, err := range []error{
		e.ToHaveID(short(), "a"), e.ToContainClass(short(), "a"), e.ToHaveAccessibleDescription(short(), "a"), e.ToHaveJSProperty(short(), "state", secret),
		e.ToHaveJSProperty(short(), "state.token", "a"), Expect(p.Locator("select")).ToHaveValues(short(), []string{"a"}),
	} {
		failsWith(t, err, ErrExpectation, "found ", "***")
		if strings.Contains(err.Error(), secret) {
			t.Error(err)
		}
	}
}

func TestExpectPage(t *testing.T) {
	t.Parallel()
	srv := startServer(t)
	srv.Handle("/shop.html", testserver.Route{Body: expectPage})
	p := openPage(t, BaseURL(srv.Prefix))
	openAt(t, p, "/shop.html")
	short := func() context.Context { return within(t, 100*time.Millisecond) }
	e := ExpectPage(p)
	do(t, e.ToHaveURL(short(), "/shop.html"))
	do(t, e.ToHaveURL(short(), "**/shop.*"))
	do(t, e.ToHaveURL(short(), RE("shop")))
	do(t, e.Not().ToHaveURL(short(), "/other.html"))
	do(t, e.ToHaveURL(short(), "/SHOP.html", IgnoreCase()))
	do(t, e.ToHaveURL(short(), RE("SHOP"), IgnoreCase()))
	failsWith(t, e.ToHaveURL(short(), RE("SHOP")), ErrExpectation)
	failsWith(t, e.ToHaveURL(short(), func(string) bool { return true }, IgnoreCase()), ErrInvalid, "IgnoreCase")
	failsWith(t, e.ToHaveURL(short(), ""), ErrInvalid, "every address matches an empty text")
	do(t, e.ToHaveTitle(short(), "My shop"))
	do(t, e.ToHaveTitle(short(), RE("^My")))
	failsWith(t, e.ToHaveURL(short(), "/other.html"), ErrExpectation, "/shop.html", "(timed out)")
	failsWith(t, e.Not().ToHaveURL(short(), "/shop.html"), ErrExpectation, "expect not to have URL")
	failsWith(t, e.ToHaveTitle(short(), "shop"), ErrExpectation, `expect to have title: found "My shop"`)
	script[any](t, p, `setTimeout(() => { history.pushState({}, '', '/later'); document.title = 'Later' }, 200)`)
	do(t, e.ToHaveURL(testContext(t), "/later"))
	do(t, e.ToHaveTitle(testContext(t), "Later"))
	do(t, p.Close())
	failsWith(t, e.ToHaveURL(short(), "/later"), ErrClosed)
	failsWith(t, e.ToHaveTitle(short(), "Later"), ErrClosed)
}

func TestWaitFor(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	content(t, p, `<p id=a>a</p><p id=b hidden>b</p>`)
	a, b := p.Locator("#a"), p.Locator("#b")
	do(t, a.WaitFor(testContext(t), "visible")) // loads the script, which takes longest
	for _, c := range []struct {
		l     *Locator
		state State
		kind  error
		text  string
	}{
		{a, StateVisible, nil, ""}, {a, StateAttached, nil, ""}, {b, StateAttached, nil, ""}, {b, StateHidden, nil, ""}, {p.Locator("#c"), StateDetached, nil, ""},
		{a, StateHidden, ErrNotReady, "it is visible"}, {b, StateDetached, ErrNotReady, "it is attached"}, {b, StateVisible, ErrNotReady, "display: none"},
		{p.Locator("#c"), StateVisible, ErrNotFound, "no element"},
	} {
		err := c.l.WaitFor(within(t, 100*time.Millisecond), c.state)
		if !errors.Is(err, c.kind) || err != nil && !strings.Contains(err.Error(), c.text) {
			t.Errorf("wait for %s to be %s: %v", c.l, c.state, err)
		}
	}
	script[any](t, p, `setTimeout(() => { document.getElementById('b').hidden = false; document.getElementById('a').remove() }, 150)`)
	do(t, b.WaitFor(testContext(t), "visible"))
	do(t, a.WaitFor(testContext(t), "detached"))
}
