// Package bridge gives saltimbanquetest and steps what they need of package saltimbanque, and what would
// only confuse other programs. Package saltimbanque sets the functions when the program
// starts. It cannot be imported here, so the types are in the comments.
package bridge

import (
	"context"
	"io"
	"time"
)

// The target is an *Expectation or a *PageExpectation.
var (
	// IsNot reports whether the expectation is inverted.
	IsNot func(target any) bool

	// StillPicture returns a picture that is equal to the one before it. options is a
	// []CompareOption.
	StillPicture func(ctx context.Context, target, options any) ([]byte, error)

	// StillAria returns the accessible content as YAML, once it is the same twice.
	StillAria func(ctx context.Context, target any) (string, error)

	// HoldsSecret reports whether a text has a secret of a *BrowserContext.
	HoldsSecret func(context any, text string) bool
)

var (
	// RecordVideo films a *Page until stop, which writes the file and says what is in it. Nothing is
	// filmed, and err says why, when the context knows a secret that the video may not show, or
	// when the machine cannot make such a file.
	RecordVideo func(ctx context.Context, page any, v Video) (stop func(context.Context, io.Writer) (VideoFile, error), err error)

	// Videos returns the []*Video of all pages that a *BrowserContext had.
	Videos func(context any) any

	// DropVideos ends them and throws them away.
	DropVideos func(context any)
)

// Video says how RecordVideo films a page.
type Video struct {
	Format        string // mp4, webm or gif
	Quality       string // low, medium or high; high when empty
	Width, Height int    // of the picture; 0 for the size of the page
	FPS           int
	ShowActions   bool
	WithSecrets   bool
	MaxBytes      int64 // of the file; 0 for no limit

	// Cancelled is closed when nobody waits for a conversion any longer. It can be nil.
	Cancelled <-chan struct{}
}

// VideoFile is what the stop of RecordVideo has written.
type VideoFile struct {
	Width, Height int
	Duration      time.Duration
	Bytes         int64
	Note          string // why the file is that of the browser, and not of the quality that was asked for
}

// ActionLabel is the key in the context of an action for how a video shows it, a *Label. With nil,
// the action is not shown.
type ActionLabel struct{}

// Label says how a video shows an action.
type Label struct {
	Title string
	// Hold stops the time limits of the action while it is shown.
	Hold func() (release func())
}

// WithoutMarks calls fn while the page of a *Page shows nothing of a video that shows the actions.
var WithoutMarks func(ctx context.Context, page any, fn func() error) error

// TempDir makes a private directory where the option WorkDir of the browser of a *BrowserContext
// says. When the program ends without remove, the next browser removes it.
var TempDir func(context any) (dir string, remove func() error, err error)

// SaveTrace makes the recording of a *Tracing write its file when the context closes before
// Stop.
var SaveTrace func(tracing any, path string)

// PageError is an exception that no script has caught, or a promise that was rejected.
type PageError struct {
	Name, Message string
	Stack         string
	URL           string // of the script
	Line, Column  int
}

var (
	// WatchErrors tells of each error of all pages of a *BrowserContext, until stop. page is a
	// *Page, also one that the program has not met yet. fn runs before the browser hears anything
	// else, so it neither waits nor calls the page.
	WatchErrors func(context any, fn func(page any, e PageError)) (stop func())

	// AwaitErrors returns when WatchErrors has told of what a *Page did so far. A page that does
	// not answer does not hold it up.
	AwaitErrors func(ctx context.Context, page any)
)

// MatchText reports whether a regular expression of JavaScript finds something in a text. An
// expression that Go does not have runs in a *Page.
var MatchText func(ctx context.Context, page any, expression, text string) (bool, error)

// GoHistory is GoBack of a *Page for delta -1 and GoForward for 1, but it fails when there is no
// such page. The empty page that a tab starts with is none. status is 0 without a new response.
var GoHistory func(ctx context.Context, page any, delta int) (status int, err error)
