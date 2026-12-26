package saltimbanque

import (
	"errors"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func TestOnlyVisibleSelectors(t *testing.T) {
	for selector, want := range map[string]string{
		`button`:                           `button >> visible=true`,
		`button >> nth=0`:                  `button >> visible=true >> nth=0`,
		`div >> nth=1 >> button >> nth=-1`: `div >> visible=true >> nth=1 >> button >> visible=true >> nth=-1`,
		`button >> visible=false`:          `button >> visible=false`,
		`button >> visible=false >> nth=0`: `button >> visible=false >> nth=0`,
		`button >> nth=0 >> nth=0`:         `button >> visible=true >> nth=0 >> nth=0`,
		`nth=0`:                            `nth=0`,
		`aria-ref=e2`:                      `aria-ref=e2`,
		`internal:text="a >> nth=0"i`:      `internal:text="a >> nth=0"i >> visible=true`,
		`div >> internal:has="b"`:          `div >> internal:has="b" >> visible=true`,
		`div >> internal:has="b >> nth=0"`: `div >> internal:has="b >> visible=true >> nth=0" >> visible=true`,
		`div >> internal:chain="p >> internal:and=\"b >> nth=0\""`: `div >> internal:chain="p >> internal:and=\"b >> visible=true >> nth=0\"" >> visible=true`,
		`*css=div >> p`: `*css=div >> p >> visible=true`,
	} {
		if got := onlyVisible(selector, true); got != want {
			t.Errorf("%s\ngot  %s\nwant %s", selector, got, want)
		}
	}
}

func TestWithinRefuses(t *testing.T) {
	b := launchBrowser(t)
	p, other := pageOf(t, b), pageOf(t, b)
	content(t, p, "<iframe name=f srcdoc='<div><button>in</button></div>'></iframe><div><button>out</button></div>")
	eventually(t, "the iframe is there", func() bool { return len(p.Frames()) == 2 })
	frame := p.Frames()[1]
	button := p.Locator("button")
	for name, c := range map[string]struct {
		l    *Locator
		says string
	}{
		"nothing":       {button.Within(nil), "Within needs a locator"},
		"no locator":    {button.Within((*Locator)(nil)), "Within needs a locator"},
		"no frame":      {button.Within((*FrameLocator)(nil)), "Within needs a locator"},
		"other page":    {button.Within(other.Locator("div")), "another page"},
		"other frame":   {frame.Locator("button").Within(p.Locator("div")), "another frame"},
		"wrong outside": {button.Within(p.Locator("")), "the selector is empty"},
		"wrong inside":  {p.Locator("").Within(p.Locator("div")), "the selector is empty"},
	} {
		if err := c.l.Click(testContext(t)); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for want, l := range map[string]*Locator{
		"in":  button.Within(frame.Locator("div")),
		"out": button.Within(p.Locator("div")),
	} {
		text, err := l.InnerText(testContext(t))
		if err != nil || text != want {
			t.Errorf("%q, %v, want %q", text, err, want)
		}
	}
}

func TestDescribe(t *testing.T) {
	p := openPage(t)
	content(t, p, "<button>a</button>")
	l := p.GetByRole("button", Name("b")).Describe("save it")
	equal(t, "description", l.Description(), "save it")
	equal(t, "description of the first", l.First().Description(), "")
	equal(t, "description within", l.Within(p.Locator("body")).Description(), "")
	equal(t, "text", l.String(), `save it (getByRole("button", Name("b")))`)
	err := l.Click(within(t, 300*time.Millisecond))
	failsWith(t, err, ErrNotFound, `click save it (getByRole("button", Name("b"))): `)

	p.Context().AddSecrets("sk_live_1234")
	err = l.Describe("key sk_live_1234").Click(within(t, 300*time.Millisecond))
	if err == nil || strings.Contains(err.Error(), "sk_live") {
		t.Errorf("the secret is in %v", err)
	}
}

// The new locator must find the same element, whatever it is.
func TestNormalizeFindsTheSame(t *testing.T) {
	p := isolatedPage(t)
	s := startServer(t)
	s.Handle("/inner", testserver.Route{Header: htmlHeader, Body: `<button>Inside</button><button>Inside</button><div><button>Third</button></div>`})
	openAt(t, p, s.Prefix+"/empty.html")
	content(t, p, `<h1>Shop</h1><button>Buy</button><button>Buy</button><button aria-description="x">Buy "now" >> \ it</button>
		<label>Name <input></label><input placeholder="Search >> here"><p>a</p><p>a</p><section><p>a</p><a href="/x">Go</a></section>
		<div data-testid="a b">t</div><div data-testid="a b"></div><img alt="A picture"><ul><li>1<li>2<li>1</ul><div class="x y"></div>
		<div id=host></div><script>host.attachShadow({mode: 'open'}).innerHTML = '<p>a</p><button>Buy</button>'</script>
		<iframe src="`+s.Cross+`/inner"></iframe><iframe src="`+s.Prefix+`/inner"></iframe>`)
	do(t, p.WaitForLoadState(testContext(t), Load))
	eventually(t, "the iframes are there", func() bool { return len(p.Frames()) == 3 })
	seen := 0
	for _, frame := range p.Frames() {
		all, err := frame.Locator("body *:not(script)").All(testContext(t))
		do(t, err)
		for i, l := range all {
			do(t, l.Evaluate(testContext(t), "(e, i) => { e.number = i }", nil, i))
		}
		for i, l := range all {
			better, err := l.Normalize(testContext(t))
			if err != nil {
				t.Errorf("%s: %v", l, err)
				continue
			}
			got := -1
			if err := better.Evaluate(within(t, 2*time.Second), "e => e.number", &got); err != nil || got != i {
				t.Errorf("%s became %s, which finds %d: %v", l, better, got, err)
			}
			seen++
		}
	}
	if seen < 30 {
		t.Errorf("only %d elements", seen)
	}
}

func TestSelectorEngineMistakes(t *testing.T) {
	b := launchBrowser(t)
	for name, opts := range map[string][]ContextOption{
		"takes letters":     {SelectorEngine("a:b", "{}")},
		"the name is taken": {SelectorEngine("css", "{}")},
		"two of that name":  {SelectorEngine("a", "{}"), SelectorEngine("a", "{}", InPageWorld())},
		"it needs":          {SelectorEngine("a", " ")},
	} {
		_, err := b.NewContext(testContext(t), opts...)
		failsWith(t, err, ErrInvalid, "SelectorEngine", name)
	}

	for says, js := range map[string]string{
		"Unexpected token":     "{ queryAll: ( }",
		"no function queryAll": "{ query() {} }",
		"is not defined":       "missing()",
		"my own reason":        "{ queryAll() { throw new Error('my own reason') } }",
		"in place of":          "{ queryAll: () => ['text'] }",
	} {
		for _, world := range [][]EngineOption{nil, {InPageWorld()}} {
			p := pageOf(t, b, SelectorEngine("own", js, world...))
			start := time.Now()
			err := p.Locator("own=x").Click(testContext(t))
			failsWith(t, err, ErrInvalid, says)
			if d := time.Since(start); d > 3*time.Second {
				t.Errorf("%s: it took %s", says, d)
			}
			do(t, p.Close())
		}
	}
}

func TestSelectorEngineOfThePage(t *testing.T) {
	b := launchBrowser(t, WithChromium(ChromiumOptions{Args: []string{"--site-per-process"}}))
	s := startServer(t)
	const page = `<!doctype html><div id=host></div><script>
		window.marked = new Set();
		host.attachShadow({mode: 'open'}).innerHTML = '<section><button>deep</button></section>';
		for (const root of [document, host.shadowRoot]) for (const e of root.querySelectorAll('button')) marked.add(e);
		document.addEventListener('click', e => window.clicked = e.composedPath()[0].textContent);
		</script>`
	s.Handle("/inner", testserver.Route{Header: htmlHeader, Body: page})
	s.Handle("/", testserver.Route{Header: htmlHeader, Body: page + `<iframe src="` + s.Cross + `/inner"></iframe>`})
	p := pageOf(t, b, SelectorEngine("marked", `() => ({ queryAll: (root, body) =>
		[...window.marked].filter(e => root.contains(e) || root.host || root.shadowRoot) }) // the end`, InPageWorld()))
	openAt(t, p, s.Prefix+"/")
	inner := p.FrameLocator("iframe")
	for _, l := range []*Locator{p.Locator("#host >> marked=x"), p.Locator("#host >> section >> marked=x").First(), inner.Locator("#host >> marked=x")} {
		var text string
		if err := l.Click(testContext(t)); err != nil {
			t.Errorf("%s: %v", l, err)
			continue
		}
		do(t, l.Evaluate(testContext(t), "() => window.clicked", &text))
		equal(t, l.String(), text, "deep")
	}

	// document.open() takes the listeners away.
	for range 3 {
		content(t, p, "<button>new</button>")
		script[any](t, p, "window.marked = new Set([document.querySelector('button')]), 0")
		do(t, p.Locator("marked=x").Click(testContext(t)))
	}
	n, err := p.Locator("marked=x").Count(testContext(t))
	do(t, err)
	equal(t, "count", n, 1)
}

func TestHighlight(t *testing.T) {
	p := openPage(t, Viewport(300, 300))
	content(t, p, `<body style="margin:0"><button style="width:100px;height:100px;border:0;background:white" onclick="window.clicked = true"></button>`)
	button := p.Locator("button")
	before := script[string](t, p, "document.documentElement.outerHTML")

	_, err := p.Locator("nonsense=x").Highlight(testContext(t))
	failsWith(t, err, ErrInvalid, "nonsense")
	_, err = p.Locator("").Highlight(testContext(t))
	failsWith(t, err, ErrInvalid)

	mark, err := button.Highlight(testContext(t), "background: red", "outline: none")
	do(t, err)
	none, err := p.Locator("#none").Highlight(testContext(t))
	do(t, err)
	equal(t, "at once", pixel(shot(t, p), 50, 50), red)
	do(t, button.Click(testContext(t)))
	equal(t, "clicked", script[bool](t, p, "window.clicked"), true)
	mark.Stop()
	mark.Stop()
	none.Stop()
	equal(t, "nothing is left", script[string](t, p, "delete window.clicked, document.documentElement.outerHTML"), before)
	equal(t, "the picture", pixel(shot(t, p), 50, 50), color.RGBA{255, 255, 255, 255})
	eventually(t, "nobody looks any more", func() bool {
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		return !p.highlights.kept && len(p.highlights.drawn) == 0
	})

	// One that stays does not keep a closed page.
	_, err = button.Highlight(testContext(t))
	do(t, err)
	do(t, p.Close())
	_, err = button.Highlight(testContext(t))
	failsWith(t, err, ErrClosed)
}
