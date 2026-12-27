package steps

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/bridge"
	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

// The errors of pages that fail a step, see FailOnPageErrors.
//
// What Chromium does, and TestPageErrorsInABrowser shows:
//   - A promise that is rejected becomes an error in a later task, up to 0.1 s after the click has
//     returned. So a step that acts waits for that task, or the next step gets the blame.
//   - It does not report the loop of a ResizeObserver, although the page gets an error event, and
//     nothing that fails in pagehide.

// ErrPageError matches the error of a step during which a page had an error that no script has
// caught, also when the step failed for a reason of its own.
var ErrPageError = errors.New("an uncaught error in the page")

const (
	maxErrors     = 1000    // different errors of one step
	maxErrorBytes = 4 << 20 // and their texts
	maxNamed      = 10      // that the reason of a failure lists

	turnLimit    = 500 * time.Millisecond // for the errors of an action that has just ended
	maxErrorText = 1 << 10                // bytes of one of them there
)

// pageErrors keeps what the pages have reported since the last look. It has a lock of its own,
// because the engine reports while it holds its lock, and runner.mu is held where the engine is
// called.
type pageErrors struct {
	mu    sync.Mutex
	list  []*pageError
	known map[pageErrorKey]*pageError
	bytes int
	left  int // different errors that are not kept
}

type pageErrorKey struct {
	page page
	text string // and its place
}

type pageError struct {
	bridge.PageError
	page  page
	text  string // on one line, as the report shows it
	times int
	note  string // why nobody knows whether it is allowed
}

// add runs while the engine holds its lock.
func (l *pageErrors) add(p page, e bridge.PageError) {
	l.mu.Lock()
	defer l.mu.Unlock()
	size := len(e.Name) + len(e.Message) + len(e.Stack) + len(e.URL)
	if size > maxErrorBytes {
		l.left++
		return
	}
	text := strings.Join(strings.Fields(e.Name), " ")
	if message := strings.Join(strings.Fields(e.Message), " "); text == "" || message != "" {
		text = strings.TrimPrefix(text+": "+message, ": ")
	}
	text = cmp.Or(text, "an error without a text") // such as throw ""
	key := pageErrorKey{p, fmt.Sprintf("%s\n%s\n%d:%d", text, e.URL, e.Line, e.Column)}
	size += len(text) + len(key.text)
	if known := l.known[key]; known != nil {
		known.times++
		return
	}
	if len(l.list) == maxErrors || l.bytes+size > maxErrorBytes {
		l.left++
		return
	}
	one := &pageError{PageError: e, page: p, text: text, times: 1}
	if l.known == nil {
		l.known = map[pageErrorKey]*pageError{}
	}
	l.known[key] = one
	l.list = append(l.list, one)
	l.bytes += size
}

func (l *pageErrors) take() (list []*pageError, left int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	list, left = l.list, l.left
	l.list, l.known, l.bytes, l.left = nil, nil, 0, 0
	return list, left
}

// watchPages begins to listen. Pages that were open before belong to somebody else, but not the
// page of the run.
func (r *runner) watchPages() {
	if r.script.FailOnPageErrors == nil {
		return
	}
	for _, p := range slices.Concat(r.root.siblings(), r.root.opening()) {
		if p != r.root {
			r.others = append(r.others, p)
		}
	}
	r.stops = append(r.stops, r.root.watchErrors(func(p page, e bridge.PageError) {
		if !slices.Contains(r.others, p) {
			r.errors.add(p, e)
		}
	}))
}

// uncaught returns the errors that came during a step and are not allowed. acts is true when the
// step can be the cause of some. After the last step it gives them the moment to come that a dialog
// or a page gets too.
func (r *runner) uncaught(ctx context.Context, acts, last bool) []*pageError {
	allow := r.script.FailOnPageErrors
	if allow == nil {
		return nil
	}
	switch {
	case last:
		select {
		case <-ctx.Done():
		case <-time.After(settleLimit): // the script of a page tells nobody when it is about to fail
		}
		r.awaitErrors(ctx, finishLimit)
	case acts: // or the next step gets the blame
		r.awaitErrors(ctx, turnLimit)
	}
	list, left := r.errors.take()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishLimit)
	defer cancel()
	list = slices.DeleteFunc(list, func(e *pageError) bool { return r.allows(ctx, allow.Allow, e) })
	if left > 0 {
		list = append(list, &pageError{page: r.root, times: left, text: "more different errors than can be compared with fail_on_page_errors"})
	}
	return list
}

func (r *runner) awaitErrors(ctx context.Context, limit time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for _, p := range r.root.siblings() {
		if !slices.Contains(r.others, p) && !p.closed() {
			p.awaitErrors(ctx)
		}
	}
}

func (r *runner) allows(ctx context.Context, list []Text, e *pageError) bool {
	for i := range list {
		t := &list[i]
		switch {
		case t.Is != "":
			if e.text == strings.Join(strings.Fields(t.Is), " ") {
				return true
			}
		case t.Contains != "":
			if strings.Contains(e.text, strings.Join(strings.Fields(t.Contains), " ")) {
				return true
			}
		default:
			at := e.page
			if at.closed() {
				at = r.root
			}
			found, err := at.finds(ctx, t.Matches, e.text)
			if found {
				return true
			}
			if err != nil {
				e.note = "; the pattern " + quote(t.Matches) + " could not be compared: " + err.Error()
			}
		}
	}
	return false
}

// keepErrors puts errors into the result, and returns the reason why the step failed. hidden
// leaves out their texts.
func (r *runner) keepErrors(step int, list []*pageError, hidden bool) string {
	lines := make([]string, 0, len(list))
	total := 0
	for _, e := range list {
		if hidden {
			e.text, e.Stack = redact.Mark+" (left out, because it can show the secret that the step reads)", ""
		}
		where := r.nameOf(e.page)
		total += e.times
		lines = append(lines, r.describe(e, where))
		if len(r.result.PageErrors) == maxKept {
			r.left.errors++
			continue
		}
		r.result.PageErrors = append(r.result.PageErrors, PageError{
			Step: step, Page: r.short(where, maxShown), Message: r.short(e.text, maxShown), Times: e.times,
			URL: r.short(e.URL, maxShown), Line: e.Line, Column: e.Column, Stack: r.short(e.Stack, maxShown),
		})
	}
	if len(lines) == 1 {
		return "an uncaught error in the page: " + lines[0]
	}
	text := fmt.Sprintf("%d uncaught errors in the page:", total)
	for _, line := range lines[:min(len(lines), maxNamed)] {
		text += "\n  - " + line
	}
	if more := len(lines) - maxNamed; more > 0 {
		text += fmt.Sprintf("\n  - and %d others", more)
	}
	return text
}

// describe writes "TypeError: x is null (https://shop.example/app.js:12:7)".
func (r *runner) describe(e *pageError, where string) string {
	text := r.short(e.text, maxErrorText)
	if e.URL != "" {
		text += fmt.Sprintf(" (%s:%d:%d)", r.short(e.URL, maxShown), e.Line, e.Column)
	}
	if where != "" {
		text += ", on page " + where
	}
	if e.times > 1 {
		text += fmt.Sprintf(", %d times", e.times)
	}
	return text + e.note
}

// nameOf returns the name that a step gave to the page, or else its address. The page of the run
// has none.
func (r *runner) nameOf(p page) string {
	if p == r.root {
		return ""
	}
	for name, named := range r.pages {
		if named == p {
			return name
		}
	}
	return cmp.Or(p.address(), "without an address")
}

func (e enginePage) watchErrors(fn func(page, bridge.PageError)) (stop func()) {
	return bridge.WatchErrors(e.p.Context(), func(p any, err bridge.PageError) { fn(enginePage{p.(*saltimbanque.Page)}, err) })
}

func (e enginePage) awaitErrors(ctx context.Context) { bridge.AwaitErrors(ctx, e.p) }

func (e enginePage) finds(ctx context.Context, pattern, text string) (bool, error) {
	return bridge.MatchText(ctx, e.p, pattern, text)
}
