package chromium

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// engine stands for what is above the seam. It keeps what the driver says.
type engine struct {
	mu      sync.Mutex
	events  map[driver.PageID][]driver.Event
	changed chan struct{}
	discard bool // the pages that open from now on
}

func (e *engine) receive(id driver.PageID, events ...driver.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, event := range events {
		e.events[id] = append(e.events[id], event)
		if opened, ok := event.(driver.PageOpened); ok && e.discard {
			opened.Page.Discard()
		}
	}
	close(e.changed)
	e.changed = make(chan struct{})
}

// find waits for an event of a page. A nil match takes the first one of its type.
func find[T driver.Event](t *testing.T, e *engine, id driver.PageID, match func(T) bool) T {
	t.Helper()
	limit := time.After(time.Minute) // a body of 40 MB takes long on a busy machine
	for {
		e.mu.Lock()
		for _, event := range e.events[id] {
			if event, ok := event.(T); ok && (match == nil || match(event)) {
				e.mu.Unlock()
				return event
			}
		}
		changed := e.changed
		e.mu.Unlock()
		select {
		case <-changed:
		case <-limit:
			t.Fatalf("no %T", *new(T))
		}
	}
}

func open(t *testing.T, args ...string) (*Browser, *engine) {
	t.Helper()
	return openWithout(t, nil, args...)
}

// openWithout starts a browser without some of our switches.
func openWithout(t *testing.T, drop []string, args ...string) (*Browser, *engine) {
	t.Helper()
	path, err := Kind{}.Find(false, "")
	switch {
	case runtime.GOOS == "windows":
		t.Skip("this test starts the browser in the way of unix")
	case err != nil && os.Getenv("CI") != "":
		t.Fatal(err)
	case err != nil:
		t.Skip(err)
	}
	theirs, commands := pipe(t)
	messages, ours := pipe(t)
	cmd := exec.Command(path, commandLine(t, driver.LaunchOptions{Profile: t.TempDir(), Drop: drop, Args: args})...)
	cmd.ExtraFiles = []*os.File{theirs, ours}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_, _ = theirs.Close(), ours.Close()
	e := &engine{events: map[driver.PageID][]driver.Event{}, changed: make(chan struct{})}
	b, err := Kind{}.Open(t.Context(), driver.Connection{Messages: messages, Commands: commands, Sink: e.receive})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		b.Close()
		find[driver.BrowserGone](t, e, "", nil)
		_ = cmd.Wait()
	})
	return b.(*Browser), e
}

func pipe(t *testing.T) (r, w *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	return r, w
}

func newTestPage(t *testing.T, b *Browser, e *engine) driver.PageID {
	t.Helper()
	c, err := b.NewContext(t.Context(), driver.Settings{Size: driver.Size{Width: 800, Height: 600}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.NewPage(t.Context(), driver.NewPage{})
	if err != nil {
		t.Fatal(err)
	}
	if ready := find[driver.PageReady](t, e, id, nil); ready.Err != nil {
		t.Fatal(ready.Err)
	}
	return id
}

// mainWorld returns the world of the page in its first document.
func (e *engine) mainWorld(t *testing.T, id driver.PageID) driver.World {
	t.Helper()
	return find(t, e, id, func(c driver.WorldCreated) bool { return c.World.Kind() == driver.Main }).World
}

func (b *Browser) count(t *testing.T, method string) int {
	t.Helper()
	var res struct {
		Contexts []string     `json:"browserContextIds"`
		Targets  []targetInfo `json:"targetInfos"`
	}
	if err := b.root.Call(t.Context(), method, nil, &res); err != nil {
		t.Fatal(err)
	}
	n := len(res.Contexts)
	for _, i := range res.Targets {
		if i.Type == "page" {
			n++
		}
	}
	return n
}

// eventually asks the browser, which has no event for this.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

// A context or page whose creation was given up does not stay in the browser.
func TestPermissionsAreKnown(t *testing.T) {
	if known := slices.Sorted(maps.Keys(permissions)); !slices.Equal(known, driver.Permissions) {
		t.Errorf("driver.Permissions has other names than %q", known)
	}
}

func TestGivenUpCreation(t *testing.T) {
	b, _ := open(t)
	var group sync.WaitGroup
	for worker := range 4 {
		group.Go(func() {
			for i := range 25 {
				ctx, cancel := context.WithTimeout(t.Context(), time.Duration(100*i+25*worker)*time.Microsecond)
				if c, err := b.NewContext(ctx, driver.Settings{}); err == nil {
					_ = c.Close(t.Context())
				}
				cancel()
			}
		})
	}
	group.Wait()
	eventually(t, "no context is left", func() bool { return b.count(t, "Target.getBrowserContexts") == 0 })

	c, err := b.NewContext(t.Context(), driver.Settings{Size: driver.Size{Width: 800, Height: 600}})
	if err != nil {
		t.Fatal(err)
	}
	given := 0
	for i := range 60 {
		ctx, cancel := context.WithTimeout(t.Context(), time.Duration(i)*300*time.Microsecond)
		if _, err := c.NewPage(ctx, driver.NewPage{}); err == nil {
			given++
		}
		cancel()
	}
	eventually(t, "only the pages that somebody got are left", func() bool { return b.count(t, "Target.getTargets") == given })
}

// A page that is refused while it opens goes away, and the page that opened it goes on.
func TestDiscardedPages(t *testing.T) {
	b, e := open(t)
	s := httptest.NewServer(http.NotFoundHandler())
	defer s.Close()
	id := newTestPage(t, b, e)
	e.mu.Lock()
	e.discard = true
	e.mu.Unlock()
	v, err := e.mainWorld(t, id).Call(t.Context(), driver.Call{
		Source: "for (let i = 0; i < 10; i++) window.open('" + s.URL + "', '_blank', i % 2 ? 'noopener' : ''); 'done'",
	})
	if err != nil || string(v.JSON) != `"done"` {
		t.Fatal(string(v.JSON), err)
	}
	opened := func() (n int) {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, events := range e.events {
			for _, event := range events {
				if o, ok := event.(driver.PageOpened); ok && o.Opener == id {
					n++
				}
			}
		}
		return n
	}
	eventually(t, "all have opened", func() bool { return opened() == 10 })
	eventually(t, "all are closed", func() bool { return b.count(t, "Target.getTargets") == 1 })
}

// Whoever sees a call end because we have ended it looks for the next document. So the
// engine must know by then that the old one is gone.
func TestWorldEndedComesFirst(t *testing.T) {
	w := &World{ended: make(chan struct{})}
	told := false
	b := &Browser{options: driver.Connection{Sink: func(_ driver.PageID, events ...driver.Event) {
		told = len(events) == 1 && w.alive()
	}}}
	p := newPage(&Context{browser: b}, nil, "1")
	w.frame = p.main
	p.main.worlds[driver.Main] = w
	p.change(func() { p.endWorld(w) })
	if !told || w.alive() {
		t.Errorf("told while the world was there: %t, ended after it: %t", told, !w.alive())
	}
}

// The renderer can end at any moment of a drag. The move must return then, long before the
// end of its context.
func TestCrashDuringDrag(t *testing.T) {
	b, e := open(t)
	const setUp = `document.body.style.margin = 0;
		document.body.innerHTML = '<p draggable=true style="margin:0;width:200px;height:200px">drag</p>';
		document.querySelector('p').ondragstart = e => e.dataTransfer.setData('text/plain', 'x')`
	ends := map[string]int{}
	for i := range 40 {
		id := newTestPage(t, b, e)
		page := find[driver.PageOpened](t, e, id, nil).Page
		if _, err := e.mainWorld(t, id).Call(t.Context(), driver.Call{Source: setUp}); err != nil {
			t.Fatal(err)
		}
		at := driver.InputEvent{Kind: driver.MouseMove, At: driver.Point{X: 50, Y: 50}}
		down := driver.InputEvent{Kind: driver.MouseDown, At: at.At, Button: driver.Left, Buttons: driver.Left, Clicks: 1}
		if err := page.Dispatch(t.Context(), "", at, down); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		var group sync.WaitGroup
		group.Go(func() {
			time.Sleep(time.Duration(i) * 500 * time.Microsecond)
			page.(*Page).top.cdp.Send("Page.crash", nil, nil)
		})
		var err error
		for x := 60.0; err == nil; x++ {
			err = page.Dispatch(ctx, "", driver.InputEvent{Kind: driver.MouseMove, At: driver.Point{X: x, Y: 60}, Buttons: driver.Left})
		}
		group.Wait()
		cancel()
		ends[err.Error()]++
		if !errors.Is(err, driver.ErrCrashed) {
			t.Errorf("round %d: %v", i, err)
		}
		if err := page.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}
	t.Log(ends)
}

// A browser with the feature IgnoreDuplicateNavs, which ours has not, follows a link only once
// when it is clicked twice, and has no event for the second time.
func TestIgnoredRepeat(t *testing.T) {
	answer := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-answer
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close) // after the browser, which can hold a request
	b, e := openWithout(t, []string{"--disable-features"})
	id := newTestPage(t, b, e)
	_, err := e.mainWorld(t, id).Call(t.Context(), driver.Call{Function: true, Source: `function(url) {
		const a = Object.assign(document.createElement('a'), { href: url });
		for (const at of [0, 200, 400])
			setTimeout(() => a.click(), at);
	}`, Args: []driver.Value{{JSON: []byte(`"` + server.URL + `/slow"`)}}})
	if err != nil {
		t.Fatal(err)
	}
	for seen := 0; seen < 3; {
		e.mu.Lock()
		seen = 0
		for _, event := range e.events[id] {
			if _, ok := event.(driver.NavigationRequested); ok {
				seen++
			}
		}
		changed := e.changed
		e.mu.Unlock()
		if seen < 3 {
			<-changed
		}
	}
	close(answer) // the page answers nothing before
	if why := find[driver.NavigationDropped](t, e, id, nil).Why; why != repeated {
		t.Errorf("the reason is %q", why)
	}
}

// Google Chrome attaches its own window, of the type browser_ui, before the page. It took the
// place of the hidden page, whose requests then went to the server.
func TestAWindowIsNotTheHiddenPage(t *testing.T) {
	b, e := open(t)
	created, err := b.NewContext(t.Context(), driver.Settings{})
	if err != nil {
		t.Fatal(err)
	}
	c := created.(*Context)
	b.mu.Lock()
	c.hiding = true
	b.mu.Unlock()
	b.onAttached(attachedEvent{SessionID: "window", TargetInfo: targetInfo{TargetID: "window", Type: "browser_ui", BrowserContextID: string(c.id)}})
	b.mu.Lock()
	kept := c.hiding
	b.mu.Unlock()
	if !kept {
		t.Fatal("the window took the place of the hidden page")
	}

	id, err := c.NewPage(t.Context(), driver.NewPage{Hidden: true})
	if err != nil {
		t.Fatal(err)
	}
	if opened := find[driver.PageOpened](t, e, id, nil); !opened.Hidden {
		t.Error("the page is not hidden")
	}
}
