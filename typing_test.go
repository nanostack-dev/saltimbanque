package saltimbanque

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// The document leaves by itself just before a text or a key.
func TestDocumentLeavesBeforeTheText(t *testing.T) {
	inEachPlace(t, func(t *testing.T, srv *testserver.Server, site string) {
		srv.Handle("/first.html", testserver.Route{Body: toldPage + `<input id=a>`})
		for _, c := range []struct {
			name, next string
			act        func(*Locator) error
			reason     string
		}{
			{"fill", `<input id=a oninput="tell('typed')">`, func(l *Locator) error { return l.Fill(testContext(t), "x") }, ""},
			{"press", `<input id=a>`, func(l *Locator) error { return l.Press(testContext(t), "x") }, "another document came while the text was on its way"},
			{"type", `<input id=a>`, func(l *Locator) error { return l.PressSequentially(testContext(t), "x") }, "another document came while the text was on its way"},
			{"fill beside another field", `<input id=o><input id=a><script>o.focus()</script>`, func(l *Locator) error { return l.Fill(testContext(t), "x") }, "another document came while the text was on its way"},
		} {
			srv.Handle("/next.html", testserver.Route{Body: toldPage + c.next})
			p, in, frame := framedAt(t, srv, site, "/first.html")
			p.hooks.beforeInput = func() {
				p.hooks.beforeInput = nil
				replaceDocument(t, frame())
			}
			err := c.act(in.Locator("#a"))
			if c.reason != "" {
				failsWith(t, err, ErrNotApplied, c.reason)
				continue
			}
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			do(t, Expect(in.Locator("#a")).ToHaveValue(testContext(t), "x"))
		}
	})
}

// A form that saves when the focus leaves a field can lock the next one for that time. A date
// field locks itself when it gets the focus, and takes the keys all the same.
func TestTypingWaitsForALockedField(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	const page = `<input id=a><input id=b><script>window.keys = '';
		window.lock = () => { b.readOnly = true; setTimeout(() => { b.readOnly = false }, 150) }</script>`
	focusA := func() { do(t, p.Locator("#a").Focus(testContext(t))) }
	b := p.Locator("#b")
	for _, c := range []struct {
		name, js, want string
		before         func()
		quick          bool
	}{
		{"when the other field is left", `a.onblur = lock`, "xyz", focusA, false},
		{"in a microtask after that", `a.onblur = () => Promise.resolve().then(lock)`, "xyz", focusA, false},
		{"by the field itself", `b.onfocus = () => { b.readOnly = true }; b.onkeydown = e => { keys += e.key }`, "", focusA, true},
		{"by the field itself, and nothing had the focus", `b.onfocus = () => Promise.resolve().then(() => { b.readOnly = true }); b.onkeydown = e => { keys += e.key }`, "", func() {}, true},
		{"by a step before", `a.onblur = lock`, "xyz", func() { focusA(); do(t, b.Focus(testContext(t))) }, false},
		{"by a click before", `a.onblur = lock`, "xyz", func() { focusA(); do(t, b.Click(testContext(t))) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			for name, act := range map[string]func() error{
				"type": func() error { return b.PressSequentially(testContext(t), "xyz") },
				"press": func() error {
					for _, key := range []string{"x", "y", "z"} {
						if err := b.Press(testContext(t), key); err != nil {
							return err
						}
					}
					return nil
				},
			} {
				const limit = 800 * time.Millisecond
				took := time.Hour
				for tries := 0; tries == 0 || c.quick && tries < 5 && took > limit; tries++ {
					fresh(t, p, page+`<script>`+c.js+`</script>`)
					c.before()
					took = min(took, quickest(time.Hour, func() { do(t, act()) }))
				}
				if c.quick && took > limit {
					t.Errorf("%s waited %v for nothing", name, took)
				}
				want := c.want + "|"
				if c.want == "" {
					want = "|xyz"
				}
				equal(t, name, script[string](t, p, "b.value + '|' + keys"), want)
			}
		})
	}
	t.Run("keys that type nothing do not wait", func(t *testing.T) {
		fresh(t, p, `<input id=b readonly>`)
		const limit = 800 * time.Millisecond
		if took := quickest(limit, func() {
			do(t, b.Press(testContext(t), "ArrowDown"))
			do(t, b.Press(testContext(t), "Enter"))
		}); took > limit {
			t.Errorf("waited %v", took)
		}
	})
}

// Two fields change their names again and again, as rows that a list uses for other data.
func TestFillFollowsTheName(t *testing.T) {
	p := openPage(t)
	const swap = "() => { for (const l of labels) l.textContent = l.textContent === 'Name' ? 'City' : 'Name' }"
	const fields = 40
	wrong := 0
	for i := range fields {
		p.hooks.beforeText = nil
		fresh(t, p, `<label for=a>Name</label><input id=a><label for=b>City</label><input id=b><script>
			window.got = [];
			const labels = document.querySelectorAll('label');
			for (const e of [a, b])
				e.addEventListener('beforeinput', () => got.push(e.labels[0].textContent));
			if (`+fmt.Sprint(i > 0)+`) setInterval(`+swap+`, 31)</script>`)
		if i == 0 {
			p.hooks.beforeText = func() {
				p.hooks.beforeText = nil
				script[any](t, p, swap)
			}
		}
		do(t, p.GetByLabel("Name").Fill(testContext(t), fmt.Sprint(i)))
		if got := script[string](t, p, "got.join()"); got != "Name" {
			t.Logf("the text went to %q", got)
			wrong++
		}
	}
	equal(t, "wrong fields", wrong, 0)
	// The focus itself can take the name away.
	for _, js := range []string{"b.placeholder = ''", "Promise.resolve().then(() => { b.placeholder = '' })", "setTimeout(() => { b.placeholder = '' })"} {
		fresh(t, p, `<input id=b placeholder=Search><script>b.onfocus = () => { `+js+` }</script>`)
		do(t, p.GetByPlaceholder("Search").Fill(testContext(t), "x"))
		equal(t, js, script[string](t, p, "b.value"), "x")
	}
}

// A key can send a form. What comes next, such as Goto or Close, must not cancel that.
func TestKeyboardWaitsForTheNavigation(t *testing.T) {
	srv := startServer(t)
	srv.Handle("/form.html", testserver.Route{Body: `<form action=/sent.html><input name=q></form>`})
	srv.Handle("/sent.html", testserver.Route{Body: `sent`, Delay: 300 * time.Millisecond})
	p := openPage(t)
	for name, act := range map[string]func() error{
		"press": func() error { return p.Keyboard().Press(testContext(t), "Enter") },
		"type":  func() error { return p.Keyboard().Type(testContext(t), "a\n") },
		"down":  func() error { return p.Keyboard().Down(testContext(t), "Enter") },
	} {
		openAt(t, p, srv.Prefix+"/form.html")
		do(t, p.Locator("input").Focus(testContext(t)))
		do(t, act())
		if !strings.Contains(p.URL(), "/sent.html") {
			t.Errorf("%s: the page is still at %s", name, p.URL())
		}
	}
	srv.Handle("/sent.html", testserver.Route{Body: `sent`, Delay: 5 * time.Second})
	openAt(t, p, srv.Prefix+"/form.html")
	do(t, p.Locator("input").Focus(testContext(t)))
	failsWith(t, p.Keyboard().Press(within(t, 500*time.Millisecond), "Enter"), ErrNavigation, "the action started a navigation and the server does not answer")
}
