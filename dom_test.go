package saltimbanque

import (
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// <input name=parentNode> hides form.parentNode, and a script that climbs with it goes round
// for ever.
func TestFieldsWithNamesOfTheDOM(t *testing.T) {
	p := openPage(t, Timeouts(3*time.Second, 3*time.Second))
	content(t, p, `<form onsubmit="return false"><input name=parentNode aria-label=field><button onclick="n++" onmouseenter="over++">save</button></form><script>window.n = window.over = 0</script>`)
	do(t, p.Locator("button").Hover(within(t, 5*time.Second)))
	do(t, p.Locator("button").Click(testContext(t)))
	do(t, p.GetByRole("button", Name("save")).Click(testContext(t)))
	do(t, p.GetByLabel("field").Fill(testContext(t), "x"))
	do(t, p.Locator("form").Click(testContext(t), At(1, 1)))
	do(t, p.Locator("button").DragTo(testContext(t), p.Locator("input")))
	equal(t, "clicks", script[int](t, p, "n"), 2)
}

// A component that was made in an iframe is no instance of the classes of the page.
func TestElementsFromAnIframe(t *testing.T) {
	srv := startServer(t)
	srv.Handle("/inner.html", testserver.Route{Body: `<div id=host></div><script>
		const root = host.attachShadow({ mode: 'open' });
		root.innerHTML = '<button onclick="top.n++">save</button><div id=editor contenteditable>old</div>';</script>`})
	srv.Handle("/outer.html", testserver.Route{Body: `<iframe src="/inner.html"></iframe><script>window.n = 0</script>`})
	p := openPage(t, Timeouts(3*time.Second, 3*time.Second))
	openAt(t, p, srv.Prefix+"/outer.html")
	// Our own world knows the elements already, and nothing collects what it knows.
	do(t, p.frames()[1].eval(testContext(t), utilityWorld, "globalThis.known = [host, host.shadowRoot, ...host.shadowRoot.children], 0", nil))
	script[any](t, p, "() => { const f = document.querySelector('iframe'); document.body.append(f.contentDocument.getElementById('host')); }")
	do(t, p.Locator("button").Click(testContext(t)))
	equal(t, "clicks", script[int](t, p, "n"), 1)
	do(t, p.Locator("#editor").Fill(testContext(t), "new"))
	do(t, Expect(p.Locator("#editor")).ToHaveText(testContext(t), "new"))
	text, err := p.Locator("#editor").InnerText(testContext(t))
	do(t, err)
	equal(t, "text", text, "new")
}

// A preview of a mail is often in a sandbox without scripts. Our own timers never fire there.
func TestSandboxWithoutScripts(t *testing.T) {
	p := openPage(t, Timeouts(3*time.Second, 3*time.Second))
	for _, sandbox := range []string{"", "allow-same-origin"} {
		fresh(t, p, `<div style="height:3000px"></div><iframe sandbox="`+sandbox+`" srcdoc="<input id=a><input id=b><input id=c type=checkbox><div id=late style='animation:x 1s;visibility:hidden;animation-fill-mode:forwards'>late</div><style>@keyframes x { to { visibility: visible } }</style>"></iframe>`)
		in := p.FrameLocator("iframe")
		do(t, in.Locator("#a").Fill(testContext(t), "x"))
		do(t, in.Locator("#b").Press(testContext(t), "y"))
		do(t, in.Locator("#b").PressSequentially(testContext(t), "z", Secret()))
		do(t, in.Locator("#c").Check(testContext(t)))
		do(t, in.Locator("#late").Click(testContext(t)))
		do(t, Expect(in.Locator("#a")).ToHaveValue(testContext(t), "x"))
		do(t, Expect(in.Locator("#b")).ToHaveValue(testContext(t), "yz"))
		do(t, Expect(in.Locator("#c")).ToBeChecked(testContext(t)))
	}
}
