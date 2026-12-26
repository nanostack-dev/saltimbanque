package saltimbanque

import (
	"cmp"
	"net/url"
	"slices"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// All functions of this file run with browserState.mu held.
//
// The state machine follows Playwright's FrameManager (server/frames.ts).

// frameState is what the engine knows of a frame. It survives navigations and moves
// between processes.
type frameState struct {
	page     *Page
	id       driver.FrameID // changes when a page that was loaded ahead takes the place of the main frame
	parent   *Frame
	children []*Frame
	url      string
	name     string
	detached bool

	// ownViewport tells that the driver counts the boxes of this frame, and of those below,
	// from its corner. Otherwise it counts from a frame around it.
	ownViewport bool

	gone chan struct{} // closed when the frame leaves the page

	current    *document
	pending    *document // asked for, neither committed nor aborted yet
	domReady   bool
	loaded     bool
	navSeq     int                          // counts commits and aborts
	failed     map[driver.NavigationID]bool // documents whose Page.navigate failed; their error page may commit late
	collectors []*navCollector

	ariaNumber int // in the refs of the last snapshot, see proposeNumber

	worlds [2]*execContext
}

// document is one load of a frame. Its id is empty while only the wish to navigate is
// known.
type document struct {
	id       driver.NavigationID
	request  *Request // the last one, after redirects
	hydrated bool     // actions no longer wait for event listeners, see hydrate
}

// same reports whether both are one load. The value can differ: a document that is
// no longer pending when it commits gets a new one.
func (d *document) same(o *document) bool {
	return o != nil && (d == o || d.id != "" && d.id == o.id)
}

// navigation is a commit, a same-document change (doc is nil) or an abort.
type navigation struct {
	url      string
	doc      *document
	err      string // reason of an abort
	canceled bool   // the abort says nothing about the server: another navigation came, or no document
	late     bool   // error page of a navigation that has already been reported
}

// navCollector records what happens to a frame, so that a waiter that starts
// before its command misses nothing.
type navCollector struct {
	frame  *Frame
	events []navigation
}

func (p *Page) newFrame(id driver.FrameID, parent *Frame, ownViewport bool) *Frame {
	f := &Frame{frameState{page: p, id: id, parent: parent, ownViewport: ownViewport, current: &document{}, gone: make(chan struct{}), failed: map[driver.NavigationID]bool{}}}
	p.frameIDs[id] = f
	return f
}

// attachFrame adds a frame. Without a parent it renames the main frame, which keeps its
// identity.
func (p *Page) attachFrame(id, parent driver.FrameID, ownViewport bool) {
	if parent == "" {
		delete(p.frameIDs, p.main.id)
		p.main.id = id
		p.frameIDs[id] = p.main
		return
	}
	p.inFrame(parent, func(f *Frame) {
		child := p.newFrame(id, f, ownViewport)
		f.children = append(f.children, child)
		publish(p, &p.on.frameAttached, &p.context.on.frameAttached, frameCalls, 0, child)
	})
}

// remove takes the frame and all frames below it out of the page.
func (f *Frame) remove() {
	for _, c := range slices.Clone(f.children) {
		c.remove()
	}
	if f.detached {
		return
	}
	f.detached = true
	close(f.gone)
	f.worlds = [2]*execContext{}
	f.page.endRouted(func(s *routedSocket) bool { return s.frame == f })
	delete(f.page.frameIDs, f.id)
	delete(f.page.requests, f.current.id)
	if f.pending != nil {
		delete(f.page.requests, f.pending.id)
	}
	if f.parent != nil {
		f.parent.children = slices.DeleteFunc(f.parent.children, func(c *Frame) bool { return c == f })
		if p := f.page; p.gone == nil { // or nobody listens to the page any more
			publish(p, &p.on.frameDetached, &p.context.on.frameDetached, frameCalls, 0, f)
		}
	}
}

// collect starts recording navigations of the frame.
func (f *Frame) collect() *navCollector {
	c := &navCollector{frame: f}
	f.collectors = append(f.collectors, c)
	return c
}

func (c *navCollector) stop() {
	c.frame.collectors = slices.DeleteFunc(c.frame.collectors, func(o *navCollector) bool { return o == c })
}

func (f *Frame) emit(n navigation) {
	for _, c := range f.collectors {
		c.events = append(c.events, n)
	}
	if n.late {
		return
	}
	f.navSeq++
	if f == f.page.main {
		for b := range f.page.barriers {
			b.open = false
		}
	}
}

// requested notes that a navigation starts. id is empty when only the wish is known.
func (f *Frame) requested(id driver.NavigationID, r *Request) {
	if f == f.page.main {
		for b := range f.page.barriers {
			b.open, b.seen = true, true
		}
	}
	// The request of a wish belongs to the same document: a waiter that knows the
	// wish must recognise its commit.
	if f.pending != nil && (f.pending.id == id || f.pending.id == "") {
		f.pending.id = id
		if r != nil {
			f.pending.request = r
		}
		return
	}
	f.pending = &document{id: id, request: r}
}

// commit replaces the document of the frame.
func (f *Frame) commit(id driver.NavigationID, address, name string) {
	f.url, f.name = address, name
	late := f.failed[id]
	doc := &document{id: id}
	keep := f.pending
	// A wish without id is the document that commits now, unless this is the
	// error page of an earlier navigation.
	if keep != nil && (keep.id == id || keep.id == "" && !late) {
		keep.id = id
		doc, keep = keep, nil
	}
	if doc.request == nil {
		doc.request = f.page.requests[id]
	}
	if f.current.id != id {
		delete(f.page.requests, f.current.id)
	}
	// A pending document that is not this one stays pending: Chromium can report
	// the next request before it commits the previous error page.
	f.current, f.pending = doc, keep
	f.domReady, f.loaded = false, false
	if f == f.page.main {
		f.page.memory.turn()
		f.page.redrawScene()
	}
	f.page.context.visited(address)
	f.emit(navigation{url: address, doc: doc, late: late})
	f.navigated()
}

func (f *Frame) commitSameDocument(address string) {
	if f.pending != nil && f.pending.id == "" && f.pending.request == nil {
		f.pending = nil
	}
	f.url = address
	f.emit(navigation{url: address})
	f.navigated()
}

func (f *Frame) navigated() {
	p := f.page
	publish(p, &p.on.frameNavigated, &p.context.on.frameNavigated, frameCalls, 0, f)
}

// abort ends the pending navigation without a new document. An empty id means
// whatever is pending.
func (f *Frame) abort(id driver.NavigationID, reason string, canceled bool) {
	if f.pending == nil || id != "" && f.pending.id != id {
		return
	}
	doc := f.pending
	f.pending = nil
	delete(f.page.requests, doc.id)
	f.emit(navigation{url: f.url, doc: doc, err: reason, canceled: canceled})
}

// dropped ends a wish that the browser has not granted. The action that has caused it fails when
// the browser had no reason that the page could know.
func (f *Frame) dropped(why string) {
	if f.pending == nil || f.pending.id != "" || f.pending.request != nil {
		return
	}
	f.abort("", cmp.Or(why, "the browser did not start it"), true)
	if why != "" {
		for b := range f.page.barriers {
			b.refused = &obstacle{kind: ErrNavigation, final: true, reason: why}
		}
	}
}

// parsed notes that the document has all its elements, or everything.
func (f *Frame) parsed(all bool) {
	p := f.page
	if f == p.main && !p.hidden && (!f.domReady || all && !f.loaded) {
		for _, r := range p.context.hars {
			r.look(p)
		}
	}
	if !f.domReady {
		f.domReady = true
		if f == p.main {
			publish(p, &p.on.domReady, &p.context.on.domReady, loadCalls, 0, p)
		}
	}
	if all && !f.loaded {
		f.loaded = true
		if f == p.main {
			publish(p, &p.on.loaded, &p.context.on.loaded, loadCalls, 0, p)
		}
	}
}

// reached reports whether the current document got to this state.
func (f *Frame) reached(w WaitUntil) bool {
	switch w {
	case Commit:
		return true
	case DOMContentLoaded:
		return f.domReady
	default:
		return f.loaded
	}
}

// viewportRoot returns the frame whose corner the boxes of f count from, or nil when f is
// gone.
func (f *Frame) viewportRoot() *Frame {
	for at := f; at != nil && !at.detached; at = at.parent {
		if at.ownViewport {
			return at
		}
	}
	return nil
}

func (f *Frame) subtree() []*Frame {
	all := []*Frame{f}
	for _, c := range f.children {
		all = append(all, c.subtree()...)
	}
	return all
}

// visited remembers the origin of a document for StorageState.
func (c *BrowserContext) visited(address string) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return
	}
	c.origins[u.Scheme+"://"+u.Host] = struct{}{}
}
