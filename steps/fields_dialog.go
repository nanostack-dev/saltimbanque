package steps

import (
	"context"

	"github.com/nanostack-dev/saltimbanque"
	"gopkg.in/yaml.v3"
)

// The option dialog.

var dialogFields = []field[Step]{
	{
		name: "dialog", doc: "The step opens a dialog: accept it, dismiss it, or accept a prompt with a text. After dismiss, the page also stays when it asks whether to leave it.",
		schema: object{"oneOf": []object{
			{"enum": []string{"accept", "dismiss"}},
			{
				"type": "object", "additionalProperties": false, "required": []string{"accept"},
				"properties": object{"accept": object{"type": []string{"string", "number"}}},
			},
		}},
		templates: true,
		set:       func(d *decoder, n *yaml.Node, path string, s *Step) { s.Dialog = d.answer(n, path) },
		get:       func(s *Step) any { return deref(s.Dialog) },
		rewrite: func(r *rewriter, s *Step) {
			if s.Dialog != nil {
				answer := *s.Dialog
				r.pointer(&answer.Text)
				s.Dialog = &answer
			}
		},
		check: func(v *validator, path string, s *Step) {
			if s.Dialog.Text == nil {
				return
			}
			if !s.Dialog.Accept {
				v.report(path, "only accept takes a text")
			}
			v.templates(path, *s.Dialog.Text)
		},
	},
}

// options returns those of a verb.
func (v Verb) options() []string { return specOf(v, "").options }

// awaitedDialog is what the step that runs says about dialogs. The first dialog is the one
// that it means.
type awaitedDialog struct {
	answer Answer
	opened chan struct{} // closed by the first one

	// Guarded by runner.mu.
	taken  bool // the first one was there
	stayed bool // the page asked whether to leave it, and it was dismissed
}

// withDialog runs action and waits for the dialog that it must open, if the step names one.
func (r *runner) withDialog(a *action, run func(context.Context) error) func(context.Context) error {
	if a.Dialog == nil {
		return run
	}
	return func(ctx context.Context) error {
		awaited := &awaitedDialog{answer: *a.Dialog, opened: make(chan struct{})}
		r.setAwaited(awaited)
		defer r.setAwaited(nil)
		if err := run(ctx); err != nil {
			return err
		}
		select {
		case <-awaited.opened:
			return nil
		case <-ctx.Done():
			verb := string(a.Verb())
			return &saltimbanque.Error{Op: verb, Kind: saltimbanque.ErrExpectation, Reason: "the " + verb + " opened no dialog", Err: ctx.Err()}
		}
	}
}

func (r *runner) setAwaited(d *awaitedDialog) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.awaited = d
}

// refusedToLeave reports whether the page stays because the step wanted that.
func (r *runner) refusedToLeave() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.awaited != nil && r.awaited.stayed
}

// answerDialog runs on a goroutine of the engine and must not block.
func (r *runner) answerDialog(d dialog) (err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	leaving := d.Type() == "beforeunload"
	awaited := r.awaited
	stays := leaving && awaited != nil && !awaited.answer.Accept
	if stays {
		awaited.stayed = true
	}
	// Nobody can type into the question whether to leave.
	if awaited != nil && !awaited.taken && (!leaving || awaited.answer.Text == nil) {
		awaited.taken = true // the next dialog of the same step is not declared
		switch {
		case !awaited.answer.Accept:
			err = d.Dismiss()
		case awaited.answer.Text != nil:
			err = d.Accept(*awaited.answer.Text)
		default:
			err = d.Accept()
		}
		close(awaited.opened)
		return err
	}
	seen := Dialog{Step: r.cause, Type: d.Type(), Answer: "dismissed"}
	if leaving && !stays {
		seen.Answer = "accepted"
		err = d.Accept()
	} else {
		err = d.Dismiss()
	}
	if len(r.dialogs) == maxKept {
		r.leftDialogs++
		return err
	}
	seen.Message = r.short(d.Message(), maxShown)
	r.dialogs = append(r.dialogs, seen)
	return err
}
