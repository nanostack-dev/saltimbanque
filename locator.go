package saltimbanque

import (
	"fmt"
	"io"
	"strconv"
)

// Locator describes how to find an element. It is a value without side effects:
// every action looks the element up again, so it never goes stale.
//
//saltimbanquetest:wrap
type Locator struct{ locatorState }

// Finder is what Page, Frame, Locator and FrameLocator share.
type Finder interface {
	// Locator finds by CSS, or by any Playwright selector string.
	Locator(selector string, opts ...LocatorOption) *Locator
	GetByRole(role string, opts ...LocatorOption) *Locator
	GetByLabel(text any, opts ...LocatorOption) *Locator
	GetByText(text any, opts ...LocatorOption) *Locator
	GetByPlaceholder(text any, opts ...LocatorOption) *Locator
	GetByAltText(text any, opts ...LocatorOption) *Locator
	GetByTitle(text any, opts ...LocatorOption) *Locator
	GetByTestID(id any) *Locator
	FrameLocator(selector string) *FrameLocator
}

// FrameLocator finds inside an iframe.
//
//saltimbanquetest:wrap
type FrameLocator struct{ frameLocatorState }

// File is content to upload.
type File struct {
	Name     string
	MIMEType string
	Body     io.Reader
	Path     string // instead of Body: a file on this machine
}

// Rect is a box in page coordinates of the viewport.
type Rect struct{ X, Y, Width, Height float64 }

// First finds only the first of the elements.
func (l *Locator) First() *Locator { return l.with("nth=0") }

// Last finds only the last of the elements.
func (l *Locator) Last() *Locator { return l.with("nth=-1") }

// Nth finds only element i, counted from 0. -1 is the last one.
func (l *Locator) Nth(i int) *Locator { return l.with(fmt.Sprintf("nth=%d", i)) }

// Filter keeps the elements that match all options.
func (l *Locator) Filter(opts ...LocatorOption) *Locator {
	c := newLocatorConfig(opts)
	c.refuseFinderOptions("Filter")
	return l.filter(c)
}

// And matches elements that both locators find.
func (l *Locator) And(other *Locator) *Locator { return l.combine("And", "internal:and", other) }

// Or matches elements that one of the locators finds, in document order.
func (l *Locator) Or(other *Locator) *Locator { return l.combine("Or", "internal:or", other) }

// ContentFrame enters the iframe that this locator finds.
func (l *Locator) ContentFrame() *FrameLocator { return &FrameLocator{frameLocatorState{l}} }

// Page returns the page of the locator.
func (l *Locator) Page() *Page { return l.page }

// String writes the locator as Go code, for errors: getByRole("button", Name("Save")). The
// text of Describe comes before it.
func (l *Locator) String() string {
	text := describeSelector(l.fullSelector())
	if l.root != nil {
		text = "frame(" + strconv.Quote(l.rootName) + ")." + text
	}
	if l.description != "" {
		return l.description + " (" + text + ")"
	}
	return text
}

// First enters the first of the iframes that match.
func (f *FrameLocator) First() *FrameLocator { return f.owner.First().ContentFrame() }

// Last enters the last of the iframes that match.
func (f *FrameLocator) Last() *FrameLocator { return f.owner.Last().ContentFrame() }

// Nth enters iframe i of those that match, counted from 0.
func (f *FrameLocator) Nth(i int) *FrameLocator { return f.owner.Nth(i).ContentFrame() }

// Owner returns the locator of the iframe element itself.
func (f *FrameLocator) Owner() *Locator { return f.owner }
