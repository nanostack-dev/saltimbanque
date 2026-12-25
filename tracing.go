package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/trace"
)

// Tracing records what a context does. It costs nothing until Start.
//
//saltimbanquetest:wrap
type Tracing struct {
	context *BrowserContext

	mu  sync.Mutex
	now *traceRecording // nil when nothing is recorded
}

// Tracing returns the recorder of the context.
func (c *BrowserContext) Tracing() *Tracing { return &c.tracing }

type traceConfig struct{ title string }

// TraceOption changes Tracing.Start.
type TraceOption interface{ applyTrace(*traceConfig) }

type traceOption func(*traceConfig)

func (o traceOption) applyTrace(c *traceConfig) { o(c) }

// TraceTitle names the recording.
func TraceTitle(title string) TraceOption {
	return traceOption(func(c *traceConfig) { c.title = title })
}

// Start records the actions of the program and the requests of the pages, until Stop.
//
//	if err := page.Context().Tracing().Start(ctx); err != nil {
//		return err
//	}
//	_, err := page.Goto(ctx, "https://example.com")
//	return errors.Join(err, page.Context().Tracing().Stop(ctx, "trace.zip"))
func (t *Tracing) Start(ctx context.Context, opts ...TraceOption) error {
	const op = "start the trace"
	c := t.context
	var cfg traceConfig
	for _, o := range opts {
		o.applyTrace(&cfg)
	}
	ctx, cancel := withDefaultTimeout(ctx, c.cfg.actionTimeout)
	defer cancel()
	r, err := t.begin(cfg)
	if err != nil {
		return c.fail(op, "", err)
	}
	c.browser.mu.Lock()
	ready := make([]<-chan struct{}, len(c.pages))
	for i, p := range c.pages {
		ready[i] = p.watching()
	}
	c.browser.mu.Unlock()
	for _, told := range ready {
		select {
		case <-told:
		case <-c.browser.lost:
		case <-ctx.Done():
			return c.fail(op, "", errors.Join(ctx.Err(), t.drop(r)))
		}
	}
	return nil
}

func (t *Tracing) begin(cfg traceConfig) (*traceRecording, error) {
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
// are missing. An empty path drops the recording.
//
// The file has the addresses and headers of all requests, cookies included, but not what
// AddSecrets and the option Secret name.
func (t *Tracing) Stop(ctx context.Context, path string) error {
	const op = "stop the trace"
	c := t.context
	ctx, cancel := withDefaultTimeout(ctx, c.cfg.actionTimeout)
	defer cancel()
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.now
	t.now = nil
	if r == nil {
		if c.Closed() {
			return c.fail(op, path, fmt.Errorf("%w: a trace ends with its context: stop it before you close the page or the context", ErrClosed))
		}
		return c.fail(op, path, fmt.Errorf("%w: nothing is recorded: call Start first", ErrInvalid))
	}
	var err error
	if path != "" {
		err = r.save(ctx, path)
	}
	if err = errors.Join(err, r.drop()); err != nil {
		return c.fail(op, path, err)
	}
	return nil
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

// traceRecording is the time from Start to Stop.
type traceRecording struct {
	context *BrowserContext
	file    *trace.Recording
	watched func()            // ends the actions
	traffic func() []*Request // ends the requests
	queue   callbackQueue     // writes the requests, away from the dispatcher

	mu    sync.Mutex
	pages map[*Page]string
}

func (c *BrowserContext) newTrace(cfg traceConfig) (*traceRecording, error) {
	dir, err := os.MkdirTemp(c.browser.proc.downloads, "trace-")
	if err != nil {
		return nil, err
	}
	file, err := trace.New(dir, trace.Start{
		Browser: string(c.browser.name), Title: cfg.title, TestID: c.cfg.testIDAttribute,
		BaseURL: c.cfg.baseURL, UserAgent: c.cfg.userAgent, Width: c.cfg.width, Height: c.cfg.height,
	})
	if err != nil {
		return nil, err
	}
	r := &traceRecording{context: c, file: file, pages: map[*Page]string{}}
	r.traffic = c.record(func(q *Request) { r.queue.mustRun(func() { r.request(q) }) })
	r.watched = c.observe(&observer{before: r.before, aimed: r.aimed, after: r.after})
	return r, nil
}

// save writes everything until now.
func (r *traceRecording) save(ctx context.Context, path string) error {
	r.watched()
	for _, q := range r.traffic() {
		r.request(q)
	}
	written := make(chan struct{})
	r.queue.mustRun(func() { close(written) })
	select {
	case <-written:
	case <-ctx.Done():
		return ctx.Err()
	}
	r.file.Close()
	secrets := &r.context.secrets
	clean := secrets.Text
	if len(secrets.Secrets()) == 0 {
		clean = nil
	}
	return writeFile(path, func(to io.Writer) error { return r.file.WriteZip(ctx, to, clean) })
}

// drop deletes what was recorded.
func (r *traceRecording) drop() error {
	r.watched()
	r.traffic()
	return r.file.Remove()
}

func (r *traceRecording) before(_ context.Context, a *action) {
	e := trace.Before{Call: traceCall(a), Time: r.file.At(a.start), Title: a.op, Class: "BrowserContext", Method: traceMethod(a.op), Group: traceGroup(a.op)}
	if a.target != "" {
		e.Title += " " + a.target
	}
	switch {
	case a.locator != nil || a.frame != nil:
		e.Class = "Frame"
	case a.page != nil:
		e.Class = "Page"
	}
	if a.page != nil {
		e.Page = r.page(a.page)
	}
	if a.parent != nil {
		e.Parent = traceCall(a.parent)
	}
	r.file.Before(e)
}

func (r *traceRecording) aimed(_ context.Context, a *action, at point) {
	r.file.Input(trace.Input{Call: traceCall(a), Point: trace.Point{X: at.X, Y: at.Y}})
}

func (r *traceRecording) after(_ context.Context, a *action) {
	e := trace.After{Call: traceCall(a), Time: r.file.At(a.end)}
	if a.err != nil {
		e.Error = &trace.Error{Name: "Error", Message: a.err.Error()}
	}
	r.file.After(e)
}

func (r *traceRecording) request(q *Request) {
	e := q.harEntry()
	e.MonotonicTime = r.file.At(q.start)
	if q.page != nil {
		e.PageRef = r.page(q.page)
	}
	r.file.Request(e)
}

// page returns the name of a page in the recording, and tells of it the first time.
func (r *traceRecording) page(p *Page) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	name := r.pages[p]
	if name == "" {
		name = "page@" + strconv.Itoa(len(r.pages)+1)
		r.pages[p] = name
		r.file.Page(name, r.file.At(time.Now()))
	}
	return name
}

func traceCall(a *action) string { return "call@" + strconv.FormatInt(a.number, 10) }

// traceMethod writes "wait for URL" as "waitForURL".
func traceMethod(op string) string {
	words := strings.Fields(op)
	for i, w := range words[1:] {
		words[i+1] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, "")
}

// traceGroup finds what the viewer hides at first.
func traceGroup(op string) string {
	switch {
	case strings.HasPrefix(op, "read "), op == "count", op == "find frame":
		return "getter"
	case slices.Contains([]string{"add init script", "expose", "storage state"}, op):
		return "configuration"
	}
	return ""
}
