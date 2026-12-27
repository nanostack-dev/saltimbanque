package chromium

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// session is the connection to one renderer of a page: the page itself or an iframe that
// has a process of its own. The protocol follows Playwright's FrameSession
// (server/chromium/crPage.ts).
type session struct {
	page     *Page
	cdp      *cdp.Session
	targetID string
	parent   *session       // nil for the page itself
	around   driver.FrameID // the frame that the iframe is in

	// Guarded by Page.mu.
	root      *frame // topmost frame of this process
	swappedIn bool   // the frame went back to the parent process
	treeKnown bool
	lifecycle bool // lifecycle events count
	early     []attachedEvent
	contexts  map[int]*World
	net       source
	workers   map[string]*source // by session id
	handles   *consoleHandles
	scripts   map[int]string // ids of the browser by number; empty until the answer comes
	bindings  map[string]bool
	dialog    driver.DialogID // the last one
	wish      wish            // that the browser has not started on
	granted   wish            // the last one that it has started on
	window    int             // that shows the page; 0 without one
	waiting   int             // answers of the set-up that are missing
	sentAll   bool
	committed bool // the page shows a document that can be the final one

	// What comes before the browser tells that a document is back from its cache.
	came   map[string]bool  // sessions of iframes and workers since the last navigation has started
	unseen []contextPayload // worlds of frames that are not known, since the last document has left
}

type targetInfo struct {
	TargetID         string         `json:"targetId"`
	Type             string         `json:"type"`
	OpenerID         string         `json:"openerId"`
	BrowserContextID string         `json:"browserContextId"`
	URL              string         `json:"url"`
	ParentFrameID    driver.FrameID `json:"parentFrameId"`
}

type attachedEvent struct {
	SessionID  string     `json:"sessionId"`
	TargetInfo targetInfo `json:"targetInfo"`
	Waits      bool       `json:"waitingForDebugger"`
}

type detachedEvent struct {
	SessionID string `json:"sessionId"`
	TargetID  string `json:"targetId"`
}

type framePayload struct {
	ID          driver.FrameID `json:"id"`
	ParentID    driver.FrameID `json:"parentId"`
	LoaderID    string         `json:"loaderId"`
	Name        string         `json:"name"`
	URL         string         `json:"url"`
	URLFragment string         `json:"urlFragment"`
}

type frameTree struct {
	Frame       framePayload `json:"frame"`
	ChildFrames []frameTree  `json:"childFrames"`
}

type contextPayload struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	UniqueID string `json:"uniqueId"`
	AuxData  struct {
		IsDefault bool           `json:"isDefault"`
		FrameID   driver.FrameID `json:"frameId"`
	} `json:"auxData"`
}

func decode[T any](raw json.RawMessage) T {
	var v T
	// The browser sends what its protocol says; a surprise leaves zero values, which every
	// handler ignores.
	_ = json.Unmarshal(raw, &v)
	return v
}

func newSession(p *Page, connection *cdp.Session, targetID string) *session {
	s := &session{page: p, cdp: connection, targetID: targetID, contexts: map[int]*World{}, handles: &consoleHandles{session: connection}, workers: map[string]*source{}, net: source{cdp: connection}, scripts: map[int]string{}, bindings: map[string]bool{}}
	p.sessions[targetID] = s
	return s
}

// start prepares a target that waits for its debugger. Everything is sent before the
// target runs, in an order that matters.
func (s *session) start() {
	s.cdp.Handle(s.onEvent)

	s.setUp("Page.enable", nil)
	if s.parent == nil && s.page.film != nil {
		s.page.startFilm()
	}
	s.ask("Page.getFrameTree", nil, func(raw json.RawMessage, err error) {
		if err == nil {
			s.onFrameTree(decode[struct {
				FrameTree frameTree `json:"frameTree"`
			}](raw).FrameTree)
		}
		s.answered(err)
	})
	s.setUp("Log.enable", nil)
	s.ask("Page.setLifecycleEventsEnabled", params{"enabled": true}, func(_ json.RawMessage, err error) {
		s.lifecycle = true
		s.answered(err)
	})
	s.setUp("Runtime.enable", nil)
	s.setUp("Runtime.addBinding", params{"name": s.page.browser.options.Tell, "executionContextName": s.page.world})
	// This also creates the isolated world of every later document.
	s.setUp("Page.addScriptToEvaluateOnNewDocument", params{"source": s.page.browser.options.Script, "worldName": s.page.world, "runImmediately": true})
	watch := s.page.watch
	s.setUp("Network.enable", networkParams(watch))
	s.net.on, s.net.keeps = true, watch.Bodies > 0
	for _, c := range intercepting(&s.net, driver.Watch{}, watch) {
		s.setUp(c.method, c.args)
	}
	// Must come before the target runs. Children that attach before the frame tree
	// is known wait in s.early.
	s.setUp("Target.setAutoAttach", autoAttach)
	s.emulate()
	s.sendScripts(func(method string, args any, then func(json.RawMessage, error)) {
		s.ask(method, args, func(raw json.RawMessage, err error) {
			if then != nil {
				then(raw, err)
			}
			s.answered(err)
		})
	})
	s.beginRecordings(func() {
		s.setUp("Runtime.runIfWaitingForDebugger", nil)
		s.sentAll = true
	})
}

var autoAttach = params{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}

// ask sends one command of the preparation.
func (s *session) ask(method string, args any, answer func(json.RawMessage, error)) {
	s.waiting++
	s.cdp.Send(method, args, func(raw json.RawMessage, err error) {
		s.page.change(func() { answer(raw, err) })
	})
}

// setUp sends one command whose answer says nothing. Errors with a text of ignore are fine.
func (s *session) setUp(method string, args any, ignore ...string) {
	s.ask(method, args, func(_ json.RawMessage, err error) {
		if err != nil && slices.ContainsFunc(ignore, func(text string) bool { return strings.Contains(err.Error(), text) }) {
			err = nil
		}
		s.answered(err)
	})
}

func (s *session) answered(err error) {
	s.waiting--
	if s.parent != nil || isLost(err) {
		return // an iframe can go away at any time, and a page has an event for that
	}
	if err != nil && s.page.failure == nil {
		s.page.failure = err
	}
	s.checkReady()
}

func isLost(err error) bool {
	return errors.Is(err, cdp.ErrSessionClosed) || errors.Is(err, cdp.ErrDisconnected) || errors.Is(err, cdp.ErrCrashed)
}

func (s *session) checkReady() {
	if s.parent == nil && s.sentAll && s.waiting == 0 && s.committed && !s.page.ready {
		s.page.ready = true
		s.page.tell(driver.PageReady{Err: settingFailure(s.page.failure)})
	}
}

// onEvent runs on the dispatcher.
func (s *session) onEvent(method string, raw json.RawMessage) {
	p := s.page
	p.change(func() {
		switch method {
		case "Target.attachedToTarget":
			s.onAttached(s.cdp, decode[attachedEvent](raw))
		case "Target.detachedFromTarget":
			s.onDetached(decode[detachedEvent](raw))
		case "Inspector.targetCrashed":
			s.cdp.Close(cdp.ErrCrashed)
			p.crashed("")
		case "Page.windowOpen":
			e := decode[struct {
				WindowFeatures []string `json:"windowFeatures"`
			}](raw)
			p.popupSize = parseWindowSize(e.WindowFeatures)
		case "Page.javascriptDialogOpening":
			s.onDialogOpening(raw)
		case "Page.javascriptDialogClosed":
			if p.dialog != nil && p.dialog.id == s.dialog {
				p.dialog = nil
			}
			p.tell(driver.DialogClosed{ID: s.dialog})
		case "Page.screencastFrame":
			s.onFilmFrame(raw)
		case "Page.fileChooserOpened":
			s.onFileChooser(raw)
		case "Input.dragIntercepted":
			p.dragStarted(decode[struct {
				Data json.RawMessage `json:"data"`
			}](raw).Data)
		case "Fetch.requestPaused":
			if !p.hidden {
				p.net.onPaused(s.cdp, raw)
				return
			}
			s.fulfillEmpty(decode[struct {
				RequestID string `json:"requestId"`
			}](raw).RequestID)
		case "Fetch.authRequired":
			p.net.onAuthRequired(s.cdp, p.watch.Logins, raw)
		default:
			switch {
			case strings.HasPrefix(method, "Network.webSocket"):
				p.net.onSocketEvent(&s.net, &p.watch, method, raw)
			case strings.HasPrefix(method, "Network."): // a popup asks for its document early
				p.net.onEvent(&s.net, p.watch.Requests, method, raw)
			case s.treeKnown: // or the reply that is to come contains what events say
				s.onRendererEvent(method, raw)
			}
		}
	})
}

// wish is a document that a page has asked for.
type wish struct {
	frame driver.FrameID
	url   string
	at    time.Time
}

// repeatLimit is how long the browser takes an equal wish for a repeat of the one before, when
// its feature IgnoreDuplicateNavs is on. A browser that we start has it off.
const repeatLimit = 3 * time.Second

const repeated = "the browser ignored the navigation, because it takes it for a repeat of the one before: wait three seconds, or start the browser with --disable-features=IgnoreDuplicateNavs"

// checkWish asks once more when the page has handed a navigation over and the browser says
// nothing of it. The browser can drop it, and has no event for that.
func (s *session) checkWish(w wish) {
	dropped := driver.NavigationDropped{Frame: w.frame}
	if g := s.granted; g.frame == w.frame && g.url == w.url && w.at.Sub(g.at) < repeatLimit {
		dropped.Why = repeated
	}
	s.cdp.Send("Page.enable", nil, func(json.RawMessage, error) {
		s.page.change(func() {
			if s.wish == w {
				s.wish = wish{}
				s.page.tell(dropped)
			}
		})
	})
}

func (s *session) onRendererEvent(method string, raw json.RawMessage) {
	switch method {
	case "Page.frameAttached":
		e := decode[struct {
			FrameID       driver.FrameID `json:"frameId"`
			ParentFrameID driver.FrameID `json:"parentFrameId"`
		}](raw)
		s.onFrameAttached(e.FrameID, e.ParentFrameID)
	case "Page.frameNavigated":
		e := decode[struct {
			Frame framePayload `json:"frame"`
			Type  string       `json:"type"`
		}](raw)
		if e.Type == "BackForwardCacheRestore" {
			s.onRestored(e.Frame)
			return
		}
		s.onFrameNavigated(e.Frame, false, nil)
	case "Page.navigatedWithinDocument":
		e := decode[struct {
			FrameID driver.FrameID `json:"frameId"`
			URL     string         `json:"url"`
		}](raw)
		if s.owned(e.FrameID) != nil {
			s.page.tell(driver.Navigated{Frame: e.FrameID, URL: e.URL, SameDocument: true})
		}
	case "Page.frameRequestedNavigation":
		e := decode[struct {
			FrameID     driver.FrameID `json:"frameId"`
			URL         string         `json:"url"`
			Disposition string         `json:"disposition"`
		}](raw)
		if s.owned(e.FrameID) != nil && e.Disposition == "currentTab" {
			s.wish = wish{e.FrameID, e.URL, time.Now()}
			s.page.tell(driver.NavigationRequested{Frame: e.FrameID})
		}
	case "Page.frameStartedNavigating":
		if s.wish != (wish{}) {
			s.granted, s.wish = s.wish, wish{}
		}
		if s.parent == nil && decode[struct {
			FrameID driver.FrameID `json:"frameId"`
		}](raw).FrameID == s.page.main.id {
			s.came = map[string]bool{}
		}
	case "Page.frameClearedScheduledNavigation":
		if s.wish != (wish{}) {
			s.checkWish(s.wish)
		}
	case "Page.frameDetached":
		e := decode[struct {
			FrameID driver.FrameID `json:"frameId"`
			Reason  string         `json:"reason"`
		}](raw)
		s.onFrameDetached(e.FrameID, e.Reason)
	case "Page.lifecycleEvent":
		e := decode[struct {
			FrameID driver.FrameID `json:"frameId"`
			Name    string         `json:"name"`
		}](raw)
		s.onLifecycle(e.FrameID, e.Name)
	case "Runtime.executionContextCreated":
		e := decode[struct {
			Context contextPayload `json:"context"`
		}](raw)
		s.onContextCreated(e.Context)
	case "Runtime.executionContextDestroyed":
		e := decode[struct {
			ID int `json:"executionContextId"`
		}](raw)
		s.dropContext(e.ID)
	case "Runtime.executionContextsCleared":
		s.dropContexts()
		s.unseen = nil
	case "Runtime.consoleAPICalled", "Runtime.exceptionThrown":
		s.page.onConsoleEvent(s.handles, "", func(id int) *World { return s.contexts[id] }, method, raw)
	case "Runtime.bindingCalled":
		s.onBindingCalled(raw)
	case "Log.entryAdded":
		s.page.onLogEntry(raw)
	}
}

// owned returns the frame if this session speaks for it. After a move to another
// process the old one can still send events.
func (s *session) owned(id driver.FrameID) *frame {
	f := s.page.frames[id]
	if f == nil || s.page.sessionOf(f) != s {
		return nil
	}
	return f
}

func (s *session) onFrameTree(tree frameTree) {
	s.treeKnown = true
	early := s.early
	s.early = nil
	if !s.takeRootFrame(tree.Frame) {
		for _, e := range early {
			letGo(s.cdp, s.page.browser.conn.Session(e.SessionID))
		}
		return
	}
	empty := tree.Frame.URL == "" || tree.Frame.URL == ":"
	if s.parent == nil || !empty {
		s.onFrameNavigated(tree.Frame, true, nil)
	}
	for _, c := range tree.ChildFrames {
		s.addSubtree(c)
	}
	for _, e := range early {
		s.onAttached(s.cdp, e)
	}
	for _, f := range s.root.subtree() {
		if s.page.sessionOf(f) == s {
			s.cdp.Send("Page.createIsolatedWorld", params{"frameId": f.id, "grantUniveralAccess": true, "worldName": s.page.world}, nil)
		}
	}
	// The first document of a page is never the final one.
	if s.parent != nil || !empty {
		s.committed, s.lifecycle = true, true
	}
}

// takeRootFrame binds the session to its topmost frame. It reports false when
// that frame is gone already.
func (s *session) takeRootFrame(top framePayload) bool {
	p := s.page
	if s.parent == nil {
		s.root = p.attachMain(top.ID)
		return true
	}
	if f := p.frames[top.ID]; f != nil {
		// The iframe moved to its own process: take it over from the parent.
		p.detachChildren(f)
		for _, w := range s.parent.contexts {
			if w.frame == f {
				s.parent.dropContext(w.id)
			}
		}
		s.root = f
		p.tell(driver.FrameMoved{Frame: f.id, OwnViewport: true})
		return true
	}
	around := top.ParentID
	if around == "" {
		around = s.around
	}
	parent := p.frames[around]
	if parent == nil {
		return false
	}
	s.root = p.attach(top.ID, parent, true)
	return true
}

func (s *session) addSubtree(tree frameTree) {
	s.onFrameAttached(tree.Frame.ID, tree.Frame.ParentID)
	s.onFrameNavigated(tree.Frame, true, nil)
	for _, c := range tree.ChildFrames {
		s.addSubtree(c)
	}
}

func (s *session) onFrameAttached(id, parentID driver.FrameID) {
	p := s.page
	if f := p.frames[id]; f != nil {
		if other := p.rootedAt(f); other != nil && other != s {
			// The iframe came back from its own process.
			other.swappedIn = true
			p.detachChildren(f)
			for _, w := range f.worlds {
				p.endWorld(w)
			}
			p.tell(driver.FrameMoved{Frame: id})
			return
		}
	}
	if parentID == "" {
		s.root = p.attachMain(id)
		return
	}
	// An ancestor may have navigated and removed the whole subtree.
	if parent := p.frames[parentID]; parent != nil {
		p.attach(id, parent, false)
	}
}

// onFrameNavigated handles a new document. The sessions of keep belong to it already.
func (s *session) onFrameNavigated(f framePayload, initial bool, keep map[string]bool) {
	p := s.page
	at := s.owned(f.ID)
	if at == nil {
		return
	}
	for _, c := range slices.Clone(at.children) {
		if own := p.rootedAt(c); own == nil || !keep[own.cdp.ID()] {
			p.detach(c)
		}
	}
	before := at.document
	at.document = f.LoaderID
	if at.loading == f.LoaderID {
		at.loading = ""
	}
	p.tell(driver.Navigated{Frame: f.ID, ID: driver.NavigationID(f.LoaderID), URL: f.URL + f.URLFragment, Name: f.Name})
	if before != f.LoaderID {
		p.net.abandon(func(h *hop) bool { return h.frame == at && (h.loader == before || h.from.worker != nil) })
		p.endWorkers(at, keep)
		// The document before took the one with it that would tell. At the start there was
		// none, and the answer with the first one can come after its first events.
		if at == s.root && !initial {
			s.closeSockets()
		}
	}
	if !initial && at == p.main {
		p.documentAt = time.Now()
		s.committed = true
		s.checkReady()
	}
}

// onRestored handles a document that comes back from the cache of the browser, as it was when the
// page left it. The browser tells of its worlds, and of the iframes with a process of their own,
// before. It does not tell of the other iframes, and not that everything has loaded. The headless
// shell has no such cache, and our own switches turn it off: it is on in a browser that somebody
// else has started.
func (s *session) onRestored(f framePayload) {
	p := s.page
	s.onFrameNavigated(f, false, s.came)
	s.cdp.Send("Page.getFrameTree", nil, func(raw json.RawMessage, _ error) {
		p.change(func() {
			if p.main.document != f.LoaderID {
				return // it has left again
			}
			for _, c := range decode[struct {
				FrameTree frameTree `json:"frameTree"`
			}](raw).FrameTree.ChildFrames {
				s.addSubtree(c)
			}
			unseen := s.unseen
			s.unseen = nil
			for _, c := range unseen {
				s.onContextCreated(c)
			}
			for _, at := range p.main.subtree() {
				if p.sessionOf(at) == s {
					p.tell(driver.DocumentParsed{Frame: at.id, Loaded: true})
				}
			}
		})
	})
}

func (s *session) onFrameDetached(id driver.FrameID, reason string) {
	p := s.page
	f := p.frames[id]
	if f == nil {
		return
	}
	if other := p.rootedAt(f); other != nil && other != s {
		return // moved to its own process, which has already taken over
	}
	if reason == "swap" {
		p.detachChildren(f) // keep the frame for the process that comes
		return
	}
	p.detach(f)
}

func (s *session) onLifecycle(id driver.FrameID, name string) {
	if s.owned(id) == nil || !s.lifecycle || s.parent == nil && !s.committed {
		return
	}
	if name == "DOMContentLoaded" || name == "load" {
		s.page.tell(driver.DocumentParsed{Frame: id, Loaded: name == "load"})
	}
}

func (s *session) onContextCreated(c contextPayload) {
	f := s.owned(c.AuxData.FrameID)
	if f == nil {
		if s.page.frames[c.AuxData.FrameID] == nil {
			s.unseen = append(s.unseen, c)
		}
		return
	}
	kind := driver.Main
	switch {
	case c.AuxData.IsDefault:
	case c.Name == s.page.world:
		kind = driver.Utility
	default:
		return
	}
	w := &World{session: s.cdp, kind: kind, frameID: f.id, id: c.ID, unique: c.UniqueID, ended: make(chan struct{}), large: &s.page.browser.large, frame: f}
	s.page.end(f.worlds[kind])
	f.worlds[kind] = w
	s.contexts[c.ID] = w
	s.page.tell(driver.WorldCreated{Frame: f.id, World: w})
}

func (s *session) dropContext(id int) {
	s.unseen = slices.DeleteFunc(s.unseen, func(c contextPayload) bool { return c.ID == id })
	s.page.endWorld(s.contexts[id])
	delete(s.contexts, id)
}

func (s *session) dropContexts() {
	for id := range s.contexts {
		s.dropContext(id)
	}
}

func (s *session) onAttached(via *cdp.Session, e attachedEvent) {
	if !s.treeKnown {
		s.early = append(s.early, e)
		return
	}
	if s.came != nil {
		s.came[e.SessionID] = true
	}
	child := s.page.browser.conn.Session(e.SessionID)
	switch e.TargetInfo.Type {
	case "iframe":
		iframe := newSession(s.page, child, e.TargetInfo.TargetID)
		iframe.parent, iframe.around = s, e.TargetInfo.ParentFrameID
		iframe.start()
	case "worker":
		s.startWorker(child, e.TargetInfo, s.root)
	default:
		// The browser session owns service workers. Every other target must run on,
		// or the page waits for it for ever.
		letGo(via, child)
	}
}

// letGo resumes a target and then stops listening to it. A target that loses its
// session before it has resumed can stay paused: a service worker then never starts.
func letGo(via, child *cdp.Session) {
	child.Send("Runtime.runIfWaitingForDebugger", nil, func(json.RawMessage, error) {
		via.Send("Target.detachFromTarget", params{"sessionId": child.ID()}, func(json.RawMessage, error) {
			child.Close(cdp.ErrSessionClosed)
		})
	})
}

// startWorker prepares a worker that waits for its debugger. around is the frame that it is
// in when the browser does not tell.
func (s *session) startWorker(w *cdp.Session, info targetInfo, around *frame) {
	if f := s.page.frames[info.ParentFrameID]; f != nil {
		around = f
	}
	script := &workerScript{id: driver.WorkerID(w.ID()), session: w, large: &s.page.browser.large, handles: &consoleHandles{session: w}, tell: s.page.tell, end: s.page.end}
	src := &source{cdp: w, worker: around, script: script, on: workerNetwork(s.page.watch), keeps: s.page.watch.Bodies > 0}
	s.workers[w.ID()] = src
	s.page.tell(driver.WorkerStarted{Worker: script.id, URL: info.URL})
	w.Handle(func(method string, raw json.RawMessage) {
		s.page.change(func() {
			switch method {
			case "Target.attachedToTarget":
				if e := decode[attachedEvent](raw); e.TargetInfo.Type == "worker" {
					s.startWorker(s.page.browser.conn.Session(e.SessionID), e.TargetInfo, around)
				} else {
					letGo(w, s.page.browser.conn.Session(e.SessionID))
				}
			case "Target.detachedFromTarget":
				s.onDetached(decode[detachedEvent](raw))
			case "Runtime.consoleAPICalled", "Runtime.exceptionThrown":
				s.page.onConsoleEvent(script.handles, script.id, func(int) *World { return script.world }, method, raw)
			default:
				switch {
				case strings.HasPrefix(method, "Network.webSocket"):
					s.page.net.onSocketEvent(src, &s.page.watch, method, raw)
				case strings.HasPrefix(method, "Network."):
					s.page.net.onEvent(src, s.page.watch.Requests, method, raw)
				default:
					script.onEvent(method, raw)
				}
			}
		})
	})
	script.listen(s.page.change)
	if watch := s.page.watch; src.on {
		w.Send("Network.enable", networkParams(watch), nil)
	}
	for _, c := range intercepting(src, driver.Watch{}, s.page.watch) {
		w.Send(c.method, c.args, nil)
	}
	s.page.settle(src, nil)
	w.Send("Target.setAutoAttach", autoAttach, nil)
	w.Send("Runtime.runIfWaitingForDebugger", nil, nil)
}

func (s *session) onDetached(e detachedEvent) {
	p := s.page
	if w := s.workers[e.SessionID]; w != nil {
		s.dropWorker(w)
		w.cdp.Close(cdp.ErrSessionClosed)
		return
	}
	child := p.sessions[e.TargetID]
	if child == nil || child.cdp.ID() != e.SessionID {
		p.browser.conn.Session(e.SessionID).Close(cdp.ErrSessionClosed)
		return
	}
	if child.swappedIn {
		child.dispose()
		return
	}
	// Either the iframe is gone, or it comes back to this process and frameAttached
	// is on its way. One round trip tells.
	s.cdp.Send("Page.enable", nil, func(json.RawMessage, error) {
		p.change(func() {
			if !child.swappedIn && child.root != nil && p.rootedAt(child.root) == child {
				p.detach(child.root)
			}
			child.dispose()
		})
	})
}

// dropWorker forgets a worker that has ended, or whose document is gone: its detach comes
// a moment later.
func (s *session) dropWorker(w *source) {
	delete(s.workers, w.cdp.ID())
	s.page.net.abandon(func(h *hop) bool { return h.from == w })
	s.page.net.closeSockets(func(from *source) bool { return from == w })
	w.script.gone()
}

// endWorkers ends the workers of a frame, but not those of keep.
func (p *Page) endWorkers(f *frame, keep map[string]bool) {
	for _, s := range p.sessions {
		for id, w := range s.workers {
			if w.worker == f && !keep[id] {
				s.dropWorker(w)
			}
		}
	}
}

// closeSockets ends the WebSockets of the process and its workers.
func (s *session) closeSockets() {
	s.page.net.closeSockets(func(from *source) bool { return from == &s.net || s.workers[from.cdp.ID()] == from })
}

// dispose forgets a session whose target is gone.
func (s *session) dispose() {
	for _, other := range s.page.sessions {
		if other.parent == s {
			other.dispose()
		}
	}
	for _, w := range s.workers {
		s.dropWorker(w)
		w.cdp.Close(cdp.ErrSessionClosed)
	}
	s.closeSockets()
	s.dropContexts()
	if s.page.sessions[s.targetID] == s {
		delete(s.page.sessions, s.targetID)
	}
	s.cdp.Close(cdp.ErrSessionClosed)
}
