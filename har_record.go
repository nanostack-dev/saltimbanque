package saltimbanque

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/har"
)

// HARRecordOption changes Tracing.StartHAR.
type HARRecordOption interface{ applyHARRecord(*harConfig) }

// HAROption works for StartHAR and for RouteFromHAR.
type HAROption interface {
	HARPlayOption
	HARRecordOption
}

type harOption func(*harConfig)

func (o harOption) applyHARPlay(c *harConfig)   { o(c) }
func (o harOption) applyHARRecord(c *harConfig) { o(c) }

type harRecordOption func(*harConfig)

func (o harRecordOption) applyHARRecord(c *harConfig) { o(c) }

// HARMinimal records only what RouteFromHAR needs: no pages, times, sizes and cookies of their
// own. A cookie in a header stays.
func HARMinimal() HARRecordOption { return harRecordOption(func(c *harConfig) { c.minimal = true }) }

// HARBodies says where the contents go: "embed" puts them into the file, "attach" into a file
// each beside it, and "omit" leaves them out, so that RouteFromHAR cannot play them. The
// default is "attach" for a path that ends in .zip, and "embed" for the others.
func HARBodies(mode string) HARRecordOption {
	return harRecordOption(func(c *harConfig) { c.bodies = mode })
}

// StartHAR records the requests of the context, those of its API client too, until StopHAR or
// the end of the context or the browser. The file is a HAR 1.2, which Playwright and the
// tools of browsers read. A path that ends in .zip gives one archive.
//
//	tracing := page.Context().Tracing()
//	if err := tracing.StartHAR(ctx, "testdata/shop.har", saltimbanque.HARMatch("**/api/**")); err != nil {
//		return err
//	}
//	_, err := page.Goto(ctx, "https://shop.example")
//	return errors.Join(err, tracing.StopHAR(ctx))
//
// Several files can be recorded at once. They hold cookies and tokens, but not what
// AddSecrets and the option Secret name. While the context knows a secret, a content that is
// neither text nor a picture nor a font is left out, because nobody can look into it.
func (t *Tracing) StartHAR(ctx context.Context, path string, opts ...HARRecordOption) error {
	const op = "start the HAR file"
	c := t.context
	ctx, cancel := withDefaultTimeout(ctx, c.cfg.actionTimeout)
	defer cancel()
	r, err := c.newHAR(path, opts)
	if err != nil {
		return c.fail(op, path, err)
	}
	if err := c.told(ctx); err != nil {
		return c.fail(op, path, errors.Join(err, r.drop()))
	}
	return nil
}

// StopHAR writes the files of StartHAR, or only those with these paths, and makes the
// directories that are missing. A request that still runs is in them without its answer.
func (t *Tracing) StopHAR(ctx context.Context, paths ...string) error {
	const op = "stop the HAR file"
	c := t.context
	ctx, cancel := withDefaultTimeout(ctx, c.cfg.actionTimeout)
	defer cancel()
	found, err := c.saveHARs(ctx, paths...)
	switch {
	case err != nil:
		return c.fail(op, "", err)
	case !found && c.Closed():
		return c.fail(op, "", fmt.Errorf("%w: the HAR file was written when the context was closed", ErrClosed))
	case !found:
		return c.fail(op, "", fmt.Errorf("%w: nothing is recorded: call StartHAR first", ErrInvalid))
	}
	return nil
}

// told waits until all pages send what is wanted now.
func (c *BrowserContext) told(ctx context.Context) error {
	c.browser.mu.Lock()
	ready := c.applied()
	c.browser.mu.Unlock()
	for _, told := range ready {
		select {
		case <-told:
		case <-c.browser.lost:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// endHARs is for a context that closes: the contents can only come before that.
func (c *BrowserContext) endHARs(ctx context.Context) {
	for _, r := range c.recordings() {
		_ = r.end(ctx) // saveHARs waits again, when the pages are gone
	}
}

// recordings returns those of StartHAR. That of a trace belongs to Tracing.
func (c *BrowserContext) recordings() []*harRecording {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(c.hars), func(r *harRecording) bool { return r.trace != nil || !r.begun })
}

// saveHARs ends all recordings, or those with these paths, and writes them. found is false
// when there is none.
func (c *BrowserContext) saveHARs(ctx context.Context, paths ...string) (found bool, err error) {
	all := slices.DeleteFunc(c.recordings(), func(r *harRecording) bool { return len(paths) > 0 && !slices.Contains(paths, r.path) })
	for _, r := range all {
		err = errors.Join(err, r.finish(ctx))
	}
	return len(all) > 0, err
}

// finish writes the recording and forgets it. When two calls want that, such as StopHAR and the
// close of the context, the second one waits until the first has done it.
func (r *harRecording) finish(ctx context.Context) error {
	if err := r.turn.take(ctx); err != nil {
		return err
	}
	defer r.turn.give()
	if r.finished {
		return nil
	}
	r.finished = true
	return errors.Join(r.save(ctx), r.drop())
}

// harRecording is the time from StartHAR to StopHAR, or the requests of a trace.
type harRecording struct {
	context  *BrowserContext
	trace    *traceRecording // nil for a HAR file
	path     string
	contents bool // they are wanted
	minimal  bool
	matches  urlMatcher
	foreign  bool // matches is a function of the program, so nobody may hold a lock
	file     *har.Recording
	requests func() []*Request // ends the requests
	calls    func()            // ends those of the API client
	queue    callbackQueue     // writes the entries, away from the dispatcher
	open     *sync.WaitGroup   // what is still on its way

	turn     turn // of finish
	finished bool // whoever has the turn may read it

	// Guarded by browserState.mu.
	begun  bool // requests and calls are there
	ending bool // nothing new comes to open
	asked  map[*Request]func(*har.Body)

	mu    sync.Mutex
	pages []*harPage // in the order in which they came
}

type harPage struct {
	har.Page
	of    *Page
	start time.Time
}

func (c *BrowserContext) newHAR(path string, opts []HARRecordOption) (*harRecording, error) {
	cfg := harConfig{pattern: "", bodies: har.Embed}
	if har.IsZip(path) {
		cfg.bodies = har.Attach
	}
	for _, o := range opts {
		o.applyHARRecord(&cfg)
	}
	switch {
	case path == "":
		return nil, fmt.Errorf("%w: a recording needs the path of its file", ErrInvalid)
	case !slices.Contains([]string{har.Embed, har.Attach, har.Omit}, cfg.bodies):
		return nil, fmt.Errorf("%w: HARBodies takes embed, attach or omit, not %q", ErrInvalid, cfg.bodies)
	case c.Closed():
		return nil, errContextClosed
	}
	matches, err := c.urlMatcher(cfg.pattern)
	if err != nil {
		return nil, err
	}
	options := har.Options{Bodies: cfg.bodies, Minimal: cfg.minimal}
	if c.browser.host != nil { // or it is a client without a browser
		options.Browser = har.Program{Name: string(c.browser.name), Version: c.browser.Version()}
	}
	parent, err := c.workspace()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(parent, "har-")
	if err != nil {
		return nil, err
	}
	file, err := har.New(dir, options)
	if err != nil {
		return nil, err
	}
	_, foreign := cfg.pattern.(func(string) bool)
	r := &harRecording{context: c, path: path, contents: cfg.bodies != har.Omit, minimal: cfg.minimal, matches: matches, foreign: foreign, file: file, turn: newTurn()}
	if err := r.begin(); err != nil {
		return nil, errors.Join(err, file.Remove())
	}
	return r, nil
}

// begin adds the recording to those of the context, and listens.
func (r *harRecording) begin() error {
	r.open, r.asked = &sync.WaitGroup{}, map[*Request]func(*har.Body){}
	if err := r.join(); err != nil {
		return err
	}
	r.requests = r.context.record(r.ended)
	r.calls = r.context.recordCalls(r.called)
	r.context.browser.mu.Lock()
	r.begun = true
	r.context.browser.mu.Unlock()
	return nil
}

func (r *harRecording) join() error {
	c := r.context
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	if slices.ContainsFunc(c.hars, func(o *harRecording) bool { return o.path == r.path }) {
		return fmt.Errorf("%w: the context records %s already: stop it first", ErrInvalid, r.path)
	}
	c.hars = append(c.hars, r)
	if r.trace != nil {
		return nil
	}
	for _, p := range c.pages {
		if !p.hidden && p.gone == nil {
			r.page(p, time.Now())
		}
	}
	return nil
}

func (c *BrowserContext) contentsWanted() bool {
	return slices.ContainsFunc(c.hars, func(r *harRecording) bool { return r.contents })
}

func (r *harRecording) wants(address string) bool {
	ok, err := r.matches(context.Background(), address)
	return ok && err == nil
}

// ended takes a request about which nothing more comes. browserState.mu is held, so that the
// content is asked for before the program can send the page away.
func (r *harRecording) ended(q *Request) {
	if q.page != nil && q.page.hidden || !r.foreign && !r.wants(q.URL()) {
		return
	}
	open := r.open
	write := func(came *har.Body) {
		r.queue.mustRun(func() {
			defer open.Done()
			r.add(q, came)
		})
	}
	open.Add(1)
	a := q.response
	switch missing := q.missing(); {
	case a == nil || a.status >= 300 && a.status <= 399:
		write(nil)
	case !r.contents:
		write(&har.Body{Missing: "recorded without contents"})
	case q.asks().method == http.MethodHead || a.status == http.StatusNoContent:
		write(&har.Body{})
	case missing != "":
		write(&har.Body{Missing: missing})
	case r.trace != nil && q.kind == "script": // no snapshot runs them, and they are most of the bytes
		write(&har.Body{Missing: "a trace has no scripts"})
	case a.loaded:
		write(&har.Body{Bytes: a.body})
	default:
		r.asked[q] = write
		p := q.page
		if p != nil {
			p.copies++ // the page stays until it has given the content
		}
		a.content.Read(func(body []byte, err error) {
			came := &har.Body{Bytes: body}
			if err != nil && a.allHeaders().Get("Content-Length") != "0" {
				came.Missing = err.Error()
			}
			r.context.browser.mu.Lock()
			defer r.context.browser.mu.Unlock()
			if p != nil {
				p.copied()
			}
			r.arrived(q, came)
		})
	}
}

// arrived writes the entry of a request, unless that is done. browserState.mu is held.
func (r *harRecording) arrived(q *Request, came *har.Body) {
	if write := r.asked[q]; write != nil {
		delete(r.asked, q)
		write(came)
	}
}

// missing says why there is no content to ask for.
func (r *Request) missing() string {
	switch {
	case r.failure != "":
		return brokeOff + r.failure
	case !r.ended:
		return "the answer had not ended"
	case r.response != nil && r.response.content == nil:
		return "the request was older than the recording"
	}
	return ""
}

// copied ends what has added to copies. browserState.mu is held.
func (p *Page) copied() {
	p.copies--
	p.notify()
}

// add runs in the queue.
func (r *harRecording) add(q *Request, came *har.Body) {
	if r.foreign && !r.wants(q.URL()) {
		return
	}
	e := q.harEntry()
	switch {
	case r.trace != nil:
		r.trace.describe(e, q)
	case q.page != nil:
		e.PageRef = r.page(q.page, q.start).ID
	}
	r.file.Add(e, q.start, q.asks().body, came)
}

// called takes a request of the API client.
func (r *harRecording) called(e *har.Entry, x *exchange, answer *APIResponse) {
	var came *har.Body
	if answer != nil {
		came = &har.Body{Bytes: answer.body}
	}
	mu := &r.context.browser.mu
	mu.Lock()
	defer mu.Unlock()
	if r.ending {
		return // it was on its way here when the recording ended
	}
	if r.trace != nil {
		r.trace.describeCall(e, x)
	}
	open := r.open
	open.Add(1)
	r.queue.mustRun(func() {
		defer open.Done()
		if r.wants(e.Request.URL) {
			r.file.Add(e, x.watch.t.Start, x.body, came)
		}
	})
}

// page returns the entry of a page, and makes it the first time.
func (r *harRecording) page(p *Page, since time.Time) *harPage {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := slices.IndexFunc(r.pages, func(o *harPage) bool { return o.of == p })
	if i < 0 {
		i = len(r.pages)
		r.pages = append(r.pages, &harPage{of: p, start: since, Page: har.Page{ID: "page@" + randomID(), Timings: har.PageTimings{ContentLoad: -1, Load: -1}}})
	}
	if found := r.pages[i]; since.Before(found.start) {
		found.start = since
	}
	return r.pages[i]
}

// loadedJS returns the title and the times of the document, which are 0 before they come.
const loadedJS = `() => ({ title: document.title, content: performance.timing.domContentLoadedEventStart, load: performance.timing.loadEventStart })`

// look asks a document that has loaded for its title. browserState.mu is held.
func (r *harRecording) look(p *Page) {
	if r.minimal || r.ending {
		return
	}
	entry, open := r.page(p, time.Now()), r.open
	open.Add(1)
	p.copies++
	go func() {
		defer open.Done()
		defer func() {
			p.browser.mu.Lock()
			defer p.browser.mu.Unlock()
			p.copied()
		}()
		// No script runs while a dialog is open.
		ctx, cancel := p.until(context.Background(), closeLimit, func() bool { return p.dialog != nil })
		defer cancel()
		var got struct {
			Title         string
			Content, Load int64
		}
		if p.mainFrame().evalFunc(ctx, utilityWorld, loadedJS, &got) != nil {
			return // the document has gone
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		entry.Title = got.Title
		for to, at := range map[*float64]int64{&entry.Timings.ContentLoad: got.Content, &entry.Timings.Load: got.Load} {
			if at > 0 {
				*to = max(0, har.Millis(time.UnixMilli(at).Sub(entry.start)))
			}
		}
	}()
}

// until returns a context that also ends when over returns true, which browserState.mu guards.
func (p *Page) until(ctx context.Context, limit time.Duration, over func() bool) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	go func() {
		if p.await(ctx, over) == nil {
			cancel()
		}
	}()
	return ctx, cancel
}

// save writes everything until now.
func (r *harRecording) save(ctx context.Context) error {
	if err := r.end(ctx); err != nil {
		return err
	}
	secrets := &r.context.secrets
	var clean func(string) string
	if len(secrets.Secrets()) > 0 {
		clean = func(text string) string { return secrets.Text(ctx, text) }
	}
	var pages []har.Page
	for _, p := range r.pages {
		p.Started = har.Time(p.start)
		pages = append(pages, p.Page)
	}
	if !har.IsZip(r.path) {
		return r.file.Write(ctx, pages, clean, func(name string, write func(io.Writer) error) error {
			path := r.path
			if name != har.MainFile {
				path = filepath.Join(filepath.Dir(r.path), name)
			}
			return writeFile(path, write)
		})
	}
	return writeFile(r.path, func(to io.Writer) error {
		z := zip.NewWriter(to)
		err := r.file.Write(ctx, pages, clean, func(name string, write func(io.Writer) error) error {
			w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()})
			if err != nil {
				return err
			}
			return write(w)
		})
		return errors.Join(err, z.Close())
	})
}

// end takes no new requests, and waits for the contents of the others. The pages keep them
// until drop. It can be called again.
func (r *harRecording) end(ctx context.Context) error {
	mu := &r.context.browser.mu
	r.calls()
	running := r.requests()
	mu.Lock()
	if !r.ending {
		for _, q := range running {
			r.ended(q)
		}
		r.endSockets()
		r.ending = true
	}
	open := r.open
	mu.Unlock()
	return r.arrive(ctx, open)
}

// settle waits for the contents of the requests that have ended until now.
func (r *harRecording) settle(ctx context.Context) error {
	mu := &r.context.browser.mu
	mu.Lock()
	open := r.open
	r.open = &sync.WaitGroup{} // or the requests that come would be waited for too
	mu.Unlock()
	return r.arrive(ctx, open)
}

func (r *harRecording) arrive(ctx context.Context, open *sync.WaitGroup) error {
	mu := &r.context.browser.mu
	for _, p := range r.context.Pages() {
		p.awaitCopies(ctx)
		mu.Lock()
		for q := range r.asked {
			if q.page == p && p.dialog != nil {
				r.arrived(q, &har.Body{Missing: "a dialog of the page was open"})
			}
		}
		mu.Unlock()
	}
	written := make(chan struct{})
	go func() {
		defer close(written)
		open.Wait()
		r.queue.flush()
	}()
	select {
	case <-written:
		return nil
	case <-ctx.Done():
		return phase("the pages have not sent all contents", ctx.Err())
	}
}

// drop deletes what was recorded.
func (r *harRecording) drop() error {
	r.calls()
	r.requests()
	c := r.context
	c.browser.mu.Lock()
	c.hars = without(c.hars, r)
	c.watch()
	c.browser.mu.Unlock()
	return r.file.Remove()
}
