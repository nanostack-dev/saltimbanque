package chromium

import (
	"slices"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// All functions of this file run with Page.mu held. Those that change something note the
// events that tell of it.

// frame is what the driver has to know of a frame: who speaks for it.
type frame struct {
	id       driver.FrameID // changes when a prerendered page takes the place of the main frame
	parent   *frame
	children []*frame
	worlds   [2]*World // by kind
	document string    // loader id
	loading  string    // loader id of a document that was asked for and has not come yet
}

func (p *Page) tell(e driver.Event) { p.events = append(p.events, e) }

// attachMain gives the main frame its id.
func (p *Page) attachMain(id driver.FrameID) *frame {
	if p.main.id != id {
		delete(p.frames, p.main.id)
		p.main.id = id
		p.frames[id] = p.main
		p.tell(driver.FrameAttached{Frame: id, OwnViewport: true})
	}
	return p.main
}

func (p *Page) attach(id driver.FrameID, parent *frame, ownViewport bool) *frame {
	if f := p.frames[id]; f != nil {
		return f
	}
	f := &frame{id: id, parent: parent}
	p.frames[id] = f
	parent.children = append(parent.children, f)
	p.tell(driver.FrameAttached{Frame: id, Parent: parent.id, OwnViewport: ownViewport})
	return f
}

// detach removes a frame that is still there, with all below it.
func (p *Page) detach(f *frame) {
	if p.frames[f.id] != f {
		return
	}
	if f.parent != nil {
		f.parent.children = slices.DeleteFunc(f.parent.children, func(c *frame) bool { return c == f })
	}
	for _, gone := range f.subtree() {
		delete(p.frames, gone.id)
		p.endWorkers(gone, nil)
		for _, w := range gone.worlds {
			p.end(w)
		}
	}
	p.tell(driver.FrameDetached{Frame: f.id})
	p.net.abandon(func(h *hop) bool { return h.frame != nil && p.frames[h.frame.id] != h.frame })
}

func (p *Page) detachChildren(f *frame) {
	for _, c := range slices.Clone(f.children) {
		p.detach(c)
	}
}

func (f *frame) subtree() []*frame {
	all := []*frame{f}
	for _, c := range f.children {
		all = append(all, c.subtree()...)
	}
	return all
}

// end makes the calls of a world fail, once the engine knows that it is gone.
func (p *Page) end(w *World) {
	if w != nil && !w.ending {
		w.ending = true
		p.ended = append(p.ended, w.ended)
	}
}

// endWorld ends the world of a frame that stays.
func (p *Page) endWorld(w *World) {
	if w == nil {
		return
	}
	p.end(w)
	if f := w.frame; f.worlds[w.kind] == w {
		f.worlds[w.kind] = nil
		if p.frames[f.id] == f {
			p.tell(driver.WorldEnded{Frame: f.id, World: w})
		}
	}
}

// rootedAt returns the session whose process starts at this frame. A session that has given
// its frame back to the parent process does not count.
func (p *Page) rootedAt(f *frame) *session {
	for _, s := range p.sessions {
		if s.root == f && !s.swappedIn {
			return s
		}
	}
	return nil
}

// sessionOf returns the session of the process that has the frame now.
func (p *Page) sessionOf(f *frame) *session {
	for ; f != nil; f = f.parent {
		if s := p.rootedAt(f); s != nil {
			return s
		}
	}
	return nil
}
