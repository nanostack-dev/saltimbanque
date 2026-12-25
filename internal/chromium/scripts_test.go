package chromium

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

type scripted interface {
	SetScripts(list []driver.InitScript, done func())
}

// setScripts waits until all processes have the scripts.
func setScripts(t *testing.T, to scripted, list ...driver.InitScript) {
	t.Helper()
	done := make(chan struct{})
	to.SetScripts(slices.Clone(list), func() { close(done) })
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the scripts did not come into force")
	}
}

// frameWorld returns the main world that came last in a frame other than the top one.
func (p *testPage) frameWorld() driver.World {
	p.t.Helper()
	var world driver.World
	eventually(p.t, "the iframe has a world", func() bool {
		p.e.mu.Lock()
		defer p.e.mu.Unlock()
		for _, event := range p.e.events[p.id] {
			if event, ok := event.(driver.WorldCreated); ok && event.World.Kind() == driver.Main && event.Frame != p.top {
				world = event.World
			}
		}
		return world != nil
	})
	return world
}

// Chromium runs the scripts in the order in which they were added, 10 after 9.
func TestScriptsBeforeThePage(t *testing.T) {
	const seen = "<script>window.seen = String(window.ran)</script>"
	address := site(t, map[string]string{"/": seen, "/outer": seen})
	p := watchedPage(t, driver.Watch{}, "--site-per-process")
	c := p.Page.(*Page).context
	var lists [2][]driver.InitScript
	var want []string
	add := func(to scripted, list *[]driver.InitScript, now bool) {
		n := len(want)
		*list = append(*list, driver.InitScript{Number: n, Now: now, Source: fmt.Sprintf("(window.ran = window.ran || []).push(%d)", n)})
		want = append(want, fmt.Sprint(n))
		setScripts(t, to, *list...)
	}
	for i := range 25 {
		if i%3 == 0 {
			add(c, &lists[0], false)
		} else {
			add(p, &lists[1], false)
		}
	}
	if got := p.run("String(window.ran)"); got != `"undefined"` {
		t.Errorf("the open document ran %s", got)
	}
	add(p, &lists[1], true)
	if got := p.run("String(window.ran)"); got != `"25"` {
		t.Errorf("the open document ran %s, want 25", got)
	}
	expect := func(what string, w driver.World) {
		t.Helper()
		var got string
		eventually(t, what+" has run its script", func() bool {
			v, err := w.Call(t.Context(), driver.Call{Source: "window.seen"})
			if err != nil {
				t.Fatal(err)
			}
			got = string(v.JSON)
			return got != ""
		})
		if got != `"`+strings.Join(want, ",")+`"` {
			t.Errorf("%s: ran %s, want %s", what, got, want)
		}
	}
	p.open(address + "/outer")
	expect("page", p.world())

	// An iframe in a process of its own.
	p.run(`new Promise(done => {
		const f = document.createElement('iframe');
		f.src = ` + "`" + strings.Replace(address, "127.0.0.1", "localhost", 1) + "/`" + `;
		f.onload = () => done(1);
		document.body.append(f);
	})`)
	expect("iframe", p.frameWorld())

	// What is taken away does not run any more, in no process.
	setScripts(t, c)
	setScripts(t, p, lists[1][1:]...)
	want = nil
	for _, s := range lists[1][1:] {
		want = append(want, fmt.Sprint(s.Number))
	}
	inner := p.frameWorld()
	if _, err := inner.Call(t.Context(), driver.Call{Source: "void setTimeout(() => location.reload())"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the iframe loads again", func() bool { return p.frameWorld() != inner })
	expect("iframe again", p.frameWorld())
	p.open(address + "/")
	expect("page again", p.world())
}

func TestBinding(t *testing.T) {
	p := watchedPage(t, driver.Watch{})
	script := driver.InitScript{Number: 1, Binding: "tell", Source: "window.tell('script ' + location.href)", Now: true}
	setScripts(t, p, script)
	call := find(t, p.e, p.id, func(b driver.BindingCalled) bool { return b.Text == "script about:blank" })
	if call.Frame != p.top || call.World != p.world() {
		t.Errorf("the call is from %v", call)
	}
	p.open(site(t, map[string]string{"/": "<script>window.tell('page')</script>"}) + "/")
	call = find(t, p.e, p.id, func(b driver.BindingCalled) bool { return b.Text == "page" })
	if call.World != p.world() {
		t.Error("the call is of another document")
	}
}

// A script that is taken away before the browser has named it does not stay.
func TestScriptThatIsTakenAwayAtOnce(t *testing.T) {
	p := watchedPage(t, driver.Watch{})
	for i := range 20 {
		p.SetScripts([]driver.InitScript{{Number: i, Source: "window.ran = true"}}, nil)
	}
	setScripts(t, p)
	p.open(site(t, map[string]string{"/": ""}) + "/")
	if got := p.run("String(window.ran)"); got != `"undefined"` {
		t.Errorf("a script of an old list ran: %s", got)
	}
}

// SetScripts sends its commands before it returns, so a navigation that follows does not
// overtake them, however busy the dispatcher is.
func TestScriptIsGoneBeforeTheNextNavigation(t *testing.T) {
	p := watchedPage(t, driver.Watch{})
	saw := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/saw" {
			saw <- r.URL.RawQuery
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<link rel=icon href=data:,><script>fetch('/saw?' + typeof window.ran)</script>")
	}))
	t.Cleanup(server.Close)
	page := p.Page.(*Page)
	setScripts(t, page.context, driver.InitScript{Number: 1, Source: "window.ran = true"})

	busy := make(chan struct{})
	defer close(busy)
	page.browser.conn.Post(func() { <-busy })
	page.context.SetScripts(nil, nil)
	page.top.cdp.Send("Page.navigate", params{"url": server.URL}, nil)
	select {
	case got := <-saw:
		if got != "undefined" {
			t.Errorf("the script ran: %s", got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the page did not open")
	}
}
