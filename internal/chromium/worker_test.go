package chromium

import (
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// A service worker that the browser stops and starts again stays the same worker, and gets a
// new world.
func TestServiceWorkerStartsAgain(t *testing.T) {
	b, e := open(t)
	c, err := b.NewContext(t.Context(), driver.Settings{Size: driver.Size{Width: 800, Height: 600}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.NewPage(t.Context(), driver.NewPage{})
	if err != nil {
		t.Fatal(err)
	}
	find[driver.PageReady](t, e, id, nil)
	opened := find[driver.PageOpened](t, e, id, nil)
	p := &testPage{opened.Page, t, e, id, opened.Frame}
	address := site(t, map[string]string{"/page": "x", "/sw.js": "console.log('old'); self.n = 1; onmessage = () => console.log('new', self)"})
	p.open(address + "/page")
	p.run("navigator.serviceWorker.register('/sw.js').then(() => navigator.serviceWorker.ready).then(() => 0)")
	done := make(chan struct{})
	c.SetWatch(driver.Watch{Workers: true, Console: true}, func() { close(done) })
	<-done
	started := find[driver.WorkerStarted](t, e, "", nil)
	if started.Context != c.ID() || started.URL != address+"/sw.js" || !started.Earlier {
		t.Errorf("%+v", started)
	}
	ready := func(but driver.World) driver.World {
		return find(t, e, "", func(r driver.WorkerReady) bool { return r.World != nil && r.World != but }).World
	}
	first := ready(nil)
	value := func(w driver.World, js string) string {
		t.Helper()
		v, err := w.Call(t.Context(), driver.Call{Source: js})
		if err != nil {
			t.Fatal(err)
		}
		return string(v.JSON)
	}
	if got := value(first, "self.n++"); got != "1" {
		t.Error(got)
	}
	p.run("navigator.serviceWorker.ready.then(r => { r.active.postMessage(1); return 0 })")
	message := find[driver.Console](t, e, "", nil) // not the old one
	if message.Text != "new ServiceWorkerGlobalScope" || message.Worker != started.Worker || len(message.Args) != 2 {
		t.Errorf("%+v", message)
	}

	page := b.pages[id].top.cdp
	for _, method := range []string{"ServiceWorker.enable", "ServiceWorker.stopAllWorkers"} {
		if err := page.Call(t.Context(), method, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	find(t, e, "", func(r driver.WorkerReady) bool { return r.World == nil })
	if _, err := first.Call(t.Context(), driver.Call{Source: "1"}); err == nil {
		t.Error("the old world answers")
	}
	message.Release() // of a world that is gone
	if err := page.Call(t.Context(), "ServiceWorker.startWorker", params{"scopeURL": address + "/"}, nil); err != nil {
		t.Fatal(err)
	}
	second := ready(first)
	if got := value(second, "self.n"); got != "1" {
		t.Error(got)
	}
}

// The objects of the console go in batches, but never while somebody reads one of them.
func TestConsoleHandles(t *testing.T) {
	b, e := open(t)
	id := newTestPage(t, b, e)
	page := find[driver.PageOpened](t, e, id, nil).Page
	world := e.mainWorld(t, id)
	page.SetWatch(driver.Watch{Console: true}, nil)
	write := func(js string) {
		t.Helper()
		if _, err := world.Call(t.Context(), driver.Call{Source: js}); err != nil {
			t.Fatal(err)
		}
	}
	messages := func(prefix string, n int) (list []driver.Console) {
		eventually(t, "the messages come", func() bool {
			e.mu.Lock()
			defer e.mu.Unlock()
			list = nil
			for _, event := range e.events[id] {
				if m, ok := event.(driver.Console); ok && strings.HasPrefix(m.Text, prefix) {
					list = append(list, m)
				}
			}
			return len(list) == n
		})
		return list
	}
	alive := func(m driver.Console) bool {
		_, err := m.World.Call(t.Context(), driver.Call{Source: "function() { return 1 }", Function: true, This: m.Args[1].Object})
		return err == nil
	}
	write("for (let i = 0; i < 150; i++) console.log('first', { i })")
	first := messages("first", 150)
	for _, m := range first[1:] {
		m.Release()
	}
	if !alive(first[0]) || alive(first[1]) || !alive(first[140]) {
		t.Error("the wrong objects are gone while one is read")
	}
	first[0].Release()
	write("for (let i = 0; i < 150; i++) console.log('second', { i })")
	second := messages("second", 150)
	for _, m := range second[:50] {
		m.Release()
	}
	if alive(first[0]) || !alive(second[50]) {
		t.Error("the wrong objects are gone after the second batch")
	}
	for _, m := range second[50:] {
		m.Release()
	}
	if alive(second[50]) || alive(second[149]) {
		t.Error("the objects of all messages stay")
	}
	write("console.log('plain', 1)")
	if messages("plain", 1)[0].Release != nil {
		t.Error("a message without an object has something to release")
	}
}
