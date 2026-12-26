// Package bridge gives saltimbanquetest and steps what they need of package saltimbanque, and what would
// only confuse other programs. Package saltimbanque sets the functions when the program
// starts. It cannot be imported here, so the types are in the comments.
package bridge

import (
	"context"
	"io"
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
	// RecordVideo films a *Page until stop, which writes the file: mp4, webm or gif. Nothing is
	// filmed, and err says why, when the context knows a secret and withSecrets is false.
	RecordVideo func(page any, format string, withSecrets bool) (stop func(context.Context, io.Writer) error, err error)

	// Videos returns the []*Video of all pages that a *BrowserContext had.
	Videos func(context any) any

	// DropVideos ends them and throws them away.
	DropVideos func(context any)
)

// TempDir makes a private directory where the option WorkDir of the browser of a *BrowserContext
// says. When the program ends without remove, the next browser removes it.
var TempDir func(context any) (dir string, remove func() error, err error)

// SaveTrace makes the recording of a *Tracing write its file when the context closes before
// Stop.
var SaveTrace func(tracing any, path string)
