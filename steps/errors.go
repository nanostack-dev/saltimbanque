package steps

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Problem is one mistake in a script.
type Problem struct {
	Path    string `json:"path,omitempty"`   // steps[2].within; steps count from 0
	Line    int    `json:"line,omitempty"`   // from 1; 0 when the script was not read from YAML
	Column  int    `json:"column,omitempty"` // from 1
	Message string `json:"message"`
}

func (p Problem) String() string {
	switch {
	case p.Line > 0:
		return fmt.Sprintf("%d:%d: %s", p.Line, p.Column, p.Message)
	case p.Path != "":
		return p.Path + ": " + p.Message
	}
	return p.Message
}

// Problems is the error of Parse and Validate: every mistake, in file order.
type Problems []Problem

func (p Problems) Error() string {
	lines := make([]string, len(p))
	for i := range p {
		lines[i] = p[i].String()
	}
	return strings.Join(lines, "\n")
}

func (p Problems) sorted() Problems {
	slices.SortStableFunc(p, func(a, b Problem) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
	})
	return slices.Compact(p)
}

// StepError says which step failed. It holds no secret.
type StepError struct {
	Index  int // from 0
	Verb   Verb
	Target string
	Name   string
	Err    error
}

func (e *StepError) Error() string {
	what := strings.TrimSpace(string(e.Verb) + " " + e.Target)
	if e.Name != "" {
		what = e.Name + ": " + what
	}
	return fmt.Sprintf("step %d (%s): %v", e.Index+1, what, e.Err)
}

func (e *StepError) Unwrap() error { return e.Err }

// ErrTimeout matches the error of a step that was running when the timeout_ms of
// the whole script ended. A step that reached its own limit does not match.
var ErrTimeout = errors.New("the script ran out of time")

// outOfTimeError adds ErrTimeout to an error and keeps its text.
type outOfTimeError struct{ err error }

func (e *outOfTimeError) Error() string   { return e.err.Error() }
func (e *outOfTimeError) Unwrap() []error { return []error{e.err, ErrTimeout} }
