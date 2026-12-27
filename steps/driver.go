package steps

import (
	"context"
	"io"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/bridge"
)

// The runner talks to a browser through these small interfaces. engine.go
// implements them with package saltimbanque, the tests with a fake.

type page interface {
	open(ctx context.Context, address string) (status int, err error)
	// move goes back or forward in the history. status is 0 when no new answer came.
	move(ctx context.Context, to Direction) (status int, err error)
	find(path []lookup) element
	press(ctx context.Context, key string) error
	expectURL(ctx context.Context, pattern string) error
	expectTitle(ctx context.Context, want *Text) error
	expectAria(ctx context.Context, template string) error
	popup(ctx context.Context, action func(context.Context) error) (page, error)
	download(ctx context.Context, action func(context.Context) error) (download, error)
	// watch calls answer for each dialog and refused for each download that no step
	// declares, until stop is called.
	watch(answer func(dialog) error, refused func(name string)) (stop func())
	// watchErrors tells of each error that no script of a page of the browser context has caught,
	// until stop. fn neither waits nor calls a page.
	watchErrors(fn func(page, bridge.PageError)) (stop func())
	// awaitErrors returns when watchErrors has told of what the page did so far.
	awaitErrors(ctx context.Context)
	// finds reports whether a JavaScript pattern finds something in a text.
	finds(ctx context.Context, pattern, text string) (bool, error)
	// intercept gives answer each request of the browser context to such an address.
	intercept(ctx context.Context, pattern string, answer func(context.Context, heldRequest) error) (stop func(), err error)
	// authenticate answers a site that asks for a login.
	authenticate(ctx context.Context, login saltimbanque.HTTPCredentials) (stop func(), err error)
	// responds runs action and waits for an answer to a request that comes of it.
	responds(ctx context.Context, pattern string, fits func(method string, status int, address string) bool, action func(context.Context) error) error
	// record makes the file of a field of Options, such as HAR, from now on. stop copies it to
	// its writer.
	record(ctx context.Context, file recording) (stop func(context.Context) error, err error)
	// film records a video of the page from now on. stop writes it.
	film(ctx context.Context, v bridge.Video) (stop func(context.Context, io.Writer) (bridge.VideoFile, error), err error)
	// group puts what happens until end under a name in the trace.
	group(name string) (end func())
	// closeOverlay clicks on an element whenever another one is visible, until stop is called.
	closeOverlay(when, click []lookup) (stop func())
	siblings() []page // all open pages of the browser context
	opening() []page  // pages that are about to be siblings
	browser() string  // chromium, firefox or webkit
	address() string
	closed() bool
	// hide keeps a secret out of the errors, logs and pictures of the browser context.
	hide(secret string)
	// screenshot covers these elements, password fields with a value that shows, and what hide got.
	screenshot(ctx context.Context, cover []element) ([]byte, error)
	public() *saltimbanque.Page

	// The clock is that of all pages of the browser context.
	clockStart() (at time.Time, there bool)
	installClock(ctx context.Context, at time.Time) error
	clock(ctx context.Context, change ClockChange) error
}

// lookup is one hop on the way to an element. After a frame, the search goes on
// inside the iframe.
type lookup struct {
	target Target
	frame  bool
}

type element interface {
	click(ctx context.Context, how clickOptions) error
	fill(ctx context.Context, value string, secret bool) error
	press(ctx context.Context, key string) error
	setChecked(ctx context.Context, on bool) error
	hover(ctx context.Context) error
	dragTo(ctx context.Context, to element) error
	dragBy(ctx context.Context, way Position) error
	choose(ctx context.Context, choice saltimbanque.Choice) error
	upload(ctx context.Context, files []saltimbanque.File) error
	expect(ctx context.Context, want assertion) error
	// look compares the text that a person sees, once. text is the start of it.
	look(ctx context.Context, want assertion) (holds bool, text string, err error)
	// read returns the text, the value of a field, or an attribute. pattern is a
	// JavaScript pattern with one group, or empty.
	read(ctx context.Context, attribute, pattern string) (reading, error)
}

type clickOptions struct {
	button    string
	count     int
	modifiers []string
	position  *Position
}

// assertion is one check of an element. Kind is a State or one of the constants.
type assertion struct {
	kind string
	text string
	n    int
}

const (
	hasValue = "value"
	hasCount = "count"
	hasAria  = "aria"
	// These go to look.
	hasText      = "text"
	containsText = "contains"
	matchesText  = "matches"
)

type reading struct {
	text     string
	found    bool   // false when the attribute does not exist
	password bool   // the text is the value of a password field
	matched  bool   // the pattern matches
	part     string // what the group of the pattern holds
	tooLong  bool   // the text is over the limit and left out
}

type dialog interface {
	Type() string
	Message() string
	Accept(text ...string) error
	Dismiss() error
}

type download interface {
	SuggestedName() string
	URL() string
	Open(ctx context.Context) (io.ReadCloser, error)
}
