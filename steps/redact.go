package steps

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

// short redacts a text for the result and cuts it. The text is cut first, so its
// length costs nothing. It works also after the time of the step is over, so all calls of
// a run share one limit: with 100,000 secrets, each takes a second.
func (r *runner) short(text string, limit int) string {
	started := time.Now()
	defer func() { r.shortening.Add(int64(time.Since(started))) }()
	ctx, cancel := context.WithTimeout(context.Background(), shortLimit-time.Duration(r.shortening.Load()))
	defer cancel()
	return r.redact.Short(ctx, text, limit)
}

// hide keeps a secret out of the report and out of what the browser context writes.
func (r *runner) hide(secret string) {
	r.redact.Add(secret)
	r.root.hide(secret)
}

func (r *runner) holdsSecret(text string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), holdsLimit)
	defer cancel()
	return r.redact.Holds(ctx, text)
}

// cleanProblems hides the secrets in the mistakes of a script, which repeat what is written there.
func (r *runner) cleanProblems(err error) error {
	problems, ok := errors.AsType[Problems](err)
	if !ok || len(r.options.Secrets) == 0 {
		return err
	}
	clean := slices.Clone(problems)
	for i := range clean {
		clean[i].Path, clean[i].Message = r.short(clean[i].Path, maxReason), r.short(clean[i].Message, maxReason)
	}
	return clean
}

// cleanError carries only redacted text, but still matches the errors of package
// saltimbanque and context.
type cleanError struct {
	text   string
	causes []error
}

func (e *cleanError) Error() string   { return e.text }
func (e *cleanError) Unwrap() []error { return e.causes }

var kinds = []error{
	ErrPageError,
	saltimbanque.ErrNotFound, saltimbanque.ErrAmbiguous, saltimbanque.ErrNotReady, saltimbanque.ErrCovered, saltimbanque.ErrNavigation,
	saltimbanque.ErrExpectation, saltimbanque.ErrNotApplied, saltimbanque.ErrClosed, saltimbanque.ErrCrashed, saltimbanque.ErrInvalid,
	saltimbanque.ErrBlocked, saltimbanque.ErrUnsupported, saltimbanque.ErrVideoCut,
	saltimbanque.ErrVideoSecret, saltimbanque.ErrVideoTooLarge, exec.ErrNotFound, context.DeadlineExceeded, context.Canceled,
}

// clean gives err a new text and drops everything that may hold a secret.
func (r *runner) clean(err error, text string) error {
	out := &cleanError{text: r.short(text, maxReason)}
	for _, kind := range kinds {
		if errors.Is(err, kind) {
			out.causes = append(out.causes, kind)
		}
	}
	if engine, ok := errors.AsType[*saltimbanque.Error](err); ok {
		c := *engine
		// A pattern in the target can write a secret in a form that nobody recognises.
		// StepError has the target of the step.
		c.Target, c.URL = "", r.short(c.URL, maxShown)
		c.Reason, c.Note = r.short(c.Reason, maxReason), r.short(c.Note, maxReason)
		c.Matches = make([]string, len(engine.Matches))
		for i, m := range engine.Matches {
			c.Matches[i] = r.short(m, maxShown)
		}
		c.Err = nil
		for _, cause := range []error{context.DeadlineExceeded, context.Canceled} {
			if errors.Is(err, cause) {
				c.Err = cause
			}
		}
		out.causes = append(out.causes, &c)
	}
	return out
}
