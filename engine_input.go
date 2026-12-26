package saltimbanque

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

var modifierBits = map[string]driver.Modifiers{"Alt": driver.Alt, "Control": driver.Control, "Meta": driver.Meta, "Shift": driver.Shift}

var buttonBits = map[string]driver.Buttons{"left": driver.Left, "right": driver.Right, "middle": driver.Middle}

// inputState is what the browser believes about the hands of the user. The owner
// of turn may touch it, and only the owner sends input.
type inputState struct {
	turn      turn
	modifiers driver.Modifiers
	at        point
	buttons   []driver.Buttons // pressed, in order
	keys      []*key           // pressed, in order, with the modifiers
}

// event returns an event with the state of the hands as it is.
func (s *inputState) event(kind driver.InputKind) driver.InputEvent {
	e := driver.InputEvent{Kind: kind, At: driver.Point(s.at), Modifiers: s.modifiers}
	for _, b := range s.buttons {
		e.Buttons |= b
	}
	return e
}

func (s *inputState) press(button driver.Buttons, count int) driver.InputEvent {
	s.buttons = append(s.buttons, button)
	e := s.event(driver.MouseDown)
	e.Button, e.Clicks = button, count
	return e
}

func (s *inputState) release(button driver.Buttons, count int) driver.InputEvent {
	s.buttons = slices.DeleteFunc(s.buttons, func(b driver.Buttons) bool { return b == button })
	e := s.event(driver.MouseUp)
	e.Button, e.Clicks = button, count
	return e
}

// withInput runs fn as the only sender of input. When fn fails, everything that is
// still pressed is released, so that the next step starts clean.
func (p *Page) withInput(ctx context.Context, fn func(s *inputState) error) error {
	if err := p.input.turn.take(ctx); err != nil {
		return err
	}
	defer p.input.turn.give()
	if err := ctx.Err(); err != nil {
		return err // nothing may happen in the page after the deadline
	}
	runHook(p.hooks.beforeInput)
	err := fn(&p.input)
	if err != nil && !errors.Is(err, errNotRouted) { // then nothing was sent
		p.releaseLocked(&p.input)
	}
	return err
}

// releaseInput lets go of all buttons and modifiers. It works after the end of a
// step's context and does not wait for the page.
func (p *Page) releaseInput() {
	ctx, cancel := context.WithTimeout(context.Background(), closeLimit)
	defer cancel()
	if p.input.turn.take(ctx) == nil {
		p.releaseLocked(&p.input)
		p.input.turn.give()
	}
}

func (p *Page) releaseLocked(s *inputState) {
	var events []driver.InputEvent
	for _, b := range slices.Clone(s.buttons) {
		events = append(events, s.release(b, 1))
	}
	for _, k := range slices.Backward(slices.Clone(s.keys)) {
		events = append(events, s.keyUp(k))
	}
	p.driver.LetGo(events...)
}

// dispatch sends events. target is the frame under the pointer, or nil.
func (p *Page) dispatch(ctx context.Context, target *Frame, events ...driver.InputEvent) error {
	id := driver.FrameID("")
	if target != nil {
		id = target.currentID()
	}
	return p.driverError(p.driver.Dispatch(ctx, id, events...))
}

func findButton(name string) (driver.Buttons, error) {
	if b := buttonBits[name]; b != 0 {
		return b, nil
	}
	return 0, fmt.Errorf("%w: unknown mouse button %q", ErrInvalid, name)
}

// clickAt moves to a point of the main viewport and clicks. The events are written
// together, which leaves the page no idle moment between move and press, and the
// release is always sent. It returns when the page has handled all of them: only
// then read a verdict. f is the frame of the target, or nil. After errNotRouted
// nothing was pressed: measure and try again. delay splits the events: it passes with the
// button down, and between two clicks.
func (p *Page) clickAt(ctx context.Context, f *Frame, at point, button string, count int, delay time.Duration) error {
	b, err := findButton(button)
	if err != nil {
		return err
	}
	return p.withInput(ctx, func(s *inputState) error {
		s.at = at
		if delay > 0 {
			return p.clickSlowly(ctx, f, s, b, count, delay)
		}
		events := []driver.InputEvent{s.event(driver.MouseMove)}
		for n := 1; n <= max(count, 1); n++ {
			events = append(events, s.press(b, n), s.release(b, n))
		}
		return p.dispatch(ctx, f, events...)
	})
}

func (p *Page) clickSlowly(ctx context.Context, f *Frame, s *inputState, b driver.Buttons, count int, delay time.Duration) error {
	err := p.dispatch(ctx, f, s.event(driver.MouseMove), s.press(b, 1))
	if err != nil {
		return err
	}
	for n := 1; ; n++ {
		if err = linger(ctx, delay); err == nil {
			err = p.dispatch(ctx, nil, s.release(b, n))
		}
		if err == nil && n >= count {
			return nil
		}
		if err == nil {
			err = linger(ctx, delay)
		}
		if err == nil {
			err = p.dispatch(ctx, nil, s.press(b, n+1))
		}
		if err != nil {
			return &sentError{Err: err}
		}
	}
}

// pressAt presses and releases a button without moving the mouse first. n is the
// number of the click in a double or triple click.
func (p *Page) pressAt(ctx context.Context, at point, button string, n int, delay time.Duration) error {
	return p.withInput(ctx, func(s *inputState) error {
		s.at = at
		if delay == 0 {
			return p.dispatch(ctx, nil, s.press(buttonBits[button], n), s.release(buttonBits[button], n))
		}
		err := linger(ctx, delay)
		if err == nil {
			err = p.dispatch(ctx, nil, s.press(buttonBits[button], n))
		}
		if err == nil {
			err = linger(ctx, delay)
		}
		if err == nil {
			err = p.dispatch(ctx, nil, s.release(buttonBits[button], n))
		}
		if err != nil {
			return &sentError{Err: err} // the click before it
		}
		return nil
	})
}

// tapAt touches a point of the main viewport with one finger. The mouse stays where it is.
// f is the frame of the target, or nil: for that and for errNotRouted see clickAt.
func (p *Page) tapAt(ctx context.Context, f *Frame, at point) error {
	return p.withInput(ctx, func(s *inputState) error {
		e := s.event(driver.TouchTap)
		e.At = driver.Point(at)
		return p.dispatch(ctx, f, e)
	})
}

// freeFinger makes the browser forget the finger of a tap whose document has left, see free in
// adapter.js. The page sees nothing of it.
func (p *Page) freeFinger(ctx context.Context, f *Frame, at point) error {
	p.browser.mu.Lock()
	root := f.viewportRoot()
	p.browser.mu.Unlock()
	if root == nil {
		return errContextLost
	}
	a, err := root.adapter(ctx)
	if err != nil {
		return err
	}
	var r injected.Result
	if err := a.ask(ctx, injected.Free, injected.FreeArgs{On: true}, &r); err != nil {
		return err
	}
	err = p.withInput(ctx, func(s *inputState) error {
		e := s.event(driver.TouchSwipe)
		e.At, e.DeltaY = driver.Point(at), -40 // more than a finger that only trembles
		return p.dispatch(ctx, root, e)
	})
	return cmp.Or(err, a.ask(ctx, injected.Free, injected.FreeArgs{}, &r))
}

// moveMouse moves the pointer. With the left button down it can start and continue
// a native drag. f is the frame of the target, or nil. For errNotRouted see clickAt.
func (p *Page) moveMouse(ctx context.Context, f *Frame, to point) error {
	return p.withInput(ctx, func(s *inputState) error {
		s.at = to
		if p.driver.Dragging() || len(s.buttons) > 0 {
			f = nil // the frame of the press gets the moves
		}
		return p.dispatch(ctx, f, s.event(driver.MouseMove))
	})
}

// pressMouse presses a button at the position of the pointer.
func (p *Page) pressMouse(ctx context.Context, button string, count int) error {
	b, err := findButton(button)
	if err != nil {
		return err
	}
	return p.withInput(ctx, func(s *inputState) error {
		if p.driver.Dragging() {
			return nil
		}
		return p.dispatch(ctx, nil, s.press(b, count))
	})
}

// releaseMouse releases a button, and drops what is being dragged.
func (p *Page) releaseMouse(ctx context.Context, button string, count int) error {
	b, err := findButton(button)
	if err != nil {
		return err
	}
	return p.withInput(ctx, func(s *inputState) error {
		up := s.release(b, count)
		if p.driver.Dragging() {
			s.buttons = nil
		}
		return p.dispatch(ctx, nil, up)
	})
}

func (p *Page) wheel(ctx context.Context, dx, dy float64) error {
	return p.withInput(ctx, func(s *inputState) error {
		e := s.event(driver.Wheel)
		e.DeltaX, e.DeltaY = dx, dy
		return p.dispatch(ctx, nil, e)
	})
}

func findKey(name string) (*key, error) {
	if name == "ControlOrMeta" {
		name = "Control"
		if isDarwin {
			name = "Meta"
		}
	}
	if k := keyboardLayout[name]; k != nil {
		return k, nil
	}
	return nil, fmt.Errorf("%w: unknown key %q", ErrInvalid, name)
}

// findKeys returns the keys of a chord.
func findKeys(chord string) ([]*key, error) {
	var keys []*key
	for _, name := range splitChord(chord) {
		k, err := findKey(name)
		if err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, nil
}

// current returns the key as the pressed modifiers change it.
func (s *inputState) current(k *key) driver.Key {
	now := *k
	if s.modifiers&driver.Shift != 0 && k.shifted != nil {
		now = *k.shifted
	}
	if s.modifiers&^driver.Shift != 0 {
		now.text = "" // a shortcut types nothing
	}
	return driver.Key{Name: now.key, Code: now.code, Text: now.text, WindowsCode: now.plainCode, Location: now.location}
}

func (s *inputState) keyDown(k *key) driver.InputEvent {
	now := s.current(k)
	now.Repeat = slices.ContainsFunc(s.keys, k.isSame)
	if !now.Repeat {
		s.keys = append(s.keys, k)
	}
	s.modifiers |= modifierBits[now.Name]
	e := s.event(driver.KeyDown)
	e.Key = now
	return e
}

// isSame compares keys, not what they type: a and A are the same one.
func (k *key) isSame(other *key) bool { return k.code == other.code }

func (s *inputState) keyUp(k *key) driver.InputEvent {
	now := s.current(k)
	s.keys = slices.DeleteFunc(s.keys, k.isSame)
	s.modifiers &^= modifierBits[now.Name]
	e := s.event(driver.KeyUp)
	e.Key = now
	return e
}

// pressKeys presses a key or a chord such as "Control+Shift+KeyA" in the element
// that has the focus. The releases are always sent. delay passes before them.
func (p *Page) pressKeys(ctx context.Context, chord string, delay time.Duration) error {
	keys, err := findKeys(chord)
	if err != nil {
		return err
	}
	return p.withInput(ctx, func(s *inputState) error {
		if p.driver.Dragging() && keys[len(keys)-1].code == "Escape" {
			return p.driverError(p.driver.CancelDrag(ctx)) // the button stays down
		}
		return p.chord(ctx, s, keys, delay)
	})
}

func (p *Page) chord(ctx context.Context, s *inputState, keys []*key, delay time.Duration) error {
	events := make([]driver.InputEvent, 0, 2*len(keys))
	for _, k := range keys {
		events = append(events, s.keyDown(k))
	}
	if delay > 0 {
		if err := p.dispatch(ctx, nil, events...); err != nil {
			return err
		}
		if err := linger(ctx, delay); err != nil {
			return err
		}
		events = events[:0]
	}
	for _, k := range slices.Backward(keys) {
		events = append(events, s.keyUp(k))
	}
	return p.dispatch(ctx, nil, events...)
}

// keyDown presses a key until keyUp.
func (p *Page) keyDown(ctx context.Context, name string) error {
	k, err := findKey(name)
	if err != nil {
		return err
	}
	return p.withInput(ctx, func(s *inputState) error {
		if p.driver.Dragging() && k.code == "Escape" {
			return p.driverError(p.driver.CancelDrag(ctx))
		}
		return p.dispatch(ctx, nil, s.keyDown(k))
	})
}

func (p *Page) keyUp(ctx context.Context, name string) error {
	k, err := findKey(name)
	if err != nil {
		return err
	}
	return p.withInput(ctx, func(s *inputState) error { return p.dispatch(ctx, nil, s.keyUp(k)) })
}

func (s *inputState) insert(text string) driver.InputEvent {
	e := s.event(driver.InsertText)
	e.Text = text
	return e
}

// typeText types each character: as a key when the keyboard has it, else as text.
func (p *Page) typeText(ctx context.Context, text string, delay time.Duration) error {
	return p.withInput(ctx, func(s *inputState) error {
		for _, r := range strings.ReplaceAll(text, "\r\n", "\n") {
			var err error
			if k := keyboardLayout[string(r)]; k != nil {
				err = p.chord(ctx, s, []*key{k}, delay)
			} else if err = linger(ctx, delay); err == nil {
				err = p.dispatch(ctx, nil, s.insert(string(r)))
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// insertText puts text at the caret of the focused element, as a paste does,
// without key events. Check the focus first.
func (p *Page) insertText(ctx context.Context, text string) error {
	runHook(p.hooks.beforeText)
	defer runHook(p.hooks.afterText)
	return p.withInput(ctx, func(s *inputState) error { return p.dispatch(ctx, nil, s.insert(text)) })
}

func findModifiers(names []string) ([]*key, error) {
	var keys []*key
	for _, name := range names {
		k, err := findKey(name)
		if err != nil || modifierBits[k.key] == 0 {
			return nil, fmt.Errorf("%w: unknown modifier %q", ErrInvalid, name)
		}
		keys = append(keys, k)
	}
	return keys, nil
}

// withModifiers holds exactly these modifiers while fn runs, for example around
// clickAt. Names are Alt, Control, Meta, Shift and ControlOrMeta. Those that the keyboard
// held before are down again afterwards, in every case.
func (p *Page) withModifiers(ctx context.Context, names []string, fn func() error) error {
	if len(names) == 0 {
		return fn()
	}
	keys, err := findModifiers(names)
	if err != nil {
		return err
	}
	var before []*key
	err = p.withInput(ctx, func(s *inputState) error {
		before = slices.DeleteFunc(slices.Clone(s.keys), func(k *key) bool { return modifierBits[k.key] == 0 })
		return p.dispatch(ctx, nil, s.turnTo(keys)...)
	})
	if err != nil {
		return err
	}
	err = fn()
	if err == nil {
		// The step is done, so its page may be gone: an error here is not one of the step.
		_ = p.withInput(ctx, func(s *inputState) error { return p.dispatch(ctx, nil, s.turnTo(before)...) })
	}
	p.letGoTo(before) //nolint:contextcheck // whatever happens
	return err
}

// letGoTo is turnTo without a wait, also after the end of a step's context.
func (p *Page) letGoTo(modifiers []*key) {
	ctx, cancel := context.WithTimeout(context.Background(), closeLimit)
	defer cancel()
	if p.input.turn.take(ctx) == nil {
		if events := p.input.turnTo(modifiers); len(events) > 0 {
			p.driver.LetGo(events...)
		}
		p.input.turn.give()
	}
}

// turnTo returns the events after which exactly these modifiers are down.
func (s *inputState) turnTo(modifiers []*key) []driver.InputEvent {
	var want driver.Modifiers
	for _, k := range modifiers {
		want |= modifierBits[k.key]
	}
	var events []driver.InputEvent
	for _, k := range slices.Backward(slices.Clone(s.keys)) {
		if modifierBits[k.key]&^want != 0 {
			events = append(events, s.keyUp(k))
		}
	}
	for _, k := range modifiers {
		if modifierBits[k.key]&^s.modifiers != 0 {
			events = append(events, s.keyDown(k))
		}
	}
	return events
}

// frameLimit bounds a helper script that runs in every frame.
const frameLimit = 2 * time.Second

type frameResult struct {
	frame *Frame
	value json.RawMessage
	err   error
}

// evalInFrames calls a function in the isolated world of every frame that can
// answer now. Frames that load, and frames that do not answer in time, are left out.
func (p *Page) evalInFrames(ctx context.Context, fn string, args ...any) []frameResult {
	return p.inFrames(ctx, false, func(ctx context.Context, x *execContext) (driver.Value, error) {
		return x.callFunction(ctx, nil, fn, false, args)
	})
}

// utilityWorlds returns the isolated worlds that can answer now. loading includes those
// of frames that load.
func (p *Page) utilityWorlds(loading bool) []*execContext {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	if p.dialog != nil {
		return nil
	}
	var worlds []*execContext
	for _, f := range p.main.subtree() {
		if x := f.worlds[utilityWorld]; x != nil && (loading || f.pending == nil) {
			worlds = append(worlds, x)
		}
	}
	return worlds
}

// inFrames is evalInFrames for any call. loading includes the frames that load, which
// still show their old document.
func (p *Page) inFrames(ctx context.Context, loading bool, run func(context.Context, *execContext) (driver.Value, error)) []frameResult {
	ctx, cancel := context.WithTimeout(ctx, frameLimit)
	defer cancel()
	worlds := p.utilityWorlds(loading)
	results := make(chan frameResult, len(worlds))
	for _, x := range worlds {
		go func() {
			r := frameResult{frame: x.frame}
			var v driver.Value
			v, r.err = run(ctx, x)
			r.value = v.JSON
			results <- r
		}()
	}
	all := make([]frameResult, 0, len(worlds))
	for range worlds {
		if r := <-results; r.err == nil {
			all = append(all, r)
		}
	}
	return all
}
