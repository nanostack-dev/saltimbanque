package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// All input goes to the session of the page, also for iframes of other processes:
// the browser finds the target by coordinates and by focus.

// Dispatch writes the commands together and then waits for all answers.
func (p *Page) Dispatch(ctx context.Context, target driver.FrameID, events ...driver.InputEvent) error {
	if target != "" && p.remote(target) {
		if err := p.aim(ctx, target, events[0]); err != nil {
			return err
		}
	}
	if len(events) == 1 {
		switch e := events[0]; {
		case p.drag != nil && e.Kind == driver.MouseMove:
			return p.await(ctx, p.sendDrag("dragOver", e))
		case p.drag != nil && e.Kind == driver.MouseUp:
			drop := p.sendDrag("drop", e)
			p.drag = nil
			return p.await(ctx, drop)
		case e.Kind == driver.MouseMove && e.Buttons&driver.Left != 0:
			return p.moveAndDrag(ctx, e)
		case e.Kind == driver.TouchTap, e.Kind == driver.TouchSwipe:
			return p.tap(ctx, e)
		}
	}
	calls := make([]*cdp.Call, len(events))
	for i, e := range events {
		calls[i] = p.send(e)
	}
	err := p.await(ctx, calls...)
	if err != nil && slices.ContainsFunc(events, func(e driver.InputEvent) bool { return e.Kind == driver.MouseDown }) {
		return &driver.SentError{Err: err}
	}
	return err
}

func (p *Page) tap(ctx context.Context, e driver.InputEvent) error {
	touch := func(typ string, fingers ...params) *cdp.Call {
		return p.top.cdp.Start("Input.dispatchTouchEvent", params{"type": typ, "modifiers": e.Modifiers, "touchPoints": append([]params{}, fingers...)})
	}
	calls := []*cdp.Call{touch("touchStart", params{"x": e.At.X, "y": e.At.Y})}
	if e.Kind == driver.TouchSwipe {
		calls = append(calls, touch("touchMove", params{"x": e.At.X + e.DeltaX, "y": e.At.Y + e.DeltaY}))
	}
	if err := p.await(ctx, append(calls, touch("touchEnd"))...); err != nil {
		return &driver.SentError{Err: err}
	}
	return nil
}

// Dragging reports whether a native drag is under way.
func (p *Page) Dragging() bool { return p.drag != nil }

func (p *Page) CancelDrag(ctx context.Context) error {
	if p.drag == nil {
		return nil
	}
	return p.await(ctx, p.top.cdp.Start("Input.dispatchDragEvent", p.cancelDrag()))
}

func (p *Page) cancelDrag() params {
	p.drag = nil
	return params{"type": "dragCancel", "x": p.dragAt.X, "y": p.dragAt.Y, "data": params{"items": []any{}, "dragOperationsMask": 0xffff}}
}

// LetGo works after the end of a step and does not wait for the page.
func (p *Page) LetGo(events ...driver.InputEvent) {
	if p.drag != nil {
		p.top.cdp.Send("Input.dispatchDragEvent", p.cancelDrag(), nil)
	}
	for _, e := range events {
		method, args := command(e)
		p.top.cdp.Send(method, args, nil)
	}
}

func (p *Page) send(e driver.InputEvent) *cdp.Call { return p.top.cdp.Start(command(e)) }

// await returns when the page has handled the commands.
func (p *Page) await(ctx context.Context, calls ...*cdp.Call) error {
	var failure error
	for _, c := range calls {
		select {
		case r := <-c.Reply():
			if r.Err != nil && failure == nil {
				failure = translate(r.Err)
			}
		case <-ctx.Done():
			c.Cancel()
			failure = errors.Join(failure, ctx.Err())
		}
	}
	return failure
}

var buttonNames = map[driver.Buttons]string{driver.Left: "left", driver.Right: "right", driver.Middle: "middle"}

// command returns the command for an event. The sets of the driver have the bits of the
// protocol.
func command(e driver.InputEvent) (method string, args params) {
	switch e.Kind {
	case driver.InsertText:
		return "Input.insertText", params{"text": e.Text}
	case driver.KeyDown, driver.KeyUp:
		return "Input.dispatchKeyEvent", keyEvent(e)
	default:
		return "Input.dispatchMouseEvent", mouseEvent(e)
	}
}

func mouseEvent(e driver.InputEvent) params {
	args := params{"button": "none", "buttons": e.Buttons, "x": e.At.X, "y": e.At.Y, "modifiers": e.Modifiers}
	switch e.Kind {
	case driver.MouseMove:
		args["type"] = "mouseMoved"
	case driver.MouseDown:
		args["type"], args["button"], args["clickCount"] = "mousePressed", buttonNames[e.Button], e.Clicks
	case driver.MouseUp:
		args["type"], args["button"], args["clickCount"] = "mouseReleased", buttonNames[e.Button], e.Clicks
		return args
	case driver.Wheel:
		args["type"], args["deltaX"], args["deltaY"] = "mouseWheel", e.DeltaX, e.DeltaY
	}
	args["force"] = 0.0
	if e.Buttons != 0 {
		args["force"] = 0.5 // PointerEvent.pressure of a pressed button
	}
	return args
}

func keyEvent(e driver.InputEvent) params {
	k := e.Key
	args := params{
		"type": "keyUp", "modifiers": e.Modifiers, "windowsVirtualKeyCode": k.WindowsCode, "code": k.Code, "key": k.Name,
		"location": k.Location, "isKeypad": k.Location == 3,
	}
	if e.Kind == driver.KeyUp {
		return args
	}
	args["type"] = "rawKeyDown"
	if k.Repeat {
		args["autoRepeat"] = true
	}
	if k.Text != "" {
		args["type"], args["text"], args["unmodifiedText"] = "keyDown", k.Text, k.Text
	}
	if runtime.GOOS == "darwin" {
		if commands := macCommands[shortcut(e)]; commands != nil {
			args["commands"] = commands
		}
	}
	return args
}

// shortcut names a key with its modifiers, in the order of macCommands.
func shortcut(e driver.InputEvent) string {
	var parts []string
	for _, m := range []struct {
		key  driver.Modifiers
		name string
	}{{driver.Shift, "Shift"}, {driver.Control, "Control"}, {driver.Alt, "Alt"}, {driver.Meta, "Meta"}} {
		if e.Modifiers&m.key != 0 {
			parts = append(parts, m.name)
		}
	}
	return strings.Join(append(parts, e.Key.Code), "+")
}

const (
	// aimLimit bounds one attempt to reach an iframe with the pointer.
	aimLimit = time.Second
	// frameTime is about the time between two pictures.
	frameTime = 16 * time.Millisecond
	// frameLimit bounds a helper script that runs in every frame.
	frameLimit = 2 * time.Second
)

// countMovesJS counts the mouse moves that arrive in a document.
const countMovesJS = `function() {
	const moves = globalThis.__saltimbanqueMoves ??= { count: 0, listen: e => { if (e.isTrusted) moves.count++; } };
	window.addEventListener('mousemove', moves.listen, { capture: true, passive: true });
	return moves.count;
}`

// remote reports whether the frame lives in another process than the main frame.
func (p *Page) remote(id driver.FrameID) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessionOf(p.frames[id]) != p.top // isolatedWorld says that it is gone
}

// isolatedWorld returns the world of the document that the frame shows now. Without one the
// document that the caller has measured is gone.
func (p *Page) isolatedWorld(id driver.FrameID) (*World, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.frames[id]
	if f == nil {
		return nil, driver.ErrFrameGone
	}
	if w := f.worlds[driver.Utility]; w != nil {
		return w, nil
	}
	return nil, driver.ErrWorldEnded
}

// idleWorlds returns the isolated worlds that can answer now. A frame that waits for a new
// document answers late, and with an open dialog none answers.
func (p *Page) idleWorlds() []*World {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dialog != nil {
		return nil
	}
	var worlds []*World
	for _, f := range p.main.subtree() {
		if w := f.worlds[driver.Utility]; w != nil && f.loading == "" {
			worlds = append(worlds, w)
		}
	}
	return worlds
}

// aim makes sure that the pointer reaches an iframe that has its own process. The
// browser routes input there by the last picture it drew, which can be older than
// the scroll or the layout that the caller measured; a press would then go to the
// page around the iframe, unnoticed. It fails with ErrNotRouted when the iframe
// sees no move for a second. Nothing was pressed then: measure and try again.
func (p *Page) aim(ctx context.Context, f driver.FrameID, to driver.InputEvent) error {
	ctx, cancel := context.WithTimeoutCause(ctx, aimLimit, driver.ErrNotRouted)
	defer cancel()
	moves := func() (string, error) {
		w, err := p.isolatedWorld(f)
		if err != nil {
			return "", err
		}
		v, err := w.Call(ctx, driver.Call{Source: countMovesJS, Function: true})
		return string(v.JSON), err
	}
	to.Kind = driver.MouseMove
	for {
		before, err := moves()
		if err == nil {
			err = p.await(ctx, p.send(to))
		}
		var after string
		if err == nil {
			after, err = moves()
		}
		if err == nil && after != before {
			return nil
		}
		if err == nil {
			select {
			case <-time.After(frameTime):
				continue
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		return err
	}
}

// Adapted from Playwright's crDragDrop.ts: the frame that saw the move tells
// whether a dragstart followed that the page did not cancel. One that a script sends
// starts no drag of the browser, so no data would come.
const (
	watchDragJS = `function() {
		let started = Promise.resolve(false);
		let event = null;
		const onDrag = e => { if (e.isTrusted) event = e; };
		const onMove = () => {
			started = new Promise(done => {
				window.addEventListener('dragstart', onDrag, { capture: true });
				// A signal and not a timer, which never fires while the scripts of the page are off.
				AbortSignal.timeout(0).onabort = () => done(event ? !event.defaultPrevented : false);
			});
		};
		window.addEventListener('mousemove', onMove, { once: true, capture: true });
		globalThis.__saltimbanqueDrag = async () => {
			const result = await started;
			window.removeEventListener('mousemove', onMove, { capture: true });
			window.removeEventListener('dragstart', onDrag, { capture: true });
			delete globalThis.__saltimbanqueDrag;
			return result;
		};
	}`
	dragStartedJS = `function() { return globalThis.__saltimbanqueDrag ? globalThis.__saltimbanqueDrag() : false }`
)

// dragStarted takes the data of a drag that the browser has intercepted.
func (p *Page) dragStarted(data json.RawMessage) {
	select {
	case <-p.dragged:
	default:
	}
	p.dragged <- data
}

// moveAndDrag moves with the left button down. Chromium does not start a drag for
// synthetic input by itself: it hands over the data, and we send the events of the drag.
func (p *Page) moveAndDrag(ctx context.Context, e driver.InputEvent) error {
	select {
	case <-p.dragged:
	default:
	}
	p.inFrames(ctx, watchDragJS)
	move := mouseEvent(e)
	move["button"] = "left"
	err := p.await(ctx, p.top.cdp.Start("Input.setInterceptDrags", params{"enabled": true}), p.top.cdp.Start("Input.dispatchMouseEvent", move))
	if slices.Contains(p.inFrames(ctx, dragStartedJS), "true") && err == nil {
		select {
		case p.drag = <-p.dragged:
		case <-p.top.cdp.Done():
			err = translate(p.top.cdp.Err())
		case <-p.crash: // of an iframe
			err = driver.ErrCrashed
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	p.top.cdp.Send("Input.setInterceptDrags", params{"enabled": false}, nil)
	if err != nil || p.drag == nil {
		return err
	}
	return p.await(ctx, p.sendDrag("dragEnter", e))
}

func (p *Page) sendDrag(typ string, e driver.InputEvent) *cdp.Call {
	p.dragAt = e.At
	return p.top.cdp.Start("Input.dispatchDragEvent", params{"type": typ, "x": e.At.X, "y": e.At.Y, "data": p.drag, "modifiers": e.Modifiers})
}

// inFrames calls a function in every frame that can answer now, and returns the answers
// as JSON. Frames that do not answer in time are left out.
func (p *Page) inFrames(ctx context.Context, fn string) []string {
	ctx, cancel := context.WithTimeout(ctx, frameLimit)
	defer cancel()
	worlds := p.idleWorlds()
	results := make(chan string, len(worlds))
	for _, w := range worlds {
		go func() {
			v, _ := w.Call(ctx, driver.Call{Source: fn, Function: true}) // empty without an answer
			results <- string(v.JSON)
		}()
	}
	all := make([]string, len(worlds))
	for i := range all {
		all[i] = <-results
	}
	return all
}
