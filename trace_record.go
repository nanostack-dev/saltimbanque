package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/har"
	"github.com/nanostack-dev/saltimbanque/internal/trace"
)

// traceRecording is the time from Tracing.Start to Stop.
type traceRecording struct {
	context  *BrowserContext
	cfg      traceConfig
	file     *trace.Recording
	requests *harRecording
	watched  func()        // ends the actions
	queue    callbackQueue // writes what the pages do, away from the dispatcher
	camera   *traceCamera  // nil without snapshots of documents
	atClose  string        // the file to write when the context closes; empty for none

	mu      sync.Mutex
	names   map[any]string // of pages, frames and service workers
	counts  map[string]int // of the names so far, by kind
	told    map[*Page]bool // the part has the opening of the page
	groups  []string       // the open ones, outermost first
	sources map[string]bool

	films map[*Page]*film // guarded by browserState.mu
}

func (c *BrowserContext) newTrace(cfg traceConfig) (*traceRecording, error) {
	parent, err := c.workspace()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(parent, "trace-")
	if err != nil {
		return nil, err
	}
	of := &c.cfg.page
	file, err := trace.New(dir, trace.Start{
		Browser: string(c.browser.name), TestID: c.cfg.testIDAttribute, BaseURL: c.cfg.baseURL, UserAgent: of.UserAgent,
		Width: of.Size.Width, Height: of.Size.Height, Scale: of.Scale, Mobile: of.Mobile,
	})
	if err != nil {
		return nil, err
	}
	r := &traceRecording{context: c, cfg: cfg, file: file, names: map[any]string{}, counts: map[string]int{}, sources: map[string]bool{}, films: map[*Page]*film{}}
	r.queue.tell = r.missed
	if slices.Contains(cfg.snapshots, snapshotDOM) {
		r.camera = newTraceCamera(r)
	}
	if len(c.secrets.Secrets()) > 0 {
		file.DropPictures()
	}
	r.requests = &harRecording{context: c, trace: r, contents: true, minimal: true, matches: everyAddress, file: file.Requests}
	if err := errors.Join(r.startPart(cfg.title), r.requests.begin()); err != nil {
		return nil, errors.Join(err, file.Remove())
	}
	c.browser.mu.Lock()
	c.traced.Store(r)
	c.watch()
	for _, p := range c.pages {
		r.startFilm(p)
	}
	c.browser.mu.Unlock()
	r.watched = c.observe(&observer{before: r.before, aimed: r.aimed, input: r.input, after: r.after, log: r.log})
	return r, nil
}

func everyAddress(context.Context, string) (bool, error) { return true, nil }

// settleIn waits until the pages have what takes the snapshots.
func (r *traceRecording) settleIn(ctx context.Context) error {
	if r.camera == nil {
		return nil
	}
	return r.camera.install(ctx)
}

// startPart begins a file, and drops what is there.
func (r *traceRecording) startPart(title string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.file.Begin(title); err != nil {
		return err
	}
	r.groups, r.told = nil, map[*Page]bool{}
	clear(r.sources)
	if r.camera != nil {
		r.camera.restart()
	}
	for _, p := range r.context.Pages() {
		r.tell(p)
	}
	return nil
}

// stopPart writes the file, or drops it when path is empty.
func (r *traceRecording) stopPart(ctx context.Context, path string) error {
	if path == "" {
		return r.file.End()
	}
	if !r.file.Recording() {
		return fmt.Errorf("%w: StopChunk has ended the last chunk: call StartChunk first", ErrInvalid)
	}
	if err := r.requests.settle(ctx); err != nil {
		return errors.Join(err, r.file.End())
	}
	mu := &r.context.browser.mu
	mu.Lock()
	running := r.context.running()
	mu.Unlock()
	open := r.requests.openSockets()
	for _, q := range running {
		e := q.harEntry()
		r.describe(e, q)
		open = append(open, e)
	}
	return r.write(ctx, path, open)
}

// end writes the last file. An empty path drops it.
func (r *traceRecording) end(ctx context.Context, path string) error {
	r.watched()
	if path == "" {
		return nil
	}
	if !r.file.Recording() {
		return fmt.Errorf("%w: StopChunk has written all of it: call Stop with an empty path", ErrInvalid)
	}
	if err := r.requests.end(ctx); err != nil {
		return err
	}
	return r.write(ctx, path, nil)
}

func (r *traceRecording) write(ctx context.Context, path string, open []*har.Entry) error {
	r.queue.flush()
	r.mu.Lock()
	for len(r.groups) > 0 {
		r.endGroup(r.groups[0])
	}
	extra := trace.Extra{Open: open}
	for file := range r.sources {
		extra.Sources = append(extra.Sources, file)
	}
	r.mu.Unlock()
	slices.Sort(extra.Sources)
	if secrets := &r.context.secrets; len(secrets.Secrets()) > 0 {
		extra.Clean = secrets
	}
	return writeFile(path, func(to io.Writer) error { return r.file.WriteZip(ctx, to, extra) })
}

// drop deletes what was recorded.
func (r *traceRecording) drop() error {
	r.watched()
	if r.camera != nil {
		r.camera.remove()
	}
	mu := &r.context.browser.mu
	mu.Lock()
	r.stopFilms()
	r.context.traced.Store(nil)
	r.context.watch()
	mu.Unlock()
	err := r.requests.drop()
	r.queue.flush()
	return errors.Join(err, r.file.Remove())
}

func (r *traceRecording) before(ctx context.Context, a *action) {
	e := trace.Before{Call: traceCall(a.number), Time: r.file.At(a.start), Title: a.op, Class: "BrowserContext", Method: traceMethod(a.op), Group: traceGroup(a.op), Stack: programStack()}
	if a.target != "" {
		e.Title += " " + a.target
	}
	switch {
	case a.locator != nil || a.frame != nil:
		e.Class = "Frame"
	case a.page != nil:
		e.Class = "Page"
	}
	r.mu.Lock()
	if a.page != nil {
		e.Page = r.tell(a.page)
	}
	if e.Parent = r.current(); a.parent != nil {
		e.Parent = traceCall(a.parent.number)
	}
	if r.cfg.sources {
		for _, at := range e.Stack {
			r.sources[at.File] = true
		}
	}
	r.file.Before(e)
	r.mu.Unlock()
	r.look(ctx, a, trace.AtStart)
}

func (r *traceRecording) aimed(ctx context.Context, a *action, t *aimed, at point) {
	r.file.Input(trace.Input{Call: traceCall(a.number), Point: trace.Point{X: at.X, Y: at.Y}})
	if r.camera != nil && r.file.Has(traceCall(a.number)) {
		r.camera.highlight(ctx, t)
	}
	r.look(ctx, a, trace.AtInput)
}

// input is for a point of the page, where the viewer shows a dot. The keyboard has none.
func (r *traceRecording) input(ctx context.Context, a *action, at *point) {
	if at == nil {
		return
	}
	r.file.Input(trace.Input{Call: traceCall(a.number), Point: trace.Point{X: at.X, Y: at.Y}})
	r.look(ctx, a, trace.AtInput)
}

func (r *traceRecording) log(a *action, text string) {
	r.file.Log(trace.Log{Call: traceCall(a.number), Time: r.file.At(time.Now()), Message: text})
}

func (r *traceRecording) after(ctx context.Context, a *action) {
	e := trace.After{Call: traceCall(a.number), Time: r.file.At(a.end)}
	if a.err != nil {
		e.Error = &trace.Error{Name: "Error", Message: a.err.Error()}
	}
	r.look(ctx, a, trace.AtEnd)
	r.file.After(e)
}

// group begins a group, whose id is that of an action.
func (r *traceRecording) group(name string) (end func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.file.Recording() {
		return func() {}
	}
	id := traceCall(r.context.actions.Add(1))
	r.file.Before(trace.Before{Call: id, Time: r.file.At(time.Now()), Title: name, Class: "Tracing", Method: "tracingGroup", Parent: r.current(), Stack: programStack()})
	r.groups = append(r.groups, id)
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.endGroup(id)
	}
}

// endGroup also ends the groups inside. traceRecording.mu is held.
func (r *traceRecording) endGroup(id string) {
	i := slices.Index(r.groups, id)
	if i < 0 {
		return // it has ended with the one around it, or with the part
	}
	for _, inner := range slices.Backward(r.groups[i:]) {
		r.file.After(trace.After{Call: inner, Time: r.file.At(time.Now())})
	}
	r.groups = r.groups[:i]
}

func (r *traceRecording) current() string {
	if len(r.groups) == 0 {
		return ""
	}
	return r.groups[len(r.groups)-1]
}

// describe says where a request comes from.
func (r *traceRecording) describe(e *har.Entry, q *Request) {
	e.MonotonicTime = r.file.At(q.start)
	switch {
	case q.page != nil:
		e.PageRef = r.page(q.page)
	case q.worker != nil:
		e.WorkerRef = r.nameOf("worker", q.worker)
	}
	if q.frame != nil {
		e.FrameRef = r.nameOf("frame", q.frame)
	}
}

func (r *traceRecording) describeCall(e *har.Entry, x *exchange) {
	e.MonotonicTime, e.APIRequest, e.ClientRef = r.file.At(x.watch.t.Start), false, "client@1"
}

// page returns the name of a page in the recording, and tells of it the first time.
func (r *traceRecording) page(p *Page) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tell(p)
}

type pageParams struct {
	Page   string `json:"pageId"`
	Opener string `json:"openerPageId,omitempty"`
}

// tell is page for a caller that holds traceRecording.mu.
func (r *traceRecording) tell(p *Page) string {
	name := r.name("page", p)
	if !r.told[p] {
		r.told[p] = true
		params := pageParams{Page: name}
		if p.opener != nil {
			params.Opener = r.name("page", p.opener)
		}
		r.event("page", "", params)
	}
	return name
}

// nameOf returns the name of something in the recording, such as page@1.
func (r *traceRecording) nameOf(kind string, of any) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.name(kind, of)
}

func (r *traceRecording) name(kind string, of any) string {
	if r.names[of] == "" {
		r.counts[kind]++
		r.names[of] = kind + "@" + strconv.Itoa(r.counts[kind])
	}
	return r.names[of]
}

func (r *traceRecording) event(method, page string, params any) {
	r.file.Event(trace.Event{Time: r.file.At(time.Now()), Class: "BrowserContext", Method: method, Params: params, Page: page})
}

// traced passes something that a page does to the trace of its context. write runs away from
// the dispatcher. browserState.mu is held.
func (p *Page) traced(kind string, size int, write func(r *traceRecording, at time.Time)) {
	if r := p.context.traced.Load(); r != nil && !p.hidden {
		at := time.Now()
		r.queue.add(kind, size, func() func() { return func() { write(r, at) } })
	}
}

// missed tells of what was dropped, in the console of the trace.
func (r *traceRecording) missed(kind string, count int) {
	text := fmt.Sprintf("the trace misses %d %s: the page made more than can be written", count, kind)
	r.file.Console(trace.Console{Time: r.file.At(time.Now()), Kind: "warning", Text: text})
}

func (p *Page) traceOpening() {
	p.traced(loadCalls, 0, func(r *traceRecording, _ time.Time) { r.page(p) })
}

func (p *Page) traceEnd() {
	p.traced(loadCalls, 0, func(r *traceRecording, _ time.Time) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.told[p] {
			r.event("pageClosed", "", pageParams{Page: r.name("page", p)})
		}
	})
}

func (p *Page) traceMessage(m ConsoleMessage) {
	p.traced(messageCalls, len(m.Text)+len(m.URL), func(r *traceRecording, at time.Time) {
		r.file.Console(trace.Console{
			Time: r.file.At(at), Page: r.page(p), Kind: m.Type, Text: m.Text,
			Location: trace.Location{URL: m.URL, Line: max(0, m.Line-1), Column: max(0, m.Column-1)},
		})
	})
}

func (p *Page) traceError(m PageError) {
	type place struct {
		URL    string `json:"url"`
		Line   int    `json:"line"`
		Column int    `json:"column"`
	}
	type failure struct {
		Error trace.Error `json:"error"`
	}
	type params struct {
		Error    failure `json:"error"`
		Location place   `json:"location"`
	}
	p.traced(errorCalls, len(m.Name)+len(m.Message)+len(m.Stack)+len(m.URL), func(r *traceRecording, _ time.Time) {
		r.event("pageError", r.page(p), params{
			failure{trace.Error{Name: m.Name, Message: m.Message, Stack: m.Stack}}, place{m.URL, max(0, m.Line-1), max(0, m.Column-1)},
		})
	})
}

func (p *Page) traceDialog(d *Dialog) {
	type params struct {
		Page    string `json:"pageId"`
		Type    string `json:"type"`
		Message string `json:"message"`
		Default string `json:"defaultValue"`
	}
	text, preset := cutText(d.Message()), cutText(d.DefaultValue())
	p.traced(dialogCalls, len(text)+len(preset), func(r *traceRecording, _ time.Time) {
		r.event("dialog", "", params{r.page(p), d.Type(), text, preset})
	})
}

func (p *Page) traceDownload(address, name string) {
	type params struct {
		Page string `json:"pageId"`
		URL  string `json:"url"`
		Name string `json:"suggestedFilename"`
	}
	address, name = cutText(address), cutText(name)
	p.traced(downloadCalls, len(address)+len(name), func(r *traceRecording, _ time.Time) {
		r.event("download", "", params{r.page(p), address, name})
	})
}

func traceCall(number int64) string { return "call@" + strconv.FormatInt(number, 10) }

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

// module is the path of this one. Its functions are not those of the program.
var module = reflect.TypeFor[Browser]().PkgPath()

// programStack returns the calls that have led here, the innermost first, from the first
// one that is not ours.
func programStack() []trace.Place {
	var calls [64]uintptr
	frames := runtime.CallersFrames(calls[:runtime.Callers(2, calls[:])])
	var stack []trace.Place
	for more := true; more; {
		var f runtime.Frame
		f, more = frames.Next()
		ours := strings.HasPrefix(f.Function, module+".") || strings.HasPrefix(f.Function, module+"/")
		if f.File == "" || ours && !strings.HasSuffix(f.File, "_test.go") || strings.HasPrefix(f.Function, "runtime.") || strings.HasPrefix(f.Function, "testing.") {
			continue
		}
		name := f.Function
		if i := strings.LastIndexByte(name, '/'); i >= 0 {
			name = name[i+1:]
		}
		stack = append(stack, trace.Place{File: f.File, Line: f.Line, Function: name})
	}
	return stack
}
