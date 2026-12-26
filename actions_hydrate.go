package saltimbanque

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// A server-rendered page shows its controls before its scripts have attached
// event listeners to them. A click in that moment is lost, and Playwright leaves
// the problem to the page. Here the first input waits until the control has a
// listener, or until the scripts of the page have had the time to add one. A link needs
// none, and neither does what a link fills, such as an option in the search of MDN: a
// click there waited for half a second.

// Listeners that show that a control works. One on an ancestor counts too, because
// frameworks listen at the root of their part of the page. The body and the
// document do not count: analytics scripts listen there.
var (
	pressListeners = []string{"pointerdown", "mousedown", "pointerup", "mouseup", "click", "touchstart", "touchend", "input", "change", "submit"}
	hoverListeners = []string{"pointerover", "mouseover", "pointerenter", "mouseenter", "pointermove", "mousemove"}
	typeListeners  = []string{"beforeinput", "input", "change", "keydown", "keypress", "keyup", "submit"}
)

// reactPendingJS reports whether React has the element in its server-rendered HTML
// but has not taken it over yet. React does that at once when a press arrives, and
// may replace the element while it does, in the middle of the gesture: the browser
// then sends no click. Every node that React has taken over carries its fiber. HTML
// that a component only inserts never gets one, so the parts that wait are found by
// the comments around them.
const reactPendingJS = `function() {
	const has = (n, name) => Object.keys(n).find(k => k.startsWith(name));
	// A form shows its fields under their names, also one that is called parentNode.
	const walker = document.createTreeWalker(document);
	const above = n => {
		walker.currentNode = n;
		return walker.parentNode() || n.nodeType === 11 && n.host;
	};
	let child = null;
	for (let n = this; n; child = n, n = above(n)) {
		const root = has(n, '__reactContainer$');
		if (!root && !has(n, '__reactFiber$'))
			continue;
		if (!child)
			return false;
		for (let s = child.previousSibling, closed = 0; s; s = s.previousSibling) {
			if (s.nodeType !== 8)
				continue;
			if (s.data === '/$')
				closed++;
			else if (/^\$[?!~]?$/.test(s.data) && closed-- === 0)
				return true;
		}
		return !!root && n[root].stateNode.current.memoizedState.isDehydrated === true;
	}
	return false;
}`

// reactLimit bounds the wait for React, as a multiple of the grace. A part whose data
// never arrives stays as the server sent it.
const reactLimit = 10

// reactPending asks in the world of the page, where React leaves its marks. An answer
// that makes no sense comes from a page that is not React.
func (h *handle) reactPending(ctx context.Context) (bool, error) {
	var pending any
	if err := h.call(ctx, reactPendingJS, &pending); err != nil {
		if _, thrown := errors.AsType[*scriptError](err); thrown {
			return false, nil
		}
		return false, err
	}
	return pending == true, nil
}

// hydrate waits for the listeners. It asks the page nothing once the time of the
// document is over, so a page without listeners costs the wait only once. press is the
// aim of an action that presses the element, nil for others.
func (s *spot) hydrate(ctx context.Context, listeners []string, press *injected.Aim) error {
	grace := s.page.config().hydrationGrace
	if grace <= 0 || len(listeners) == 0 {
		return nil
	}
	mu := &s.page.browser.mu
	mu.Lock()
	doc := s.frame.current
	done := doc.hydrated || doc == s.hydrated
	mu.Unlock()
	// A try that has the turn does not wait.
	first := &obstacle{kind: ErrNotReady, reason: "the scripts of the page are starting", wait: func(ctx context.Context) error {
		err := s.hydrate(ctx, listeners, press)
		s.hydrated = doc
		return err
	}}
	// With a short limit the action needs the other half for itself.
	began := time.Now()
	giveUp := began.Add(time.Until(s.deadline) / 2)
	for !done && time.Now().Before(giveUp) {
		wait, over, err := s.scriptsNeed(ctx, listeners, press, time.Since(began) < reactLimit*grace)
		if err != nil {
			return err
		}
		if over {
			mu.Lock()
			doc.hydrated = true
			mu.Unlock()
		}
		if wait <= 0 {
			return nil
		}
		if s.hasTurn {
			return first
		}
		if err := pause(ctx, wait); err != nil {
			return err
		}
	}
	return nil
}

// scriptsNeed looks once and returns how long to wait before the next look, 0 when the
// element is ready. over says that the scripts of the document had their time. It searches
// for the element only once, and leaves it in s.found for the first look of the action: a
// search by role in a page of 3,000 buttons takes 25 ms, and a click made five of them.
func (s *spot) scriptsNeed(ctx context.Context, listeners []string, press *injected.Aim, react bool) (wait time.Duration, over bool, err error) {
	var r injected.ScriptsResult
	args := injected.ScriptsArgs{Query: s.query(), Press: press, GraceMS: s.page.config().hydrationGrace.Milliseconds()}
	if err := s.frame.ask(ctx, injected.Scripts, args, &r); err != nil {
		return 0, false, err
	}
	if err := s.verdict(r.Result); err != nil {
		return 0, false, err
	}
	s.found = r.ID
	over = r.LeftMS <= 0
	needsListener := !over && !r.Works
	if !react && !needsListener {
		return 0, over, nil
	}
	el, err := s.element(ctx, r.ID)
	if err != nil {
		return 0, false, err
	}
	defer el.release()
	node, err := el.adopt(ctx, mainWorld)
	if err != nil {
		return 0, false, err
	}
	defer node.release()
	var listens bool
	var failed error
	var both sync.WaitGroup
	if needsListener {
		both.Go(func() { listens, failed = s.page.driver.Listens(ctx, node.object, listeners) })
	}
	if react {
		pending, err := node.reactPending(ctx)
		if err != nil || pending {
			both.Wait()
			return retryPause, false, err
		}
	}
	both.Wait()
	switch {
	case failed != nil:
		return 0, false, s.page.driverError(failed)
	case !needsListener || listens:
		return 0, over, nil
	}
	return min(time.Duration(r.LeftMS)*time.Millisecond, 2*retryPause), false, nil
}

// items returns the elements of an array.
func (h *handle) items(ctx context.Context) ([]*handle, error) {
	properties, err := h.ctx.js.Properties(ctx, h.object)
	if err != nil {
		return nil, h.frame().page.driverError(err)
	}
	var list []*handle
	for _, item := range properties {
		if strings.Trim(item.Name, "0123456789") == "" && item.Value.Object != nil {
			list = append(list, &handle{ctx: h.ctx, object: *item.Value.Object})
		}
	}
	return list, nil
}

// handles returns every element that matches now, for Mask.
func (l *Locator) handles(ctx context.Context) ([]*handle, error) {
	var found []*handle
	err := attempts{op: "mask", locator: l, instant: true}.run(ctx, func(ctx context.Context, s *spot) error {
		a, err := s.frame.adapter(ctx)
		if err != nil {
			return err
		}
		list, err := a.callHandle(ctx, injected.Function(injected.Elements), s.selector)
		if thrown, ok := errors.AsType[*scriptError](err); ok {
			return &obstacle{kind: ErrInvalid, reason: thrown.Message}
		}
		if err != nil || list == nil {
			return err
		}
		defer list.release()
		found, err = list.items(ctx)
		return err
	})
	if noFrame(err) {
		return nil, nil
	}
	return found, err
}

// noFrame reports whether an instant attempt failed only because an iframe on the
// way is not there, or has no document: then nothing matches. A page that computes is another
// matter: who asks it waits.
func noFrame(err error) bool { return errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotReady) }
