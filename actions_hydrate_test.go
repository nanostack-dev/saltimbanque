package saltimbanque

import (
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// Listens must see every place that an event passes, on pages with odd scripts too.
func TestListens(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	for _, c := range []struct {
		name, html, at string
		want           bool
	}{
		{"itself", `<b id=x></b><script>x.addEventListener('click', Object)</script>`, "", true},
		{"an attribute", `<b id=x onclick="1"></b>`, "", true},
		{"another event", `<b id=x></b><script>x.addEventListener('keydown', Object)</script>`, "", false},
		{"above", `<main id=y><p><b id=x></b></main><script>y.addEventListener('click', Object)</script>`, "", true},
		{"beside", `<main><b id=x></b><i id=y></i></main><script>y.addEventListener('click', Object)</script>`, "", false},
		{"the body and more", `<b id=x></b><script>for (const n of [window, document, document.documentElement, document.body]) n.addEventListener('click', Object)</script>`, "", false},
		{"a slot", `<div id=h><b id=x></b></div><script>h.attachShadow({mode: 'open'}).innerHTML = '<p><slot></slot></p>'; h.shadowRoot.querySelector('p').addEventListener('click', Object)</script>`, "", true},
		{"a shadow root", `<div id=h></div><script>h.attachShadow({mode: 'open'}).innerHTML = '<b></b>'; h.shadowRoot.addEventListener('click', Object)</script>`, "h.shadowRoot.firstChild", true},
		{"around a closed shadow root", `<div id=h></div><script>window.r = h.attachShadow({mode: 'closed'}); r.innerHTML = '<b></b>'; h.addEventListener('click', Object)</script>`, "r.firstChild", true},
		{"a link, which has a host", `<a id=x href="http://a.test/"></a>`, "", false},
		{"removed", `<i id=y><b id=x></b></i><script>window.n = x; y.addEventListener('click', Object); y.remove()</script>`, "n", true},
		{"a form that hides its parent", `<form><p><input name=parentNode></p><b id=x></b></form>`, "", false}, // and it ends
		{"a class Node of the page", `<main id=y><b id=x></b></main><script>class Node {}; var Element = ShadowRoot = undefined; const Reflect = {}; y.addEventListener('click', Object)</script>`, "", true},
		{"a getEventListeners of the page", `<b id=x></b><script>window.getEventListeners = n => { window.asked = n; return { click: [1] } }</script>`, "", false},
		{"a parent that throws", `<b id=x></b><script>Object.defineProperty(Node.prototype, 'parentNode', { get() { throw 1 } })</script>`, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			fresh(t, p, c.html)
			at := c.at
			if at == "" {
				at = "document.getElementById('x')"
			}
			x, err := p.mainFrame().context(testContext(t), mainWorld)
			do(t, err)
			node, err := x.build(testContext(t), at)
			do(t, err)
			for range 2 {
				got, err := p.driver.Listens(testContext(t), node.object, []string{"pointerdown", "click"})
				do(t, err)
				equal(t, "listens", got, c.want)
			}
			equal(t, "the page was asked", script[bool](t, p, "!!window.asked"), false)
		})
	}
}

// Another control in the element has its listener at once. That says nothing about the
// element, whose own listener comes later.
func TestHydrationOfACard(t *testing.T) {
	t.Parallel()
	srv := startServer(t)
	p := openPage(t)
	srv.Handle("/late.js", testserver.Route{Delay: 400 * time.Millisecond, Body: `card.addEventListener('click', () => hits++)`, Header: map[string]string{"Content-Type": "text/javascript"}})
	for _, inner := range []string{`<button style="width: 200px" onclick="1">open</button>`, `<a href="#x" style="display: block" onclick="1">open</a>`} {
		srv.Handle("/card.html", testserver.Route{Body: `<!doctype html><script>window.hits = 0</script><div id=card style="width: 200px">` + inner + `</div><script async src=/late.js></script>`})
		openAt(t, p, srv.Prefix+"/card.html", Until(DOMContentLoaded))
		do(t, p.Locator("#card").Click(testContext(t)))
		equal(t, "clicks on "+inner, script[int](t, p, "hits"), 1)
	}
}

// The first action asks in the world of the page, whose scripts can have any name.
func TestHydrationBesideOddScripts(t *testing.T) {
	t.Parallel()
	srv := startServer(t)
	p := openPage(t)
	for _, odd := range []string{
		`class Node { constructor(v) { this.v = v } }`, `var Element = function() {}; window.ShadowRoot = undefined; const Reflect = {}`,
		`window.getEventListeners = () => { asked++; throw new Error('seen') }`, `Object.getOwnPropertyDescriptor = () => { asked++; throw new Error('seen') }`,
		`delete Element.prototype.assignedSlot`,
	} {
		srv.Handle("/odd.html", testserver.Route{Body: `<!doctype html><script>window.asked = 0; ` + odd + `</script><button id=b>go</button><input id=i>
			<script>window.hits = 0; for (const id of ['b', 'i']) document.getElementById(id).addEventListener('click', () => hits++)</script>`})
		openAt(t, p, srv.Prefix+"/odd.html")
		do(t, p.Locator("#b").Click(testContext(t)))
		equal(t, "clicks with "+odd, script[int](t, p, "hits"), 1)
		equal(t, "calls of "+odd, script[int](t, p, "asked"), 0)
	}
}

func TestSearchInXHTML(t *testing.T) {
	t.Parallel()
	srv := startServer(t)
	p := openPage(t)
	srv.Handle("/x.xhtml", testserver.Route{Header: map[string]string{"Content-Type": "application/xhtml+xml"}, Body: `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>t</title></head><body><input type="submit" value="Sign in"/></body></html>`})
	openAt(t, p, srv.Prefix+"/x.xhtml")
	for _, l := range []*Locator{p.GetByText("Sign in"), p.GetByRole("button", Name("Sign in"))} {
		n, err := l.Count(testContext(t))
		do(t, err)
		equal(t, l.String(), n, 1)
	}
}

// A node that began in an iframe is no instance of the types of the page.
func TestSearchFindsWhatCameFromAnIframe(t *testing.T) {
	t.Parallel()
	srv := startServer(t)
	p := openPage(t, HydrationGrace(0))
	srv.Handle("/inner.html", testserver.Route{Body: `<!doctype html><div id=h></div><script>h.attachShadow({mode: 'open'}).innerHTML = '<button>inside</button>'</script>`})
	srv.Handle("/outer.html", testserver.Route{Body: `<!doctype html><iframe src=/inner.html></iframe>`})
	openAt(t, p, srv.Prefix+"/outer.html")
	do(t, p.FrameLocator("iframe").GetByRole("button", Name("inside")).Click(testContext(t)))
	script[any](t, p, `document.body.append(document.querySelector('iframe').contentDocument.getElementById('h'))`)
	for _, l := range []*Locator{p.GetByText("inside"), p.GetByRole("button", Name("inside"))} {
		n, err := l.Count(testContext(t))
		do(t, err)
		equal(t, l.String(), n, 1)
	}
}
