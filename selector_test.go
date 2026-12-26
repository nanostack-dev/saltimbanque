package saltimbanque

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

type goldenLocator struct{ Expression, Selector string }

// The Go twin of every line of internal/injected/testdata/locators.txt, in the
// same order. locators.json holds what Playwright 1.66.1 makes of these lines.
func goldenTwins(p *Page) []*Locator {
	li := p.Locator("li")
	return []*Locator{
		p.GetByRole("button", Name("Submit")),
		p.GetByRole("button", Name("submit"), Exact()),
		p.GetByRole("button", Exact(), Name("Submit")),
		p.GetByRole("button", Name("Submit"), IncludeHidden()),
		p.GetByRole("button", Name("Submit"), Disabled(true)),
		p.GetByRole("button", Name(RE("^sub.*r$", "i"))),
		p.GetByRole("button", Name(`Close "it"`)),
		p.Locator("internal:role=button[pressed=mixed]"),
		p.GetByRole("heading", Level(1)),
		p.GetByRole("heading", Name("hello world")),
		p.GetByRole("checkbox", Checked(true)),
		p.GetByRole("option", Selected(true)),
		p.GetByRole("link", Name("read more")),
		p.GetByRole("img"),
		p.GetByRole("textbox", Name("Email address")),
		p.GetByRole("button", Name("Buy")),
		p.GetByLabel("email"),
		p.GetByLabel("Password"),
		p.GetByLabel("labelled by"),
		p.GetByLabel("Aria only", Exact()),
		p.GetByPlaceholder("EXAMPLE"),
		p.GetByPlaceholder("deep"),
		p.GetByAltText("logo"),
		p.GetByTitle("Your password", Exact()),
		p.GetByTestID("tid"),
		p.GetByTestID(RE(`tid\d`)),
		p.GetByText("hello world"),
		p.GetByText("Hello World", Exact()),
		p.GetByText("one two"),
		p.GetByText("soft"),
		p.GetByText("a b"),
		p.GetByText("Send it"),
		p.GetByText("Read more"),
		p.GetByText("Shadow"),
		p.GetByText(RE("^hello")),
		p.GetByText(`it's "quoted" >> here`),
		p.GetByText(RE(`it's "quoted" >> h`)),
		li.Filter(HasText("Pear")).GetByRole("button"),
		li.Filter(Has(p.GetByText("Apple"))),
		li.Filter(HasNot(p.GetByText("Apple"))),
		li.Filter(HasNotText("pear")),
		li.Filter(Visible(true)),
		li.Filter(Visible(false)),
		li.First(),
		li.Last(),
		li.Nth(1),
		li.Nth(9),
		p.GetByRole("button").And(p.Locator("#b2")),
		p.Locator("#li2").Or(p.Locator("#h1")),
		p.Locator("ul").combine("Locator", "internal:chain", p.Locator("li button")),
		p.Locator("#host button"),
		p.Locator("#inner > input"),
		p.Locator(`css=button:has-text("order")`),
		p.Locator("ul >> text=Apple"),
		p.Locator(`text="Apple"`),
		p.Locator("//li[2]"),
		p.Locator("li:nth-match(li, 2)"),
		p.Locator("button:right-of(#b1)"),
		p.Locator("button:visible"),
		p.Locator(":light(#sb1)"),
		p.GetByRole("button", Name("")),
		p.GetByRole("button", Expanded(true)),
		p.GetByRole("button", Expanded(false), Disabled(false), Name("Submit")),
		p.GetByRole("button", Name("More >> options")),
		p.GetByRole("button", Description("one two")),
		p.GetByRole("button", Name("Described"), Description(RE("^one")), Exact()),
		p.GetByRole("checkbox", Checked(false), Name("news")),
		p.GetByRole("button", Name(RE(`more >> "?opt`, "i"))),
		p.GetByRole("button", Name(RE("a/b|Submit$"))),
		p.GetByRole("link", Name("Docs")),
		p.GetByRole("navigation", Name("Main")).GetByRole("link").First(),
		p.GetByRole("row", Name("Grace")).GetByRole("button", Name("Edit")),
		p.GetByRole("row").Filter(Has(p.GetByRole("cell", Name("Ada"))), HasText("Edit"), Visible(true)).GetByRole("button"),
		p.GetByRole("row").Filter(HasNotText("Ada"), HasNot(p.Locator("#nope"))),
		p.GetByText("a/b"),
		p.GetByText(RE(`^a\/b$`)),
		p.GetByText(`back\slash`),
		p.GetByText("<b>&"),
		p.GetByText("one\ttwo"),
		p.GetByLabel(RE("^pass", "i")),
		p.GetByLabel("Shadowed name"),
		p.GetByRole("textbox", Name("Shadowed name")),
		p.GetByTitle(RE("PASS", "i")),
		p.GetByAltText("Logo image", Exact()),
		p.GetByPlaceholder(RE("deep", "i")),
		p.Locator("ul").GetByText("Apple").Or(p.GetByText("Pear")).Last(),
		p.Locator("button").Filter(HasText(RE("submit", "i"))).Nth(-1),
		p.Locator("#row1, #row2").Locator("button", HasText("Edit")),
		p.Locator("form").GetByRole("button"),
		p.Locator(`[data-path="a/b"]`),
		p.Locator("id=nav"),
		p.FrameLocator("#fr").GetByRole("button"),
		p.FrameLocator("#fr").GetByLabel("FName"),
		p.Locator("iframe").First().ContentFrame().Locator("button"),
		p.FrameLocator("iframe").Last().GetByText("In frame"),
		p.FrameLocator("#fr").Owner(),
		p.Locator("body").FrameLocator("#fr2").Locator("input").First(),
	}
}

func TestSelectorsEqualPlaywright(t *testing.T) {
	raw, err := os.ReadFile("internal/injected/testdata/locators.json")
	if err != nil {
		t.Fatal(err)
	}
	var goldens []goldenLocator
	if err := json.Unmarshal(raw, &goldens); err != nil {
		t.Fatal(err)
	}
	twins := goldenTwins(&Page{})
	if len(goldens) != len(twins) || len(twins) < 60 {
		t.Fatalf("%d goldens, %d locators", len(goldens), len(twins))
	}
	for i, l := range twins {
		if err := l.invalid("test"); err != nil {
			t.Error(err)
		}
		if got := l.fullSelector(); got != goldens[i].Selector {
			t.Errorf("%s\n got %s\nwant %s", goldens[i].Expression, got, goldens[i].Selector)
		}
	}
}

func TestLocatorString(t *testing.T) {
	p := &Page{}
	for _, c := range []struct {
		l    *Locator
		want string
	}{
		{p.GetByRole("button", Name("Save")), `getByRole("button", Name("Save"))`},
		{p.GetByRole("button", Name(`a "b" ]`), Description(RE("[/]x/", "i")), Exact(), Pressed(true), IncludeHidden()), `getByRole("button", IncludeHidden(), Name("a \"b\" ]"), Description(RE("[/]x/", "i")), Pressed(true), Exact())`},
		{p.GetByRole("heading", Level(2)).First(), `getByRole("heading", Level(2)).first()`},
		{p.GetByText("Hi", Exact()).Nth(3), `getByText("Hi", Exact()).nth(3)`},
		{p.GetByText(RE(`it's >> "x"`)), `getByText(RE("it's >> \"x\""))`},
		{p.GetByText("a\nb\u0001"), `getByText("a\nb\x01")`},
		{p.GetByLabel("Email"), `getByLabel("Email")`},
		{p.GetByPlaceholder("x"), `getByPlaceholder("x")`},
		{p.GetByAltText("x"), `getByAltText("x")`},
		{p.GetByTitle("x"), `getByTitle("x")`},
		{p.GetByTestID("x"), `getByTestID("x")`},
		{p.Locator("li", HasText("a")).Last(), `locator("li").filter(HasText("a")).last()`},
		{p.Locator("li").Filter(Has(p.GetByText("b").First()), HasNotText(RE("c")), Visible(true)), `locator("li").filter(HasNotText(RE("c"))).filter(Has(getByText("b").first())).filter(Visible(true))`},
		{p.Locator("a").And(p.Locator("b")).Or(p.GetByTitle("c")), `locator("a").and(locator("b")).or(getByTitle("c"))`},
		{p.FrameLocator("#f").GetByText("x"), `frameLocator("#f").getByText("x")`},
		{p.GetByTitle("f").ContentFrame().Locator("x"), `getByTitle("f").contentFrame().locator("x")`},
		{p.Locator("text=it's >> b"), `locator("text=it's").locator("b")`},
		{p.Locator(`xpath=//a[@x="1"]`), `locator("xpath=//a[@x=\"1\"]")`},
	} {
		if got := c.l.String(); got != c.want {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
	}
}

func TestHops(t *testing.T) {
	p := &Page{}
	inner := p.FrameLocator("#a").FrameLocator("#b >> nth=1").First()
	for _, c := range []struct {
		l        *Locator
		frames   []string
		selector string
	}{
		{p.Locator("x"), nil, "x"},
		{inner.Locator("x").Locator("y"), []string{"#a", "#b >> nth=1 >> nth=0"}, "x >> y"},
		{inner.Owner(), []string{"#a"}, "#b >> nth=1 >> nth=0"},
		{p.Locator("#a >> internal:control=enter-frame >> x"), []string{"#a"}, "x"},
		{inner.Locator("x", Has(inner.Locator("y"))), []string{"#a", "#b >> nth=1 >> nth=0"}, `x >> internal:has="y"`},
	} {
		if frames, selector := c.l.hops(); !slices.Equal(frames, c.frames) || selector != c.selector || c.l.err != nil {
			t.Errorf("%s: %q %q %v", c.l, frames, selector, c.l.err)
		}
	}
}

func TestLocatorsAreImmutable(t *testing.T) {
	p := &Page{}
	frame := p.FrameLocator("#a").FrameLocator("#b")
	first, second := frame.FrameLocator("#c").Locator("x"), frame.FrameLocator("#d").Locator("x")
	if first.frames[2] != "#c" || second.frames[2] != "#d" {
		t.Errorf("shared frames: %q %q", first.frames, second.frames)
	}
	base := p.Locator("li")
	_ = base.First()
	_ = base.Filter(HasText("a"), Has(nil))
	if base.selector != "li" || base.err != nil {
		t.Errorf("changed to %+v", base)
	}
}

func TestLocatorMistakes(t *testing.T) {
	p, other := &Page{}, &Page{}
	for _, c := range []struct {
		l    *Locator
		want string
	}{
		{p.GetByText(5), "GetByText needs a string or a saltimbanque.Regex, not int"},
		{p.GetByRole("button", Name(nil)), "Name needs a string"},
		{p.GetByRole("button", Name(Regex{Source: "(?i)a"})), "JavaScript has no (?i)"},
		{p.GetByRole("a[b]"), "is not a role"},
		{p.GetByText("a", Name("b")), "Name works only with GetByRole, not with GetByText"},
		{p.Locator("a", Exact()), "Exact does not work with Locator"},
		{p.Locator("a").Filter(Level(1)), "Level works only with GetByRole, not with Filter"},
		{p.Locator(" "), "the selector is empty"},
		{p.Locator("a", Has(nil)), "Has needs a locator"},
		{p.Locator("a").And(nil), "And needs a locator"},
		{p.Locator("a").Or(other.Locator("b")), "Or has a locator of another page"},
		{p.Locator("a", Has(p.FrameLocator("f").Locator("b"))), "Has has a locator of another frame"},
		{p.Locator("a", Has(p.GetByText(5))).First(), "GetByText needs"},
		{p.Locator("internal:control=enter-frame >> a"), "before it names the iframe"},
		{p.Locator("a >> internal:control=enter-frame"), "names only an iframe"},
		{p.Locator("internal:control=any-frame >> a"), "is not supported"},
		{p.FrameLocator("").Locator("a"), "the selector is empty"},
	} {
		err := c.l.invalid("click")
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.l, err, c.want)
		}
	}
}

func TestTestIDAttribute(t *testing.T) {
	p := &Page{}
	p.context = &BrowserContext{}
	p.context.cfg.testIDAttribute = "data-qa"
	if got := p.GetByTestID("x").selector; got != `internal:testid=[data-qa="x"s]` {
		t.Error(got)
	}
	p.context.cfg.testIDAttribute = "data-qa,data-test"
	l := p.GetByTestID("x")
	if l.selector != `internal:testid=["data-qa,data-test"="x"s]` || l.String() != `getByTestID("x")` {
		t.Error(l.selector, l)
	}
}

func TestDescribeMatches(t *testing.T) {
	got := describeMatches([]injected.Match{
		{Selector: `internal:role=link[name="Sign in"i]`, Note: "its role is link"},
		{Selector: `#a >> nth=0`},
	}, &redact.Set{})
	want := []string{`getByRole("link", Name("Sign in")) (its role is link)`, `locator("#a").first()`}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}
