package injected

import (
	"encoding/json"
	"fmt"
	"testing"
)

// search.js spares Playwright's script the elements that cannot match. In random pages, both
// must find the same elements in the same order, or fail with the same message.
func TestSearchFindsTheSame(t *testing.T) {
	const rounds = 12
	for seed := range 4 {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			p := open(t, `<!doctype html><title>x</title><body>`)
			compare := fmt.Sprintf("(() => { const module = {};\n%s\nreturn (%s)(module.exports.InjectedScript(), %s, %s, %d, %d) })()",
				playwright, expression(readFile(t, "testdata/search_test.js")), options(Options{Browser: "chromium", TestIDAttribute: "data-testid"}), expression(search), seed, rounds)
			var res remote
			p.send("Runtime.evaluate", dict{"expression": compare, "contextId": p.context, "returnByValue": true}, &res)
			var text string
			check(t, json.Unmarshal(p.finish("compare", res), &text))
			var got struct {
				Differences []struct {
					Selector, Page string
					Want, Got      []string
				}
				Found, Searches int
			}
			check(t, json.Unmarshal([]byte(text), &got))
			t.Logf("%d of %d searches found something", got.Found, got.Searches)
			if got.Found < got.Searches/10 {
				t.Error("too few searches found something: this proves little")
			}
			for _, d := range got.Differences {
				t.Errorf("%s:\nPlaywright %q\ngot        %q\nin %s", d.Selector, d.Want, d.Got, d.Page)
			}
		})
	}
}

// Pages that broke a filter, or could: each builds itself and names its selectors.
func TestSearchInOddPages(t *testing.T) {
	const compare = `(InjectedScript, options, faster, setup, selectors) => {
  const plain = new InjectedScript(globalThis, options), fast = new InjectedScript(globalThis, options);
  faster(fast);
  setup();
  const run = (injected, s) => { try { return injected.querySelectorAll(injected.parseSelector(s), document); } catch (e) { return [String(e.message)]; } };
  const show = list => list.map(e => e.outerHTML ? e.outerHTML.slice(0, 90) : String(e));
  const out = [];
  for (const s of selectors) {
    const want = run(plain, s), got = run(fast, s);
    if (want.length !== got.length || want.some((e, i) => e !== got[i])) out.push(s + '  PLAYWRIGHT ' + JSON.stringify(show(want)) + '  GOT ' + JSON.stringify(show(got)));
  }
  return out.join('\n');
}`
	names := `[...['foo','bar','foo bar','x'].flatMap(n => [...['button','link','heading','listitem','cell','textbox','row','option','img'].map(r => 'internal:role=' + r + '[name="' + n + '"i]'), 'internal:text="' + n + '"i', 'internal:text="' + n + '"s', 'text=' + n, 'text="' + n + '"', 'internal:label="' + n + '"i']), 'role=button', 'role=link', 'role=heading', 'role=img', 'role=row', 'role=cell', 'role=textbox']`
	for name, c := range map[string]struct{ setup, selectors string }{
		"text beside the body":         {`document.body.innerHTML = 'o bar'; document.documentElement.prepend('fo')`, names},
		"text after the body":          {`document.body.innerHTML = '<p>fo</p>'; document.documentElement.append('o')`, names},
		"head elements that are shown": {`document.head.innerHTML = '<title>foo</title><button>foo</button>'; document.body.innerHTML = '<button>foo</button>'`, names},
		"image named head":             {`document.body.innerHTML = '<form name=head>foo<button>foo</button></form>bar'`, names},
		"other name spaces":            {`document.body.innerHTML = '<svg><a href=#>foo<text>bar</text></a><a href=#><title>foo</title></a><title>bar</title></svg><math><mi>foo</mi><mtext><button>foo</button></mtext></math>'; for (const n of ['BUTTON','Button','A','H1']) for (const ns of ['http://www.w3.org/1999/xhtml', 'http://www.w3.org/2000/svg', null]) { const e = document.createElementNS(ns, n); e.setAttribute('href','#'); e.append('foo'); document.body.append(e); }`, names},
		"no head no body":              {`document.documentElement.innerHTML = ''; document.documentElement.replaceChildren(Object.assign(document.createElement('button'), { textContent: 'foo' }))`, names},
		"no root":                      {`document.documentElement.remove()`, names},
		"role in a name space":         {`const d = document.createElement('div'); d.setAttributeNS('urn:x', 'p:role', 'button'); d.setAttributeNS('urn:x', 'role', 'button'); d.textContent = 'foo'; document.body.append(d)`, names},
		"nodes of an xml document":     {`const x = new DOMParser().parseFromString('<html xmlns="http://www.w3.org/1999/xhtml"><button>fo<![CDATA[x]]>o</button><a href="#">fo<![CDATA[x]]>o</a><p>fo<?pi bar?>o</p></html>', 'application/xhtml+xml'); document.body.append(...x.documentElement.children)`, names},
		"split surrogates":             {`document.body.innerHTML = '<p></p><button></button>'; for (const e of document.body.children) { e.append('\ud801', '\udc00foo') }`, `['internal:text="\ud801\udc28foo"i', 'internal:role=button[name="\ud801\udc28foo"i]', 'internal:role=button[name="\ud801\udc00foo"s]']`},
		"casing": {`document.body.innerHTML = 'ß ŉ ǰ ΐ և ẞ ﬁ İ ı ſ K Å ᾳ ᾼ Σ ς'.split(' ').map(c => '<button>a' + c + 'b</button><p>a' + c + 'b</p><a href=#>a' + c + '</a>').join('')`,
			`'ß ŉ ǰ ΐ և ẞ ﬁ İ ı ſ K Å ᾳ ᾼ SS ss i I i̇ s fi FI k å Σ ς σ ʼn αι ΑΙ'.split(' ').flatMap(c => ['internal:role=button[name="a' + c + 'b"i]', 'internal:role=link[name="' + c + '"i]', 'role=button[name="a' + c + 'b" i]', 'role=button[name="a' + c + 'b"i]', 'internal:text="a' + c + '"i', 'internal:text="a' + c + 'b"s', 'text=' + c])`},
		"white space": {`document.body.innerHTML = ['\u00a0','\ufeff','\u2028','\u3000','\u180e','\u200b','\u200c','\u2060','\u00ad','\t','&#13;','\u0085'].map(c => '<button>foo' + c + 'bar</button><p>foo' + c + 'bar</p><p><i>foo</i>' + c + '<i>bar</i></p>').join('')`,
			`['foobar','foo bar','foo\u00a0bar','foo\u200bbar','foo\u200cbar','foo\ufeffbar','foo\u0085bar'].flatMap(n => ['internal:role=button[name="' + n + '"i]', 'internal:role=button[name="' + n + '"s]', 'role=button[name="' + n + '"]', 'internal:text="' + n + '"i', 'internal:text="' + n + '"s', 'text=' + n, 'text="' + n + '"'])`},
		"two names":             {`document.body.innerHTML = '<button>foo</button><button>bar</button><div role=button>foo</div>'`, `['role=button[name="foo"][name=bar]', 'role=button[name=bar][name="foo"]', 'internal:role=button[name="foo"i][description="x"]', 'role=button[name=foo]', 'role=button[name="foo"][checked]', 'role=button[level=1][name="foo"]', 'role=heading[name="foo"][level=x]', 'role=constructor', 'role=valueOf', 'role=button[name="foo"][pressed=mixed]', 'role=button[name="foo"', 'role=button[]', 'role=BUTTON[name="foo"]', 'role= button[name="foo"]', 'role=button [name="foo"]', 'internal:role=button[name="foo"i][include-hidden]']`},
		"labels":                {`document.body.innerHTML = '<label for=a>foo</label><label for=a><button id=a>x</button>bar</label><label>foo<x-f></x-f><button>q</button><input></label><label for=o>foo</label><output id=o>1</output><label for=h>foo</label><input type=hidden id=h><label for=d>foo</label><button id=d>1</button><button id=d>2</button>'; const h = document.createElement('div'); document.body.append(h); h.attachShadow({mode:'open'}).innerHTML = '<label for=s>foo</label><slot></slot><button id=s>x</button>'; h.innerHTML = '<label>bar<button>y</button></label>'`, names},
		"owned and slots":       {`document.body.innerHTML = '<div id=h>foo<b>bar</b><button slot=x>foo</button><button>bar</button></div><button aria-owns="z z2">x</button><i id=z>foo</i><i id=z2>bar</i>'; document.getElementById('h').attachShadow({mode:'open'}).innerHTML = '<button><slot name=x></slot></button><button><slot></slot></button><button>x<slot name=q>foo</slot></button>foo'`, names},
		"set by script":         {`document.body.innerHTML = '<button id=a>q</button><h2 id=b>q</h2><i id=c>foo</i>'; document.getElementById('a').ariaLabelledByElements = [document.getElementById('c')]; document.getElementById('b').ariaLabelledByElements = [document.getElementById('c')]; const d = document.getElementById('a').cloneNode(true); document.body.append(d); d.ariaLabel = 'bar'`, names},
		"content by style":      {`document.body.innerHTML = '<style>.q{quotes:"foo" "bar"} .q::before{content:open-quote} .c::before{counter-increment:n;content:counter(n)} .a::after{content:attr(data-x)} li::marker{content:"foo"} .f::first-letter{color:red} .u{text-transform:uppercase}</style><button class=q>x</button><button class=c>x</button><button class=a data-x=foo>x</button><ul><li>x</ul><button class=f>foo</button><button class=u>foo</button>'`, names},
		"buttons with children": {`const i = document.createElement('input'); i.type = 'submit'; i.value = 'fo'; i.append('foo', document.createElement('b')); document.body.append(i, 'o'); const j = document.createElement('input'); j.append('foo'); document.body.append(j); const s = document.createElement('style'); s.innerHTML = 'x'; const p = document.createElement('p'); p.append('foo'); s.append(p); document.body.append(s)`, names},
	} {
		t.Run(name, func(t *testing.T) {
			p := open(t, `<!doctype html><title>x</title><body>`)
			js := fmt.Sprintf("(() => { const module = {};\n%s\nreturn (%s)(module.exports.InjectedScript(), %s, %s, () => { %s }, %s) })()",
				playwright, compare, options(Options{Browser: "chromium", TestIDAttribute: "data-testid"}), expression(search), c.setup, c.selectors)
			var res remote
			p.send("Runtime.evaluate", dict{"expression": js, "contextId": p.context, "returnByValue": true}, &res)
			var text string
			check(t, json.Unmarshal(p.finish("compare", res), &text))
			if text != "" {
				t.Errorf("%.2500s", text)
			}
		})
	}
}
