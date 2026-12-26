package saltimbanque

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
	"github.com/nanostack-dev/saltimbanque/internal/trace"
)

// snapshotLimit is how long an action waits for what a trace keeps of its page. A page that
// computes for longer has none.
const snapshotLimit = 2 * time.Second

// lateLimit is that after the time of the action is over.
const lateLimit = time.Second

// traceQuality is that of the pictures that take the place of the film.
const traceQuality = 60

// look keeps what TraceSnapshots names at one moment of an action.
func (r *traceRecording) look(ctx context.Context, a *action, phase string) {
	p := a.page
	if p == nil || p.hidden || traceGroup(a.op) != "" || !r.file.Has(traceCall(a.number)) {
		return
	}
	r.hurryFilm(p)
	limit := snapshotLimit
	switch err := ctx.Err(); {
	case phase == trace.AtEnd && errors.Is(err, context.DeadlineExceeded):
		// How the page looks when the time is over matters most.
		ctx, limit = context.WithoutCancel(ctx), lateLimit
	case err != nil:
		return
	}
	// No script runs while a dialog is open, and none can be sent to a document that leaves.
	silent := func() bool { return p.dialog != nil || p.main.pending != nil }
	p.browser.mu.Lock()
	skip := silent() || !p.readyDone || p.gone != nil
	p.browser.mu.Unlock()
	if skip {
		return
	}
	// None of this is a part of the action.
	ctx, cancel := p.until(context.WithValue(ctx, actionKey{}, (*action)(nil)), limit, silent)
	defer cancel()
	shown := trace.Shown{Call: traceCall(a.number), Phase: phase, Page: r.page(p)}
	if r.camera != nil {
		if phase == trace.AtEnd && a.spot != nil && !a.aimed {
			r.camera.find(ctx, *a.spot)
		}
		r.camera.capture(ctx, p, shown)
	}
	if slices.Contains(r.cfg.snapshots, snapshotAria) {
		r.keepAria(ctx, p, shown)
	}
	r.keepScreen(ctx, p, shown)
}

func (r *traceRecording) keepAria(ctx context.Context, p *Page, e trace.Shown) {
	var tree json.RawMessage
	read := attempts{op: "read accessibility tree", locator: p.documentRoot(), instant: true}
	err := read.run(ctx, func(ctx context.Context, s *spot) error {
		var got injected.AriaResult
		if err := s.frame.ask(ctx, injected.Aria, injected.AriaArgs{Query: s.query(), Boxes: true, Depth: -1}, &got); err != nil {
			return err
		}
		tree = got.Tree
		return s.verdict(got.Result)
	})
	if err == nil {
		e.Time = r.file.At(time.Now())
		r.file.Aria(e, tree)
	}
}

// keepScreen takes a picture: for the snapshots "screen", and in place of the film when there
// are secrets to cover.
func (r *traceRecording) keepScreen(ctx context.Context, p *Page, e trace.Shown) {
	drops := r.file.Drops()
	if slices.Contains(r.cfg.snapshots, snapshotScreen) {
		if png, err := p.screenshotPage(ctx, screenshotConfig{cssScale: true}); err == nil {
			e.Time = r.file.At(time.Now())
			r.file.Picture(e, png, drops)
		}
	}
	if r.cfg.noFilm || e.Phase != trace.AtEnd || len(p.context.secrets.Secrets()) == 0 {
		return
	}
	if jpeg, err := p.screenshotPage(ctx, screenshotConfig{format: "jpeg", quality: traceQuality, cssScale: true}); err == nil {
		width, height := p.ViewportSize()
		r.keepPicture(p, jpeg, driver.Size{Width: width, Height: height}, time.Now(), drops)
	}
}

// traceCamera takes the snapshots of documents, with the script of Playwright. The script
// stays in each document and answers with what is new in it since its last snapshot.
type traceCamera struct {
	of   *traceRecording
	key  string // of the script in a window: the page cannot guess it
	stop func()
	turn turn // the snapshots of a document come in order

	mu     sync.Mutex
	last   map[*Frame]*execContext // the document of the last snapshot that is in the part
	marked map[*Frame]*execContext // the document around that knows the iframe
}

func newTraceCamera(r *traceRecording) *traceCamera {
	return &traceCamera{of: r, key: "__saltimbanque_" + rand.Text(), turn: newTurn(), last: map[*Frame]*execContext{}, marked: map[*Frame]*execContext{}}
}

func (c *traceCamera) script() string {
	return injected.Snapshotter(c.key, !c.of.context.cfg.page.NoJavaScript)
}

// install puts the script into all documents before the page can change them.
func (c *traceCamera) install(ctx context.Context) error {
	if c.of.context.browser.host == nil {
		return nil // a client has no documents
	}
	stop, err := install(ctx, c.of.context, driver.InitScript{Source: c.script(), Now: true}, nil)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stop = stop
	return err
}

func (c *traceCamera) remove() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stop != nil {
		c.stop()
	}
}

// restart is for a part that has no snapshots yet.
func (c *traceCamera) restart() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.last)
}

// capture takes a snapshot of each frame of the page, all at the same time.
func (c *traceCamera) capture(ctx context.Context, p *Page, e trace.Shown) {
	if c.turn.take(ctx) != nil {
		return
	}
	defer c.turn.give()
	mu := &p.browser.mu
	mu.Lock()
	frames := p.main.subtree()
	worlds := map[*Frame]*execContext{}
	for _, f := range frames {
		if x := f.worlds[mainWorld]; x != nil && f.pending == nil {
			worlds[f] = x
		}
	}
	mu.Unlock()
	var all sync.WaitGroup
	for f := range worlds {
		if around := worlds[f.parent]; f.parent != nil && around != nil {
			all.Go(func() { c.mark(ctx, f, around) })
		}
	}
	all.Wait() // the documents around show the frames by name
	got := make([]*trace.Snapshot, len(frames))
	for i, f := range frames {
		if x := worlds[f]; x != nil {
			all.Go(func() { got[i] = c.take(ctx, f, x, e.Phase == trace.AtStart) })
		}
	}
	all.Wait()
	now := time.Now()
	for i, s := range got {
		if s != nil {
			f := frames[i]
			s.Call, s.Phase, s.Page, s.Frame, s.Main = e.Call, e.Phase, e.Page, c.of.nameOf("frame", f), f.parent == nil
			s.Time = c.of.file.At(now)
			c.of.file.DOM(*s)
		}
	}
}

// mark gives an iframe element the name of its frame, once.
func (c *traceCamera) mark(ctx context.Context, f *Frame, around *execContext) {
	c.mu.Lock()
	known := c.marked[f] == around
	c.mu.Unlock()
	if known {
		return
	}
	element, err := f.page.driver.FrameElement(ctx, f.id, around.js)
	if err != nil {
		return // the frame has just gone, or its name stands in the next snapshot
	}
	defer around.js.Release(element)
	name, _ := json.Marshal(c.of.nameOf("frame", f))
	key, _ := json.Marshal(c.key)
	call := driver.Call{Source: `function(key, name) { window[key].markIframe(this, name); }`, Function: true, This: &element, Args: []driver.Value{{JSON: key}, {JSON: name}}, Quiet: true}
	if _, err := around.js.Call(ctx, call); err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.marked[f] = around
}

// take asks one document. Without an answer nobody knows what the script has counted, so the
// next snapshot begins anew.
func (c *traceCamera) take(ctx context.Context, f *Frame, x *execContext, first bool) *trace.Snapshot {
	c.mu.Lock()
	reset := ""
	switch {
	case c.last[f] != x:
		reset = "history"
	case first:
		reset = "targets" // the marks of the action before
	}
	delete(c.last, f)
	c.mu.Unlock()
	expression := injected.TakeSnapshot(c.key, reset)
	v, err := x.js.Call(ctx, driver.Call{Source: expression, Quiet: true})
	if err == nil && v.JSON == nil { // no script runs at the start of a document without JavaScript
		if _, err = x.js.Call(ctx, driver.Call{Source: c.script(), Quiet: true}); err == nil {
			v, err = x.js.Call(ctx, driver.Call{Source: expression, Quiet: true})
		}
	}
	var got struct {
		trace.Snapshot
		URL       string  `json:"url"`
		WallTime  float64 `json:"wallTime"`
		Overrides []struct {
			URL     string          `json:"url"`
			Content json.RawMessage `json:"content"` // a text, or how many snapshots ago it was there
		} `json:"resourceOverrides"`
	}
	if err != nil || json.Unmarshal(v.JSON, &got) != nil || len(got.HTML) == 0 {
		return nil
	}
	s := got.Snapshot
	s.URL, s.WallTime, s.Overrides = cutText(got.URL), got.WallTime, []trace.Override{}
	for _, o := range got.Overrides {
		override := trace.Override{URL: o.URL}
		if json.Unmarshal(o.Content, &override.CSS) != nil && json.Unmarshal(o.Content, &override.Ago) != nil {
			continue
		}
		s.Overrides = append(s.Overrides, override)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last[f] = x
	return &s
}

// find marks the element of an action that no mouse goes to.
func (c *traceCamera) find(ctx context.Context, s spot) {
	s.instant, s.overlays = true, nil
	if id, err := s.wait(ctx); err == nil {
		c.highlight(ctx, &aimed{spot: &s, id: id})
	}
}

// highlight marks the element that an action has found, so that the viewer shows it.
func (c *traceCamera) highlight(ctx context.Context, t *aimed) {
	h, err := t.spot.element(ctx, t.id)
	if err != nil {
		return // it is only for the eyes
	}
	defer h.release()
	_, _ = h.ctx.js.Call(ctx, driver.Call{Source: injected.MarkTarget, Function: true, This: &h.object, Quiet: true})
}
