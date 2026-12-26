package conformance

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// errNotImplemented replaces the panic of an API function that has no body yet.
var errNotImplemented = errors.New("not implemented")

// soonLimit bounds the commands that poll.
const soonLimit = 10 * time.Second

// session is what all commands of one case share.
type session struct {
	t       *testing.T
	server  *testserver.Server
	browser *saltimbanque.Browser
	context *saltimbanque.BrowserContext
	vars    map[string]string

	mu         sync.Mutex
	dialogs    []string
	console    []string
	pageErrors []string
	events     []string
	requests   []*saltimbanque.Request
	listeners  []*saltimbanque.Listener
	installed  []*saltimbanque.Listener // scripts and functions
	frames     map[string]*saltimbanque.Frame
	states     map[string]*saltimbanque.StorageState
	kept       map[string]*saltimbanque.JSHandle
	workers    []*saltimbanque.Worker
	dialogMode string
	dialogText []string
	hold       chan struct{} // closed by "dialog release"
	download   *saltimbanque.Download
	profiles   string // the directory of those of the case
	passkeys   map[string]saltimbanque.Passkey
	jobs       []*job
	gates      map[string]chan struct{} // of routes, by name
	client     *saltimbanque.APIContext // without a browser
	answer     *saltimbanque.APIResponse
	dir        string // of the HAR files

	socket        *saltimbanque.WebSocket                            // the last one
	routedSockets map[string]map[string]*saltimbanque.WebSocketRoute // by name, and then by side

	overlayCalls int
	overlayStops []*saltimbanque.Listener

	groups     []func() // the open ones of the trace
	pictures   map[string][]byte
	highlights map[string]*saltimbanque.Listener

	protocols    map[string]*protocol
	pictured     *pictured                         // by the last screencast with a function
	overlays     map[string]*saltimbanque.Listener // of cast overlay, and the one of cast actions
	remote       connections
	toolAnswer   any // of WebMCP
	choosers     map[string]*saltimbanque.FileChooser
	choosersSeen []string
}

// runner runs commands on one page. A command in the background gets a copy, so
// that a later "tab" does not move it.
type runner struct {
	*session
	ctx  context.Context
	page *saltimbanque.Page
	tabs []*saltimbanque.Page

	frame *saltimbanque.Frame // of the prefix "in"

	patience time.Duration // the limits are so many times longer, see fails
}

// place is what a page and a frame can both do.
type place interface {
	saltimbanque.Finder
	Goto(ctx context.Context, url string, opts ...saltimbanque.GotoOption) (*saltimbanque.Response, error)
	SetContent(ctx context.Context, html string, opts ...saltimbanque.GotoOption) error
	Content(ctx context.Context, opts ...saltimbanque.ContentOption) (string, error)
	Title(ctx context.Context) (string, error)
	URL() string
	WaitForURL(ctx context.Context, pattern any, opts ...saltimbanque.GotoOption) error
	WaitForLoadState(ctx context.Context, w saltimbanque.WaitUntil) error
	Evaluate(ctx context.Context, js string, out any, args ...any) error
	EvaluateHandle(ctx context.Context, js string, args ...any) (*saltimbanque.JSHandle, error)
	WaitForFunction(ctx context.Context, js string, out any, args ...any) error
	AddScriptTag(ctx context.Context, tag saltimbanque.Tag) error
	AddStyleTag(ctx context.Context, tag saltimbanque.Tag) error
}

// at is where a command runs.
func (r *runner) at() place {
	if r.frame != nil {
		return r.frame
	}
	return r.page
}

type job struct {
	text string
	done chan struct{}
	err  error
}

// runScript plays a case and returns its first failure.
func runScript(ctx context.Context, t *testing.T, s script) error {
	r := &runner{
		patience: 1,
		session:  &session{t: t, server: testserver.Start(t), hold: make(chan struct{}), frames: map[string]*saltimbanque.Frame{}, protocols: map[string]*protocol{}, pictures: map[string][]byte{}},
		ctx:      ctx,
	}
	r.vars = map[string]string{
		"PREFIX": r.server.Prefix,
		"CROSS":  r.server.Cross,
		"HTTPS":  r.server.HTTPS,
		"CLOSED": closedPort(t),
		"SOCKS":  r.server.Socks,
		"HOST":   strings.TrimPrefix(r.server.Prefix, "http://"),
		"PORT":   strings.TrimPrefix(r.server.Prefix, "http://localhost:"),
	}
	lines := s.lines
	var opts options
	if len(lines) > 0 && strings.HasPrefix(lines[0].text, "options ") {
		a := args{text: expand(strings.TrimPrefix(lines[0].text, "options "), r.vars)}
		opts = a.options()
		lines = lines[1:]
	}
	if err := attempt(func() { r.open(opts) }); err != nil {
		return fmt.Errorf("open a page: %w", err)
	}
	return r.play(lines)
}

func closedPort(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	_, port, err := net.SplitHostPort(l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func (r *runner) open(o options) {
	o.only(slices.AppendSeq(slices.AppendSeq([]string{"args", "own"}, maps.Keys(contextOptions)), maps.Keys(launchOptions))...)
	var launch []string
	var more []saltimbanque.LaunchOption
	for _, word := range o {
		if option := launchOptions[word.key]; option != nil {
			more = append(more, option(word.value))
		}
	}
	if o.has("args") {
		launch = strings.Fields(o.get("args"))
	}
	if o.has("own") || len(more) > 0 {
		r.browser = launchBrowser(r.t, launch, more...)
		r.t.Cleanup(func() { _ = r.browser.Close() })
	} else {
		r.browser = sharedBrowser(launch)
	}
	r.openContext(o)
}

// openContext takes the options that are not about the launch.
func (r *runner) openContext(o options, settings ...saltimbanque.ContextOption) {
	c, err := r.browser.NewContext(r.ctx, append(settings, o.settings()...)...)
	check(err)
	r.t.Cleanup(func() { _ = attempt(func() { check(c.Close()) }) })
	page, err := c.NewPage(r.ctx)
	check(err)
	r.use(c, page)
}

// settings returns the options that are those of a context.
func (o options) settings() []saltimbanque.ContextOption {
	settings := []saltimbanque.ContextOption{saltimbanque.Timeouts(10*time.Second, 5*time.Second)}
	for _, word := range o {
		if option := contextOptions[word.key]; option != nil {
			settings = append(settings, option(word.value))
		}
	}
	return settings
}

// use makes a context and its page those of the next commands.
func (r *runner) use(c *saltimbanque.BrowserContext, page *saltimbanque.Page) {
	r.context = c
	r.page, r.tabs = page, []*saltimbanque.Page{page}
	page.OnConsole(func(m saltimbanque.ConsoleMessage) { r.record(&r.console, m.Text) })
	page.OnPageError(func(e saltimbanque.PageError) { r.record(&r.pageErrors, e.Message) })
}

func (s *session) record(list *[]string, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	*list = append(*list, text)
}

func (s *session) recorded(list *[]string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, *list...)
}

// attempt turns the panic that ends a command back into an error.
func attempt(fn func()) (err error) {
	defer func() {
		switch p := recover().(type) {
		case nil:
		case scriptError:
			err = p.err
		case string:
			if p != "todo" {
				panic(p)
			}
			err = errNotImplemented
		default:
			panic(p)
		}
	}()
	fn()
	return nil
}

func (r *runner) play(lines []statement) error {
	for _, line := range lines {
		a := &args{
			text:     expand(line.text, r.vars),
			block:    expand(line.block, r.vars),
			hasBlock: line.hasBlock,
		}
		if err := attempt(func() { r.do(a) }); err != nil {
			return fmt.Errorf("line %d: %s\n%w", line.number, line.text, err)
		}
	}
	return nil
}

// do runs one command.
func (r *runner) do(a *args) {
	name := a.next()
	if run := prefixes[name]; run != nil {
		run(r, a)
		return
	}
	run := commands[name]
	if run == nil {
		failf("unknown command %q", name)
	}
	run(r, a)
	if !a.empty() {
		failf("%s does not know what to do with %q", name, a.rest())
	}
}

func init() {
	register(area{prefixes: map[string]func(*runner, *args){
		"start":        (*runner).start,
		"pending":      (*runner).pending,
		"finish":       (*runner).finish,
		"fails":        (*runner).fails,
		"maybe":        (*runner).maybe,
		"soon-fails":   (*runner).soonFails,
		"repeat":       (*runner).repeat,
		"saltimbanque": (*runner).do,
		"playwright":   func(*runner, *args) {},
		"popup":        (*runner).popup,
		"download":     (*runner).startDownload,
	}, options: map[string]func(string) saltimbanque.ContextOption{
		"viewport": func(size string) saltimbanque.ContextOption { return saltimbanque.Viewport(parseSize(size)) },
		"insecure": func(string) saltimbanque.ContextOption { return saltimbanque.IgnoreHTTPSErrors() },
		// Playwright always has what these two turn on.
		"history":   func(string) saltimbanque.ContextOption { return saltimbanque.History() },
		"downloads": func(string) saltimbanque.ContextOption { return saltimbanque.AcceptDownloads() },
	}})
}

func (r *runner) start(a *args) {
	j := &job{text: a.text, done: make(chan struct{})}
	background := *r
	go func() {
		defer close(j.done)
		j.err = attempt(func() { background.do(a) })
	}()
	r.jobs = append(r.jobs, j)
}

// drawn waits for n times two animation frames. Upstream uses 5 of them to
// prove that an action is still waiting, instead of a fixed sleep.
func (r *runner) drawn(n int) {
	check(r.page.Evaluate(r.ctx, `async n => {
		for (let i = 0; i < n; i++)
			await new Promise(f => requestAnimationFrame(() => requestAnimationFrame(f)));
	}`, nil, n))
}

func (r *runner) pending(*args) {
	r.drawn(5)
	for _, j := range r.jobs {
		select {
		case <-j.done:
			if j.err != nil {
				check(fmt.Errorf("%s failed early: %w", j.text, j.err))
			}
			failf("%s ended early", j.text)
		default:
		}
	}
}

func (r *runner) finish(a *args) {
	limit := 20 * time.Second
	if !a.empty() {
		var err error
		limit, err = time.ParseDuration(a.next())
		check(err)
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	jobs := r.jobs
	r.jobs = nil
	for _, j := range jobs {
		select {
		case <-j.done:
			if j.err != nil {
				check(fmt.Errorf("%s: %w", j.text, j.err))
			}
		case <-timer.C:
			failf("%s is still running after %s", j.text, limit)
		}
	}
}

var kinds = map[string]error{
	"notfound":    saltimbanque.ErrNotFound,
	"ambiguous":   saltimbanque.ErrAmbiguous,
	"notready":    saltimbanque.ErrNotReady,
	"covered":     saltimbanque.ErrCovered,
	"navigation":  saltimbanque.ErrNavigation,
	"expectation": saltimbanque.ErrExpectation,
	"notapplied":  saltimbanque.ErrNotApplied,
	"closed":      saltimbanque.ErrClosed,
	"crashed":     saltimbanque.ErrCrashed,
	"invalid":     saltimbanque.ErrInvalid,
	"timeout":     context.DeadlineExceeded,
}

// matchKinds reports what is wrong with an error, or nil when it has one kind
// of every group: "covered,timeout" wants both, "invalid|notapplied" one.
func matchKinds(err error, groups string) error {
	for group := range strings.SplitSeq(groups, ",") {
		if !slices.ContainsFunc(strings.Split(group, "|"), func(name string) bool {
			kind := kinds[name]
			if kind == nil && name != "any" {
				failf("unknown kind %q", name)
			}
			return name == "any" || errors.Is(err, kind)
		}) {
			return fmt.Errorf("wrong kind of failure, want %s: %w", group, err)
		}
	}
	return nil
}

func (r *runner) fails(a *args) {
	groups := a.next()
	var texts []string
	for strings.HasPrefix(a.text, "text=") {
		texts = append(texts, unquote(strings.TrimPrefix(a.next(), "text=")))
	}
	again := *a
	err := attempt(func() { r.do(a) })
	if err != nil && errors.Is(err, context.DeadlineExceeded) && strings.Contains(err.Error(), "the page did not answer") {
		// On a very busy machine the page has not run once in a second. That says nothing yet.
		r.patience = 5
		err = attempt(func() { r.do(&again) })
		r.patience = 1
	}
	if errors.Is(err, errNotImplemented) {
		check(err)
	}
	if err == nil {
		failf("it passed, want a failure of kind %s", groups)
	}
	check(matchKinds(err, groups))
	for _, text := range texts {
		if !containsAny(err.Error(), text) {
			failf("the message must have %q:\n%s", text, err)
		}
	}
}

func containsAny(message, alternatives string) bool {
	return slices.ContainsFunc(strings.Split(alternatives, "|"), func(s string) bool {
		return strings.Contains(message, s)
	})
}

func (r *runner) maybe(a *args) {
	groups := a.next()
	if err := attempt(func() { r.do(a) }); err != nil {
		check(matchKinds(err, groups))
	}
}

func (r *runner) soonFails(a *args) {
	groups := a.next()
	r.soon(func() error {
		again := *a
		err := attempt(func() { r.do(&again) })
		if err == nil {
			return errors.New("it still passes")
		}
		return matchKinds(err, groups)
	})
	*a = args{}
}

// soon repeats a check until it passes.
func (r *runner) soon(try func() error) {
	deadline := time.Now().Add(soonLimit)
	for {
		err := try()
		if err == nil {
			return
		}
		if time.Now().After(deadline) || r.ctx.Err() != nil {
			check(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (r *runner) repeat(a *args) {
	word := a.next()
	lines, err := parseLines(strings.Split(a.rest(), "\n"), 1)
	check(err)
	name, values, named := strings.Cut(word, "=")
	if !named {
		n, err := strconv.Atoi(word)
		check(err)
		for range n {
			check(r.play(lines))
		}
		return
	}
	for value := range strings.SplitSeq(values, ",") {
		r.vars[name] = value
		for i, part := range strings.Split(value, "/") {
			r.vars[name+"."+strconv.Itoa(i)] = part
		}
		if err := r.play(lines); err != nil {
			check(fmt.Errorf("with %s: %w", value, err))
		}
	}
}

func (r *runner) popup(a *args) {
	page, err := r.page.Popup(r.ctx, func(ctx context.Context) error { return r.nested(ctx, a) })
	check(err)
	r.page = page
	r.tabs = append(r.tabs, page)
}

func (r *runner) startDownload(a *args) {
	download, err := r.page.Download(r.ctx, func(ctx context.Context) error { return r.nested(ctx, a) })
	check(err)
	r.download = download
}

func (r *runner) nested(ctx context.Context, a *args) error {
	inner := *r
	inner.ctx = ctx
	return attempt(func() { inner.do(a) })
}

// limited applies the timeout option of a command.
func (r *runner) limited(o options) (context.Context, context.CancelFunc) {
	if d := o.duration("timeout"); d > 0 {
		return context.WithTimeout(r.ctx, d*r.patience)
	}
	return r.ctx, func() {}
}

// assetFile writes a test file to disk with a fixed time.
func (r *runner) assetFile(name string) string {
	data, err := testserver.Asset(name)
	check(err)
	path := filepath.Join(r.t.TempDir(), filepath.Base(name))
	check(os.WriteFile(path, data, 0o600))
	stamp := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	check(os.Chtimes(path, stamp, stamp))
	return path
}
