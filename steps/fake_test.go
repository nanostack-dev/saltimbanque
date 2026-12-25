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

	"github.com/nanostack-dev/saltimbanque"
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
func (p *fakePage) press(ctx context.Context, key string) error { return p.call(ctx, "press %s", key) }
func (p *fakePage) expectURL(ctx context.Context, pattern string) error {
	return p.call(ctx, "expect url %s", pattern)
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
