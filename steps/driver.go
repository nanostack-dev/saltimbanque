package steps

import (
	"context"
	"io"

	"github.com/nanostack-dev/saltimbanque"
)

// The runner talks to a browser through these small interfaces. engine.go
// implements them with package saltimbanque, the tests with a fake.

type page interface {
	open(ctx context.Context, address string) (status int, err error)
	find(path []lookup) element
	press(ctx context.Context, key string) error
	expectURL(ctx context.Context, pattern string) error
	expectTitle(ctx context.Context, want *Text) error
	popup(ctx context.Context, action func(context.Context) error) (page, error)
	download(ctx context.Context, action func(context.Context) error) (download, error)
	// watch calls answer for each dialog and refused for each download that no step
	// declares, until stop is called.
	watch(answer func(dialog) error, refused func(name string)) (stop func())
	siblings() []page // all open pages of the browser context
	opening() []page  // pages that are about to be siblings
	browser() string  // chromium, firefox or webkit
	address() string
	closed() bool
	// hide keeps a secret out of the errors, logs and pictures of the browser context.
	hide(secret string)
	// screenshot covers these elements, password fields and what hide got.
	screenshot(ctx context.Context, cover []element) ([]byte, error)
	public() *saltimbanque.Page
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
