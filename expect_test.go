package saltimbanque

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

const expectPage = `<title>My  shop</title>
	<h1 id=h class="big red" style="color:rgb(1, 2, 3)" data-x="">Hello   <b>World</b></h1>
	<input id=i value=v aria-label="First name"><input id=r readonly><input id=e><input id=c type=checkbox checked><input id=u type=checkbox>
	<button id=d disabled>off</button><button id=b>on</button><p id=hid style="display:none">x</p><p id=far style="margin-top:3000px">far</p>
	<ul><li class=a>one</li><li class="b c">two</li><li>three</li></ul>`

type matcher func(*Expectation, context.Context) error

func with[T any](fn func(*Expectation, context.Context, T) error, want T) matcher {
	return func(e *Expectation, ctx context.Context) error { return fn(e, ctx, want) }
}

func attribute(name string, want any) matcher {
	return func(e *Expectation, ctx context.Context) error { return e.ToHaveAttribute(ctx, name, want) }
}

func attributeSet(name string) matcher {
	return func(e *Expectation, ctx context.Context) error { return e.ToHaveAttributeSet(ctx, name) }
}

func css(name string, want any) matcher {
	return func(e *Expectation, ctx context.Context) error { return e.ToHaveCSS(ctx, name, want) }
}

func TestExpectations(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	content(t, p, expectPage)
	short := func() context.Context { return within(t, 60*time.Millisecond) }
	for _, c := range []struct {
		name, selector string
		holds          matcher // passes, and fails when inverted
		fails          matcher // the other way round
		reason         string  // of fails
	}{
		{"visible", "#h", (*Expectation).ToBeVisible, (*Expectation).ToBeHidden, "it is visible"},
		{"hidden", "#hid", (*Expectation).ToBeHidden, (*Expectation).ToBeVisible, "it is hidden"},
		{"attached", "#hid", (*Expectation).ToBeAttached, (*Expectation).ToBeInViewport, "it is outside of the viewport"},
		{"viewport", "#h", (*Expectation).ToBeInViewport, (*Expectation).ToBeHidden, ""},
		{"enabled", "#b", (*Expectation).ToBeEnabled, (*Expectation).ToBeDisabled, "it is enabled"},
		{"disabled", "#d", (*Expectation).ToBeDisabled, (*Expectation).ToBeEnabled, "it is disabled"},
		{"editable", "#i", (*Expectation).ToBeEditable, (*Expectation).ToBeEmpty, "it is not empty"},
		{"read only", "#r", (*Expectation).ToBeEmpty, (*Expectation).ToBeEditable, "it is read only"},
		{"checked", "#c", (*Expectation).ToBeChecked, (*Expectation).ToBeFocused, "it is not focused"},
		{"unchecked", "#u", (*Expectation).ToBeEnabled, (*Expectation).ToBeChecked, "it is not checked"},
		{"text", "#h", with((*Expectation).ToHaveText, any("Hello World")), with((*Expectation).ToHaveText, any("Hello")), `found "Hello   World", expected "Hello"`},
		{"text regex", "#h", with((*Expectation).ToHaveText, any(RE("^hello\\s+w", "i"))), with((*Expectation).ToHaveText, any(RE("^w"))), "expected /^w/"},
		{"contains", "#h", with((*Expectation).ToContainText, any("lo Wo")), with((*Expectation).ToContainText, any("lo  wo")), "expected"},
		{"list", "li", with((*Expectation).ToHaveText, any([]string{"one", "two", "three"})), with((*Expectation).ToHaveText, any([]string{"one", "three"})), `found ["one" "two" "three"], expected ["one" "three"]`},
		{"part of a list", "li", with((*Expectation).ToContainText, any([]string{"on", "thr"})), with((*Expectation).ToContainText, any([]string{"thr", "on"})), ""},
		{"empty list", ".none", with((*Expectation).ToHaveText, any([]string{})), with((*Expectation).ToHaveText, any([]string{"x"})), "found [], expected"},
		{"value", "#i", with((*Expectation).ToHaveValue, any("v")), with((*Expectation).ToHaveValue, any("w")), "the field has another value"},
		{"count", "li", with((*Expectation).ToHaveCount, 3), with((*Expectation).ToHaveCount, 2), "found 3, expected 2"},
		{"no elements", ".none", with((*Expectation).ToHaveCount, 0), with((*Expectation).ToHaveCount, 1), "found 0, expected 1"},
		{"attribute", "#h", attribute("data-x", ""), attribute("data-x", "1"), `found "", expected "1"`},
		{"attribute exists", "#h", attributeSet("data-x"), attributeSet("data-y"), "it is not there"},
		{"missing attribute", "#h", attribute("id", RE("^h$")), attribute("data-y", ""), "found nothing"},
		{"class", "#h", with((*Expectation).ToHaveClass, any("big red")), with((*Expectation).ToHaveClass, any("big")), `found "big red", expected "big"`},
		{"classes", "li", with((*Expectation).ToHaveClass, any([]string{"a", "b c", ""})), with((*Expectation).ToHaveClass, any([]string{"a"})), ""},
		{"css", "#h", css("color", "rgb(1, 2, 3)"), css("color", "red"), `found "rgb(1, 2, 3)", expected "red"`},
		{"accessible name", "#i", with((*Expectation).ToHaveAccessibleName, any("First name")), with((*Expectation).ToHaveAccessibleName, any("First")), `found "First name"`},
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
