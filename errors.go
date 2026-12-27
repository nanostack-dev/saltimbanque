package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Kinds of failure. Test for them with errors.Is.
var (
	ErrNotFound    = errors.New("no element matches")
	ErrAmbiguous   = errors.New("several elements match")
	ErrNotReady    = errors.New("element is not ready") // hidden, disabled, moving, read only
	ErrCovered     = errors.New("element is covered")   // another element would get the click
	ErrNavigation  = errors.New("navigation failed")
	ErrExpectation = errors.New("expectation not met")
	ErrNotApplied  = errors.New("the page did not keep the change") // fill, check, upload
	ErrClosed      = errors.New("page or browser is closed")
	ErrCrashed     = errors.New("page crashed")
	ErrInvalid     = errors.New("invalid argument")
	ErrBlocked     = errors.New("address is not allowed")
	ErrUnsupported = errors.New("not supported by the browser")

	// ErrVideoCut comes with a video that is saved all the same.
	ErrVideoCut = errors.New("the video is saved, but the last change of the page can be missing in it")
	// ErrVideoSecret says why there is no video: its pages can show a secret.
	ErrVideoSecret = errors.New("a video cannot cover a secret")
	// ErrVideoTooLarge says why there is no video: it has more bytes than the program allows.
	ErrVideoTooLarge = errors.New("the video is too large")
)

// Error says what failed, on which target and why. It never holds a value typed
// into a page.
type Error struct {
	Op     string // "click", "fill", "goto", "expect to be visible", ...
	Target string // the locator or URL, as the user wrote it
	Kind   error  // one of the Err values above
	Reason string // one sentence: "covered by <div class=\"cookie-banner\">"; details can follow on more lines
	URL    string // page URL when it failed
	// Matches lists the candidates of an ambiguous locator, or near matches of
	// one that found nothing, each written as a locator.
	Matches []string
	// Note tells of an earlier step that may be the cause: a click that reached
	// its element, but that the page turned into something else.
	Note string
	Err  error // underlying error; context.DeadlineExceeded when time ran out
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(e.Op)
	if e.Target != "" {
		fmt.Fprintf(&b, " %s", e.Target)
	}
	b.WriteString(": ")
	var details string
	switch {
	case e.Reason != "":
		reason, more, _ := strings.Cut(e.Reason, "\n")
		b.WriteString(reason)
		details = more
	case e.Kind != nil:
		b.WriteString(e.Kind.Error())
	}
	if errors.Is(e.Err, context.DeadlineExceeded) {
		b.WriteString(" (timed out)")
	} else if e.Err != nil && e.Reason == "" {
		fmt.Fprintf(&b, ": %v", e.Err)
	}
	if details != "" {
		b.WriteString("\n" + details)
	}
	for _, m := range e.Matches {
		fmt.Fprintf(&b, "\n  - %s", m)
	}
	if e.Note != "" {
		fmt.Fprintf(&b, "\n  note: %s", e.Note)
	}
	return b.String()
}

// Unwrap makes errors.Is match both the kind and the cause.
func (e *Error) Unwrap() []error {
	var errs []error
	if e.Kind != nil {
		errs = append(errs, e.Kind)
	}
	if e.Err != nil {
		errs = append(errs, e.Err)
	}
	return errs
}
