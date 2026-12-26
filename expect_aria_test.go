package saltimbanque

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestToMatchAriaSnapshot(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	content(t, p, `<main><h1 class=a>Your cart</h1><ul><li>Tea x 2</li><li>Cup</li></ul>
		<label>Code <input value=typed></label><label>Note <input placeholder=Short></label>
		<button aria-expanded=false>More</button><button>Pay</button><a href="/terms">Terms</a><a>No address</a></main>
		<div role=group><p>In a group</p></div><div id=hid hidden><button>Hidden</button></div><b id=empty></b>
		<div id=host></div><script>host.attachShadow({mode: 'open'}).innerHTML = '<button>In a shadow</button>'</script>`)
	short := func() context.Context { return within(t, 60*time.Millisecond) }
	for _, c := range []struct {
		selector, yes, no string
	}{
		{"main", `- heading "Your cart"`, `- heading "your cart"`},
		{"main", `- heading "Your cart" [level=1]`, `- heading "Your"`},
		{"main", `- heading /Your/`, `- heading /^cart/`},
		{"main", "- main:\n  - list:\n    - listitem: /Tea .* \\d+/", "- main:\n  - list:\n    - listitem: Tea"},
		{"main", "- list:\n  - listitem\n  - listitem", "- list:\n  - listitem\n  - listitem\n  - listitem"},
		{"main", "- list:\n  - listitem: Cup", "- list:\n  - listitem: Cup\n  - listitem"},
		{"main", "- list:\n  - /children: equal\n  - listitem\n  - listitem", "- list:\n  - /children: equal\n  - listitem"},
		{"main", "- /children: equal\n- main", "- /children: equal\n- list"},
		{"#empty", "- /children: equal\n- text: x", ""},
		{"main", "- textbox \"Code\": typed", "- textbox \"Code\": type"},
		{"main", "- textbox \"Note\":\n  - /placeholder: /^Sh/", "- textbox \"Code\":\n  - /placeholder: /./"},
		{"main", `- button "More" [expanded=false]`, `- button "Pay" [expanded=false]`},
		{"main", "- link:\n  - /url: /terms", "- link:\n  - /url: /./\n  - text: No address"},
		{"main", `- link "Terms"`, `- link "No address"`},
		{"main", `- button`, "- paragraph: In a group"},
		{"body", "- group:\n  - /children: deep-equal\n  - paragraph: In a group", "- group:\n  - /children: deep-equal\n  - paragraph"},
		{"body", `- button "In a shadow"`, `- button "Hidden"`},
		{"body", "- heading\n- list", "- list\n- heading"},
		{"body", "- text: In a group", "- text: In a"},
	} {
		e := Expect(p.Locator(c.selector))
		if c.no == "" {
			c.yes, c.no = "", c.yes
		}
		for template, want := range map[string]bool{c.yes: true, c.no: false} {
			if template == "" {
				continue
			}
			err, inverted := e.ToMatchAriaSnapshot(short(), template), e.Not().ToMatchAriaSnapshot(short(), template)
			if (err == nil) != want || (inverted == nil) == want {
				t.Errorf("%s is %v: %v, inverted %v", template, want, err, inverted)
			}
		}
	}
	for _, e := range []*Expectation{Expect(p.Locator("#none")), Expect(p.Locator("#none")).Not()} {
		failsWith(t, e.ToMatchAriaSnapshot(short(), "- button"), ErrExpectation, "no element matches")
	}
	for template, want := range map[string]string{
		"":                     "aria snapshot: the template is empty",
		"- heading: Your cart": `write heading "Your cart"`,
		"- buton":              `there is no element with the role "buton"`,
		`- button /(?i)save/`:  "regular expression",
		"- text: /[a/":         "regular expression",
	} {
		failsWith(t, Expect(p.Locator("main")).ToMatchAriaSnapshot(short(), template), ErrInvalid, want)
		failsWith(t, ExpectPage(p).Not().ToMatchAriaSnapshot(short(), template), ErrInvalid, want)
	}
	failsWith(t, Expect(p.GetByRole("button")).ToMatchAriaSnapshot(short(), "- button"), ErrAmbiguous)
}

func TestToMatchAriaSnapshotSays(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	const secret = "correct-horse-battery"
	p.Context().AddSecrets(secret)
	content(t, p, `<h1>Cart</h1><button disabled>Pay</button><input aria-label=Code value=typed><p>Token: `+secret+`</p><p>`+strings.Repeat("a", 190)+secret+`</p>`)
	short := func() context.Context { return within(t, 60*time.Millisecond) }
	err := ExpectPage(p).ToMatchAriaSnapshot(short(), "- heading \"Cart\"\n- button \"Pay\" [disabled=false]\n- textbox: mine\n- paragraph: 'Token: "+secret+" x'")
	failsWith(t, err, ErrExpectation, `expect to match aria snapshot: the accessible content is different (- only in the template, + only on the page) (timed out)
  - heading "Cart" [level=1]
- - button "Pay" [disabled=false]
- - textbox: (not shown)
- - paragraph: "Token: *** x"
+ - button "Pay" [disabled]
+ - textbox "Code": (not shown)
+ - paragraph: "Token: ***"
+ - paragraph: `+strings.Repeat("a", 170))
	for _, text := range []string{"typed", "mine", "corre"} {
		if strings.Contains(err.Error(), text) {
			t.Errorf("%q is in: %v", text, err)
		}
	}
	err = ExpectPage(p).Not().ToMatchAriaSnapshot(short(), "- button")
	failsWith(t, err, ErrExpectation, "expect not to match aria snapshot: the accessible content matches (timed out)")
}

func TestToMatchAriaSnapshotOfFrames(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	content(t, p, `<iframe srcdoc="<button>Inside</button>"></iframe>`)
	ctx := testContext(t)
	do(t, Expect(p.FrameLocator("iframe").Locator("body")).ToMatchAriaSnapshot(ctx, `- button "Inside"`))
	do(t, ExpectPage(p).ToMatchAriaSnapshot(ctx, "- iframe"))
	do(t, ExpectPage(p).Not().ToMatchAriaSnapshot(ctx, "- button"))
	script[any](t, p, `() => { document.documentElement.innerHTML = '<frameset cols="*,*"><frame><frame></frameset>'; }`)
	do(t, ExpectPage(p).ToMatchAriaSnapshot(ctx, "- iframe\n- iframe"))
}
