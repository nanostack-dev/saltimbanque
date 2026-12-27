package steps

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/bridge"
)

// fakePage records calls and answers from its hooks.
type fakePage struct {
	name  string
	calls *[]string
	mu    *sync.Mutex

	// on runs for each call of an element or the page: "click button \"A\"".
	on        func(ctx context.Context, call string) error
	texts     map[string]reading // by target
	status    int
	image     []byte
	dialogs   func(dialog) error
	refused   func(name string)
	all       *[]page // the browser context
	announced []page  // about to open
	next      *fakePage
	file      string
	fileName  string
	isShut    bool
	covered   []string
	hidden    []string
	overlays  []string
	clockAt   time.Time
	mocks     []fakeMock // newest first
	responses []fakeResponse
	filmed    []bridge.Video
	filmNote  string
	hears     atomic.Pointer[func(page, bridge.PageError)] // of the errors of pages
}

type fakeMock struct {
	pattern string
	answer  func(context.Context, heldRequest) error
}

type fakeResponse struct {
	method string
	status int
}

func newFake() *fakePage {
	p := &fakePage{
		name: "main", calls: &[]string{}, mu: &sync.Mutex{}, texts: map[string]reading{},
		image: []byte("image"), all: &[]page{},
	}
	*p.all = append(*p.all, p)
	return p
}

// opens prepares the page that the next popup or click opens.
func (p *fakePage) child(name string) *fakePage {
	c := newFake()
	c.name, c.calls, c.mu, c.all, c.on = name, p.calls, p.mu, p.all, p.on
	return c
}

func (p *fakePage) call(ctx context.Context, format string, args ...any) error {
	text := fmt.Sprintf(format, args...)
	if p.name != "main" {
		text = p.name + ": " + text
	}
	p.mu.Lock()
	*p.calls = append(*p.calls, text)
	p.mu.Unlock()
	if p.on != nil {
		if err := p.on(ctx, text); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (p *fakePage) open(ctx context.Context, address string) (int, error) {
	return p.status, p.call(ctx, "goto %s", address)
}
func (p *fakePage) move(ctx context.Context, to Direction) (int, error) {
	return p.status, p.call(ctx, "go %s", to)
}

func (p *fakePage) watchErrors(fn func(page, bridge.PageError)) (stop func()) {
	p.hears.Store(&fn)
	return func() { p.hears.Store(nil) }
}

// failed tells of an error when somebody listens.
func (p *fakePage) failed(at page, e bridge.PageError) {
	if fn := p.hears.Load(); fn != nil {
		(*fn)(at, e)
	}
}
func (p *fakePage) awaitErrors(context.Context) {}

func (p *fakePage) finds(ctx context.Context, pattern, text string) (bool, error) {
	if err := p.call(ctx, "find %s", pattern); err != nil {
		return false, err
	}
	return regexp.MustCompile(pattern).MatchString(text), nil
}

func (p *fakePage) press(ctx context.Context, key string) error { return p.call(ctx, "press %s", key) }
func (p *fakePage) expectURL(ctx context.Context, pattern string) error {
	return p.call(ctx, "expect url %s", pattern)
}
func (p *fakePage) expectAria(ctx context.Context, template string) error {
	return p.call(ctx, "expect aria %q", template)
}

func (p *fakePage) expectTitle(ctx context.Context, want *Text) error {
	return p.call(ctx, "expect title %s", flowValue(want))
}

func (p *fakePage) popup(ctx context.Context, action func(context.Context) error) (page, error) {
	if err := action(ctx); err != nil {
		return nil, err
	}
	if p.next == nil {
		<-ctx.Done()
		return nil, &saltimbanque.Error{Op: "popup", Kind: saltimbanque.ErrExpectation, Reason: "no page opened", Err: ctx.Err()}
	}
	*p.all = append(*p.all, p.next)
	return p.next, nil
}

func (p *fakePage) download(ctx context.Context, action func(context.Context) error) (download, error) {
	return fakeDownload{p.file, p.fileName}, action(ctx)
}

func (p *fakePage) watch(answer func(dialog) error, refused func(name string)) (stop func()) {
	p.dialogs, p.refused = answer, refused
	return func() { p.dialogs, p.refused = nil, nil }
}

func (p *fakePage) intercept(ctx context.Context, pattern string, answer func(context.Context, heldRequest) error) (func(), error) {
	if err := p.call(ctx, "mock %s", pattern); err != nil {
		return nil, err
	}
	p.mocks = append([]fakeMock{{pattern, answer}}, p.mocks...)
	return func() {
		p.mocks = slices.DeleteFunc(p.mocks, func(m fakeMock) bool { return m.pattern == pattern })
	}, nil
}

func (p *fakePage) group(name string) (end func()) {
	_ = p.call(context.Background(), "group %s", name)
	return func() { _ = p.call(context.Background(), "end of group") }
}

func (p *fakePage) record(ctx context.Context, file recording) (func(context.Context) error, error) {
	if err := p.call(ctx, "record %s", file.what); err != nil {
		return nil, err
	}
	return func(ctx context.Context) error {
		if err := p.call(ctx, "stop recording"); err != nil {
			return err
		}
		_, err := io.WriteString(file.to, "{}")
		return err
	}, nil
}

func (p *fakePage) film(ctx context.Context, v bridge.Video) (func(context.Context, io.Writer) (bridge.VideoFile, error), error) {
	p.filmed = append(p.filmed, v)
	if err := p.call(ctx, "record Video"); err != nil {
		return nil, err
	}
	return func(ctx context.Context, to io.Writer) (bridge.VideoFile, error) {
		if err := p.call(ctx, "stop recording"); err != nil {
			return bridge.VideoFile{}, err
		}
		_, err := io.WriteString(to, "{}")
		return bridge.VideoFile{Width: 640, Height: 360, Duration: 1500 * time.Millisecond, Bytes: 2, Note: p.filmNote}, err
	}, nil
}

func (p *fakePage) authenticate(ctx context.Context, login saltimbanque.HTTPCredentials) (func(), error) {
	stop := func() { _ = p.call(context.Background(), "no login") }
	return stop, p.call(ctx, "login %s %s %s", login.Origin, login.Username, login.Password)
}

func (p *fakePage) responds(ctx context.Context, pattern string, fits func(string, int, string) bool, action func(context.Context) error) error {
	if err := action(ctx); err != nil {
		return err
	}
	for _, r := range p.responses {
		if err := p.call(ctx, "response %s %d for %s", r.method, r.status, pattern); err != nil {
			return err
		}
		if fits(r.method, r.status, "https://shop.example/api") {
			return nil
		}
	}
	<-ctx.Done()
	return &saltimbanque.Error{Op: "wait for an event", Kind: saltimbanque.ErrExpectation, Reason: "no such event came", Err: ctx.Err()}
}

func (p *fakePage) closeOverlay(when, click []lookup) (stop func()) {
	text := p.find(when).(fakeElement).name + " -> " + p.find(click).(fakeElement).name
	p.overlays = append(p.overlays, text)
	return func() { p.overlays = append(p.overlays, "stop "+text) }
}

func (p *fakePage) siblings() []page {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(*p.all)
}
func (p *fakePage) opening() []page {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.announced)
}
func (p *fakePage) browser() string            { return "chromium" }
func (p *fakePage) address() string            { return "https://shop.example/" + p.name }
func (p *fakePage) closed() bool               { return p.isShut }
func (p *fakePage) public() *saltimbanque.Page { return nil }

func (p *fakePage) clockStart() (time.Time, bool) { return p.clockAt, !p.clockAt.IsZero() }
func (p *fakePage) installClock(ctx context.Context, at time.Time) error {
	p.clockAt = at
	return p.call(ctx, "install the clock at %s", at.Format(time.RFC3339))
}
func (p *fakePage) clock(ctx context.Context, change ClockChange) error {
	return p.call(ctx, "clock %s", change)
}

func (p *fakePage) hide(secret string) { p.hidden = append(p.hidden, secret) }

func (p *fakePage) screenshot(ctx context.Context, cover []element) ([]byte, error) {
	p.covered = nil
	for _, c := range cover {
		p.covered = append(p.covered, c.(fakeElement).name)
	}
	return p.image, p.call(ctx, "screenshot")
}

func (p *fakePage) find(path []lookup) element {
	var names []string
	for _, hop := range path {
		name := hop.target.String()
		if hop.frame {
			name = "frame " + name
		}
		names = append(names, name)
	}
	return fakeElement{p, strings.Join(names, " > ")}
}

type fakeElement struct {
	p    *fakePage
	name string
}

func (e fakeElement) click(ctx context.Context, how clickOptions) error {
	extra := ""
	if how.button != "" || how.count != 0 || how.modifiers != nil || how.position != nil {
		extra = fmt.Sprintf(" %s %d %v %v", how.button, how.count, how.modifiers, *how.position)
	}
	return e.p.call(ctx, "click %s%s", e.name, extra)
}
func (e fakeElement) fill(ctx context.Context, value string, secret bool) error {
	if secret {
		return e.p.call(ctx, "fill %s = %s (secret)", e.name, value)
	}
	return e.p.call(ctx, "fill %s = %s", e.name, value)
}
func (e fakeElement) press(ctx context.Context, key string) error {
	return e.p.call(ctx, "press %s on %s", key, e.name)
}
func (e fakeElement) setChecked(ctx context.Context, on bool) error {
	return e.p.call(ctx, "check %s = %t", e.name, on)
}
func (e fakeElement) hover(ctx context.Context) error { return e.p.call(ctx, "hover %s", e.name) }
func (e fakeElement) dragTo(ctx context.Context, to element) error {
	return e.p.call(ctx, "drag %s to %s", e.name, to.(fakeElement).name)
}
func (e fakeElement) dragBy(ctx context.Context, way Position) error {
	return e.p.call(ctx, "drag %s by %g, %g", e.name, way.X, way.Y)
}
func (e fakeElement) choose(ctx context.Context, c saltimbanque.Choice) error {
	switch {
	case c.Value != nil:
		return e.p.call(ctx, "select %s value %s", e.name, *c.Value)
	case c.Index != nil:
		return e.p.call(ctx, "select %s index %d", e.name, *c.Index)
	}
	return e.p.call(ctx, "select %s label %s", e.name, c.Label)
}
func (e fakeElement) upload(ctx context.Context, files []saltimbanque.File) error {
	for _, f := range files {
		body, _ := io.ReadAll(f.Body)
		if err := e.p.call(ctx, "upload %s %s %s", e.name, f.Name, body); err != nil {
			return err
		}
	}
	return nil
}
func (e fakeElement) expect(ctx context.Context, want assertion) error {
	return e.p.call(ctx, "expect %s %s %q %d", e.name, want.kind, want.text, want.n)
}
func (e fakeElement) look(ctx context.Context, want assertion) (holds bool, text string, err error) {
	return true, "", e.expect(ctx, want)
}
func (e fakeElement) read(ctx context.Context, attribute, pattern string) (reading, error) {
	err := e.p.call(ctx, "read %s %s", e.name, attribute)
	e.p.mu.Lock()
	defer e.p.mu.Unlock()
	got := e.p.texts[e.name]
	if m := regexp.MustCompile(pattern).FindStringSubmatch(got.text); len(m) == 2 {
		got.matched, got.part = true, m[1]
	}
	return got, err
}

type fakeDownload struct{ content, name string }

func (d fakeDownload) SuggestedName() string { return cmp.Or(d.name, "file.txt") }
func (d fakeDownload) URL() string           { return "https://shop.example/file" }
func (d fakeDownload) Open(context.Context) (io.ReadCloser, error) {
	if d.content == "" {
		return nil, errors.New("the download failed")
	}
	return io.NopCloser(strings.NewReader(d.content)), nil
}

type fakeDialog struct {
	typ, message string
	answer       string
}

func (d *fakeDialog) Type() string    { return d.typ }
func (d *fakeDialog) Message() string { return d.message }
func (d *fakeDialog) Accept(text ...string) error {
	d.answer = "accept " + strings.Join(text, "")
	return nil
}
func (d *fakeDialog) Dismiss() error { d.answer = "dismiss"; return nil }
