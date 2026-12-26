package saltimbanque

import (
	"context"
	"fmt"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Dialog is an alert, confirm, prompt or beforeunload dialog. See Page.OnDialog and
// Page.Dialog.
//
//saltimbanquetest:wrap
type Dialog struct{ dialogState }

type dialogState struct {
	page   *Page
	opened driver.DialogOpened

	// Guarded by browserState.mu.
	answered bool
	closed   bool // also when nobody has answered: the page can go away
}

// onDialogOpened always leads to an answer: scripts and input of the page wait
// until the dialog is closed. browserState.mu is held.
func (p *Page) onDialogOpened(e driver.DialogOpened) {
	d := &Dialog{dialogState{page: p, opened: e}}
	p.dialog = d
	p.dialogs[e.ID] = d
	p.dialogSeq++
	p.traceDialog(d)
	if !p.held && len(p.asking) == 0 && !p.on.dialog.heard() && !p.context.on.dialog.heard() {
		_ = d.answerLocked(e.Type == "beforeunload", "") // nobody has answered before
		return
	}
	var first *hook[func(*Dialog) error]
	if len(p.asking) > 0 {
		first, p.asking = p.asking[0], p.asking[1:]
	}
	// Not in the queue of the other functions: one of those can be waiting for a
	// script that this dialog blocks.
	go p.askAbout(d, first)
}

// askAbout asks one function after the other until one has answered. first is that of
// Page.Dialog, or nil.
func (p *Page) askAbout(d *Dialog, first *hook[func(*Dialog) error]) {
	// The functions that a new page will have are not there yet. But when one of OnPage uses
	// the page, it has added them, and it needs an answer to go on, also when nobody listens.
	// A page that is not ready meets no function before the answer.
	_ = p.await(context.Background(), func() bool {
		return !p.held || first != nil || p.on.dialog.heard() || p.used || !p.readyDone
	})
	mu := &p.browser.mu
	var hooks []*hook[func(*Dialog) error]
	if first != nil {
		hooks = append(hooks, first)
	}
	mu.Lock()
	hooks = append(hooks, p.on.dialog.hooks...)
	hooks = append(hooks, p.context.on.dialog.hooks...)
	mu.Unlock()
	asked := false
	defer func() { d.settle(!asked && d.Type() == "beforeunload") }() // also when one ends the goroutine
	for _, h := range hooks {
		mu.Lock()
		over := d.answered || d.closed
		mu.Unlock()
		if over || h.stopped.Load() {
			continue
		}
		asked = true
		if err := h.call(d); err != nil {
			p.remark(fmt.Sprintf("the function for the dialog %q failed: %v", d.Message(), err))
		}
	}
}

// settle answers a dialog that nobody has answered.
func (d *Dialog) settle(accept bool) {
	d.page.browser.mu.Lock()
	defer d.page.browser.mu.Unlock()
	if d.answerLocked(accept, "") == nil {
		d.page.notify()
	}
}

func (d *Dialog) answer(op string, accept bool, text string) error {
	d.page.browser.mu.Lock()
	err := d.answerLocked(accept, text)
	d.page.notify()
	d.page.browser.mu.Unlock()
	if err != nil {
		return d.page.fail(op, "", nil, "", err)
	}
	return nil
}

var (
	errAnswered     = fmt.Errorf("%w: the dialog is answered already", ErrInvalid)
	errDialogClosed = fmt.Errorf("%w: the dialog is gone", ErrClosed)
)

func (d *Dialog) answerLocked(accept bool, text string) error {
	p := d.page
	switch {
	case d.answered:
		return errAnswered
	case d.closed:
		return errDialogClosed
	}
	d.answered = true
	p.driver.AnswerDialog(d.opened.ID, accept, text)
	if p.dialog == d {
		p.dialog = nil
	}
	if d.opened.Type == "beforeunload" && !accept {
		// The browser sends no event for a navigation that the user refused.
		const refusal = "the page refused to be left (beforeunload dialog)"
		if p.main.pending != nil {
			p.main.abort("", refusal, false)
		} else { // no request yet, but Reload and GoBack wait
			p.main.emit(navigation{url: p.main.url, err: refusal, canceled: true})
		}
		p.refused = true
	}
	return nil
}

// awaitRefusal waits until the browser has ended the navigation, or the close, that a dialog
// refused. Until then it drops the next one, and the event that the dialog is closed is too early.
func (p *Page) awaitRefusal(ctx context.Context) error {
	mu := &p.browser.mu
	mu.Lock()
	refused := p.refused
	p.refused = false
	mu.Unlock()
	if !refused {
		return nil
	}
	return p.driverError(p.driver.Settle(ctx))
}

func (p *Page) onDialogClosed(id driver.DialogID) {
	d := p.dialogs[id]
	if d == nil {
		return
	}
	delete(p.dialogs, id)
	d.closed = true
	if p.dialog == d {
		p.dialog = nil
	}
	publish(p, &p.on.dialogClosed, &p.context.on.dialogClosed, dialogCalls, 0, d)
}

// Dialog runs action, gives the dialog that it opens to answer, and returns it. answer
// calls Accept or Dismiss; without a call, or with a nil answer, the dialog is dismissed.
// answer is asked before the functions of OnDialog. It fails with ErrExpectation when no
// dialog came in time.
func (p *Page) Dialog(ctx context.Context, action func(context.Context) error, answer func(*Dialog) error) (d *Dialog, err error) {
	const op = "dialog"
	err = p.around(ctx, op, "", func(ctx context.Context) error {
		d, err = p.awaitDialog(ctx, op, action, answer)
		return err
	})
	return d, err
}

func (p *Page) awaitDialog(ctx context.Context, op string, action func(context.Context) error, answer func(*Dialog) error) (*Dialog, error) {
	type result struct {
		dialog *Dialog
		err    error
	}
	opened, answered := make(chan struct{}), make(chan result, 1)
	ask := &hook[func(*Dialog) error]{call: func(d *Dialog) error {
		close(opened)
		r := result{dialog: d}
		defer func() {
			d.settle(false)
			answered <- r
		}()
		if answer != nil {
			r.err = errNoReturn
			r.err = answer(d)
		}
		return nil
	}}
	mu := &p.browser.mu
	mu.Lock()
	gone := p.gone
	p.asking = append(p.asking, ask)
	mu.Unlock()
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		p.asking = without(p.asking, ask)
	}()
	if gone != nil {
		return nil, p.fail(op, "", nil, "", gone)
	}
	done := func(r result) (*Dialog, error) {
		if r.err != nil {
			return nil, p.fail(op, "", nil, "the function that answers failed: "+r.err.Error(), r.err)
		}
		return r.dialog, nil
	}
	if err := action(ctx); err != nil {
		select {
		case r := <-answered:
			if r.err != nil { // a page without its answer explains why the action failed
				return done(r)
			}
		default:
		}
		return nil, err
	}
	select {
	case r := <-answered:
		return done(r)
	case <-p.goneCh:
		return nil, p.fail(op, "", nil, "", p.goneOr(errPageClosed))
	case <-ctx.Done():
	}
	select {
	case <-opened:
		return nil, p.fail(op, "", nil, "the function that answers did not return", ctx.Err())
	default:
		return nil, p.fail(op, "", ErrExpectation, "the action did not open a dialog", ctx.Err())
	}
}

// Page returns the page that the dialog belongs to.
func (d *Dialog) Page() *Page { return d.page }

// Type returns "alert", "confirm", "prompt" or "beforeunload".
func (d *Dialog) Type() string { return d.opened.Type }

// Message returns the text of the dialog.
func (d *Dialog) Message() string { return d.opened.Text }

// DefaultValue returns the text that a prompt starts with.
func (d *Dialog) DefaultValue() string { return d.opened.Default }

// Accept confirms the dialog; text answers a prompt. Without text, a prompt gets its
// default value. It fails with ErrInvalid when the dialog is answered already, and with
// ErrClosed when it is gone.
func (d *Dialog) Accept(text ...string) error {
	answer := d.opened.Default
	if len(text) > 0 {
		answer = text[0]
	}
	return d.answer("accept the dialog", true, answer)
}

// Dismiss cancels the dialog. It fails like Accept.
func (d *Dialog) Dismiss() error { return d.answer("dismiss the dialog", false, "") }
