package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Tracing records what a context does, for Playwright's trace viewer. It costs nothing until
// Start.
//
//saltimbanquetest:wrap
type Tracing struct {
	context *BrowserContext

	mu  sync.Mutex
	now *traceRecording // nil when nothing is recorded
}

// Tracing returns the recorder of the context.
func (c *BrowserContext) Tracing() *Tracing { return &c.tracing }

type traceConfig struct {
	title     string
	noFilm    bool
	sources   bool
	snapshots []string // nil for the default
}

// TraceOption changes Tracing.Start, and TraceTitle also Tracing.StartChunk.
type TraceOption interface{ applyTrace(*traceConfig) }

type traceOption func(*traceConfig)

func (o traceOption) applyTrace(c *traceConfig) { o(c) }

// TraceTitle names the recording.
func TraceTitle(title string) TraceOption {
	return traceOption(func(c *traceConfig) { c.title = title })
}

// TraceScreenshots says whether the trace has the film strip: small pictures of the pages
// while they change. It has one by default.
func TraceScreenshots(v bool) TraceOption {
	return traceOption(func(c *traceConfig) { c.noFilm = !v })
}

// TraceSources adds the Go files that made the calls, so that the viewer shows them. Whoever
// gets the trace can read them.
func TraceSources() TraceOption {
	return traceOption(func(c *traceConfig) { c.sources = true })
}

// The kinds of TraceSnapshots.
const (
	snapshotDOM    = "dom"
	snapshotAria   = "aria"
	snapshotScreen = "screen"
)

// TraceSnapshots says what is kept of the page before and after each action: "dom", its
// document, which is the default, "aria", what assistive technology reads, and "screen", a
// picture. Without a kind there are none, and the trace is smaller and its actions are faster.
//
//	err := tracing.Start(ctx, saltimbanque.TraceSnapshots("dom", "screen"))
func TraceSnapshots(kinds ...string) TraceOption {
	return traceOption(func(c *traceConfig) { c.snapshots = append([]string{}, kinds...) })
}

// Start records the actions of the program and what the pages do, until Stop: documents,
// requests with their contents, messages of the console, errors and dialogs.
//
//	if err := page.Context().Tracing().Start(ctx); err != nil {
//		return err
//	}
//	_, err := page.Goto(ctx, "https://example.com")
//	return errors.Join(err, page.Context().Tracing().Stop(ctx, "trace.zip"))
//
// While it runs, each action takes longer, most of all on a page with a large document.
//
// The file has cookies, tokens and all else that the pages send and show, but not what
// AddSecrets and the option Secret name. The first time that the context gets to know a
// secret, the pictures so far are deleted, because it could be in them. From then on there is
// one after each action, with the secrets covered.
func (t *Tracing) Start(ctx context.Context, opts ...TraceOption) error {
	const op = "start the trace"
	c := t.context
	cfg := traceConfig{snapshots: []string{snapshotDOM}}
	for _, o := range opts {
		o.applyTrace(&cfg)
	}
	ctx, cancel := withDefaultTimeout(ctx, c.cfg.actionTimeout)
	defer cancel()
	r, err := t.begin(cfg)
	if err != nil {
		return c.fail(op, "", err)
	}
	if err := errors.Join(r.settleIn(ctx), c.told(ctx)); err != nil {
		return c.fail(op, "", errors.Join(err, t.drop(r)))
	}
	return nil
}

func (t *Tracing) begin(cfg traceConfig) (*traceRecording, error) {
	for _, kind := range cfg.snapshots {
		if known := []string{snapshotDOM, snapshotAria, snapshotScreen}; !slices.Contains(known, kind) {
			return nil, fmt.Errorf("%w: TraceSnapshots takes %s, not %q", ErrInvalid, strings.Join(known, ", "), kind)
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.now != nil {
		return nil, fmt.Errorf("%w: the context records a trace already: stop it first", ErrInvalid)
	}
	if t.context.Closed() {
		return nil, errContextClosed
	}
	r, err := t.context.newTrace(cfg)
	if err == nil {
		t.now = r
	}
	return r, err
}

// Stop ends the recording and writes it as a zip file, which opens in Playwright's viewer:
// https://trace.playwright.dev or "npx playwright show-trace". It makes the directories that
// are missing. An empty path drops the recording, if there is one. After StopChunk there is
// nothing to write, so the path has to be empty.
func (t *Tracing) Stop(ctx context.Context, path string) error {
	const op = "stop the trace"
	c := t.context
	ctx, cancel := withDefaultTimeout(ctx, c.cfg.actionTimeout)
	defer cancel()
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.now
	t.now = nil
	switch {
	case r == nil && path == "":
		return nil
	case r == nil:
		return c.fail(op, path, t.missing())
	}
	err := r.end(ctx, path)
	if err = errors.Join(err, r.drop()); err != nil {
		return c.fail(op, path, err)
	}
	return nil
}

// missing says why nothing is recorded.
func (t *Tracing) missing() error {
	if t.context.Closed() {
		return fmt.Errorf("%w: a trace ends with its context: stop it before you close the page or the context", ErrClosed)
	}
	return fmt.Errorf("%w: nothing is recorded: call Start first", ErrInvalid)
}

// StartChunk begins another file in a recording that Start has begun. What was recorded since
// the last StopChunk is dropped. A program that keeps one context for many tests gets a file
// for each of them:
//
//	if err := tracing.StartChunk(ctx, saltimbanque.TraceTitle("pay by card")); err != nil {
//		return err
//	}
//	err := payByCard(ctx, page)
//	return errors.Join(err, tracing.StopChunk(ctx, "card.zip"))
//
// It takes no option but TraceTitle: Start has said what is recorded.
func (t *Tracing) StartChunk(ctx context.Context, opts ...TraceOption) error {
	const op = "start a chunk of the trace"
	c := t.context
	var cfg traceConfig
	for _, o := range opts {
		o.applyTrace(&cfg)
	}
	ctx, cancel := withDefaultTimeout(ctx, c.cfg.actionTimeout)
	defer cancel()
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.now == nil:
		return c.fail(op, "", t.missing())
	case cfg.noFilm || cfg.sources || cfg.snapshots != nil:
		return c.fail(op, "", fmt.Errorf("%w: StartChunk takes TraceTitle only: give the others to Start", ErrInvalid))
	}
	if err := errors.Join(t.now.startPart(cfg.title), ctx.Err()); err != nil {
		return c.fail(op, "", err)
	}
	return nil
}

// StopChunk writes what was recorded since Start or StartChunk, as Stop does. The recording
// goes on, but nothing is kept until StartChunk. The requests are those since Start, because
// the documents need their style sheets and pictures. An empty path writes nothing.
func (t *Tracing) StopChunk(ctx context.Context, path string) error {
	const op = "stop a chunk of the trace"
	c := t.context
	ctx, cancel := withDefaultTimeout(ctx, c.cfg.actionTimeout)
	defer cancel()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.now == nil {
		return c.fail(op, path, t.missing())
	}
	if err := t.now.stopPart(ctx, path); err != nil {
		return c.fail(op, path, err)
	}
	return nil
}

// Group puts the actions until end under one name in the viewer. A group can have others in
// it. Without a recording it does nothing.
//
//	end := page.Context().Tracing().Group("sign in")
//	defer end()
func (t *Tracing) Group(name string) (end func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.now == nil {
		return func() {}
	}
	return t.now.group(name)
}

// close writes a recording that has a file for the end of its context.
func (t *Tracing) close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.now
	if r == nil || r.atClose == "" {
		return nil
	}
	t.now = nil
	ctx, cancel := context.WithTimeout(context.Background(), DefaultActionTimeout)
	defer cancel()
	return errors.Join(r.end(ctx, r.atClose), r.drop())
}

// drop ends a recording that nobody has stopped: this one, or any when it is nil.
func (t *Tracing) drop(only *traceRecording) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.now
	if r == nil || only != nil && r != only {
		return nil
	}
	t.now = nil
	return r.drop()
}
