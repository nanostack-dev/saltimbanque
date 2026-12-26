package saltimbanque

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// Frame is one document slot of a page: the page itself or an iframe. It has the methods of
// Finder, so frame.GetByRole works like page.GetByRole. A FrameLocator waits for its iframe
// and finds a new one that takes its place, so it is better in most tests; a Frame is for
// scripts, events and addresses.
//
// Once the iframe is taken out of the page, everything fails with "the frame is gone",
// which matches ErrClosed.
//
//saltimbanquetest:wrap nil
type Frame struct{ frameState }

// MainFrame returns the top frame. The methods of Page act on it.
func (p *Page) MainFrame() *Frame { return p.mainFrame() }

// Frames returns all frames, parents before children.
func (p *Page) Frames() []*Frame { return p.frames() }

// Frame returns the first frame with this name, nil when there is none. An iframe has the
// name that it had when its document came.
func (p *Page) Frame(name string) *Frame {
	for _, f := range p.frames() {
		if f.Name() == name {
			return f
		}
	}
	return nil
}

// FrameByURL returns the first frame whose address matches now: a pattern as in WaitForURL.
// It fails with ErrNotFound when there is none, and names the addresses that are there.
func (p *Page) FrameByURL(ctx context.Context, pattern any) (*Frame, error) {
	var found *Frame
	const op = "find frame"
	err := p.do(ctx, op, patternText(pattern), func(ctx context.Context) error {
		match, err := p.urlMatcher(pattern)
		if err != nil {
			return err
		}
		var addresses []string
		for _, f := range p.frames() {
			address := f.URL()
			if ok, err := match(ctx, address); err != nil {
				return err
			} else if ok {
				found = f
				return nil
			}
			addresses = append(addresses, shorten(address))
		}
		return p.fail(op, patternText(pattern), ErrNotFound, "no frame has this address: they have "+strings.Join(addresses, ", "), nil)
	})
	return found, err
}

// Page returns the page of the frame.
func (f *Frame) Page() *Page { return f.page }

// ParentFrame returns the frame around this one, nil for the main frame and for one that
// is gone.
func (f *Frame) ParentFrame() *Frame {
	f.page.browser.mu.Lock()
	defer f.page.browser.mu.Unlock()
	if f.detached {
		return nil
	}
	return f.parent
}

// ChildFrames returns the frames directly inside this one.
func (f *Frame) ChildFrames() []*Frame {
	f.page.browser.mu.Lock()
	defer f.page.browser.mu.Unlock()
	return append([]*Frame{}, f.children...)
}

// Name returns the name of the iframe element, or its id when it has no name, as they were
// when the document came.
func (f *Frame) Name() string {
	f.page.browser.mu.Lock()
	defer f.page.browser.mu.Unlock()
	return f.name
}

// URL returns the current address.
func (f *Frame) URL() string { return f.currentURL() }

// Detached reports whether the frame is gone.
func (f *Frame) Detached() bool {
	f.page.browser.mu.Lock()
	defer f.page.browser.mu.Unlock()
	return f.detached
}

// Owner returns a locator of the iframe element, or nil for the main frame.
func (f *Frame) Owner() *Locator {
	if f.parent == nil {
		return nil
	}
	return f.parent.scope().with(f.ownerSelector())
}

// Goto opens an address in the frame and waits for its load event, as Page.Goto does.
func (f *Frame) Goto(ctx context.Context, url string, opts ...GotoOption) (*Response, error) {
	return f.navigate(ctx, "goto", url, opts, func(ctx context.Context, cfg gotoConfig) (*Response, error) {
		address, err := f.page.pageAddress(url)
		if err != nil {
			return nil, err
		}
		return f.goTo(ctx, address, cfg.referer, cfg.until)
	})
}

// SetContent replaces the HTML and waits for load. Of the options only Until works here.
func (f *Frame) SetContent(ctx context.Context, html string, opts ...GotoOption) error {
	return f.do(ctx, "set content", "", ErrNavigation, func(ctx context.Context) error {
		cfg, err := onlyUntil("SetContent", opts)
		if err != nil {
			return err
		}
		return f.setContent(ctx, html, cfg.until)
	})
}

// Content returns the HTML of the document.
func (f *Frame) Content(ctx context.Context, opts ...ContentOption) (string, error) {
	var cfg contentConfig
	for _, o := range opts {
		o.applyContent(&cfg)
	}
	var html string
	err := f.read(ctx, "read content", fmt.Sprintf("(%s)(%t)", contentJS, cfg.shadow), &html)
	return html, err
}

type contentConfig struct{ shadow bool }

// ContentOption changes what Content returns.
type ContentOption interface{ applyContent(c *contentConfig) }

type contentOption func(*contentConfig)

func (o contentOption) applyContent(c *contentConfig) { o(c) }

// IncludeShadow writes open shadow roots as template elements.
func IncludeShadow() ContentOption { return contentOption(func(c *contentConfig) { c.shadow = true }) }

// Title reads the title of the document.
func (f *Frame) Title(ctx context.Context) (string, error) {
	var title string
	err := f.read(ctx, "read title", "document.title", &title)
	return title, err
}

// WaitForURL waits until the address matches: a string with * and ** as in a
// glob, a Regex, or a func(url string) bool. It then waits for the load event, as Goto
// does, or for the state of Until.
func (f *Frame) WaitForURL(ctx context.Context, pattern any, opts ...GotoOption) error {
	return f.do(ctx, "wait for URL", patternText(pattern), ErrNavigation, func(ctx context.Context) error {
		cfg, err := onlyUntil("WaitForURL", opts)
		if err != nil {
			return err
		}
		match, err := f.page.urlMatcher(pattern)
		if err != nil {
			return err
		}
		if err := f.waitForURL(ctx, match); err != nil {
			return err
		}
		return f.awaitState(ctx, cfg.until)
	})
}

// WaitForLoadState waits until the current document reached a state.
func (f *Frame) WaitForLoadState(ctx context.Context, w WaitUntil) error {
	return f.do(ctx, "wait for load state", string(w), ErrNavigation, func(ctx context.Context) error {
		if err := checkWaitUntil(w); err != nil {
			return err
		}
		return f.awaitState(ctx, w)
	})
}

// Evaluate runs a JavaScript expression or function in the frame and decodes its
// JSON result into out, which may be nil.
func (f *Frame) Evaluate(ctx context.Context, js string, out any, args ...any) error {
	return f.do(ctx, "evaluate", "", nil, func(ctx context.Context) error { return f.evaluateUser(ctx, js, out, args) })
}

// do runs one call of the program with the default limit of actions, or that of navigations,
// and builds its error.
func (f *Frame) do(ctx context.Context, op, target string, kind error, run func(context.Context) error) error {
	p := f.page
	return p.context.perform(ctx, action{op: op, target: target, page: p, frame: f}, func(ctx context.Context) error {
		limit := p.config().actionTimeout
		if errors.Is(kind, ErrNavigation) {
			limit = p.config().navigationTimeout
		}
		ctx, cancel := withDefaultTimeout(ctx, limit)
		defer cancel()
		if err := run(ctx); err != nil {
			return p.fail(op, target, kind, "", f.goneOr(err))
		}
		return nil
	})
}

func (p *Page) do(ctx context.Context, op, target string, run func(context.Context) error) error {
	return p.mainFrame().do(ctx, op, target, nil, run)
}

// goneFrame is the end of an iframe, for a program that holds its Frame. For the others it
// is only a reason to look for the iframe again, see errFrameGone.
type goneFrame struct{}

func (goneFrame) Error() string        { return errFrameGone.Error() }
func (goneFrame) Is(target error) bool { return target == ErrClosed }

// goneOr returns err, or that the frame is gone if that explains it.
func (f *Frame) goneOr(err error) error {
	if errorKind(err) == nil && f.parent != nil && f.Detached() {
		return goneFrame{}
	}
	return err
}

// title is what errors call the frame.
func (f *Frame) title() string {
	f.page.browser.mu.Lock()
	defer f.page.browser.mu.Unlock()
	if f.name != "" {
		return f.name
	}
	return shorten(f.url)
}

// ownerEngine begins a selector that finds the element of a frame. Its body has the id of
// the frame and what errors call it. Before each look a number that the page knows takes
// its place, see spot.owners.
const ownerEngine = "internal:owner="

func (f *Frame) ownerSelector() string {
	return ownerEngine + hex.EncodeToString([]byte(f.currentID())) + "." + hex.EncodeToString([]byte(f.title()))
}

var ownerPart = regexp.MustCompile(ownerEngine + `([0-9a-f]*)\.([0-9a-f]*)`)

// owners returns a selector that the page understands.
func (s *spot) owners(ctx context.Context, selector string) (string, error) {
	var failed error
	selector = ownerPart.ReplaceAllStringFunc(selector, func(part string) string {
		id, _ := hex.DecodeString(ownerPart.FindStringSubmatch(part)[1]) // we wrote it
		s.page.browser.mu.Lock()
		f := s.page.frameIDs[driver.FrameID(id)]
		s.page.browser.mu.Unlock()
		if f == nil {
			failed = goneFrame{}
			return part
		}
		number, err := f.hold(ctx)
		if err != nil {
			failed = f.goneOr(err)
		}
		return fmt.Sprintf("%s%d", ownerEngine, number)
	})
	return s.chosen(ctx, selector, failed)
}

// hold returns the number of the iframe element in its document, for a query.
func (f *Frame) hold(ctx context.Context) (int64, error) {
	el, err := f.owner(ctx)
	if err != nil {
		return 0, err
	}
	defer el.release()
	a, err := f.parent.adapter(ctx)
	if err != nil {
		return 0, err
	}
	if a.ctx != el.ctx {
		return 0, errContextLost
	}
	var r injected.ResolveResult
	err = a.call(ctx, injected.Function(injected.Hold), &r, el)
	return r.ID, err
}

// descend goes from the main frame to root, through the iframes that are there. It gives
// what a FrameLocator finds on its way.
func (s *spot) descend(ctx context.Context, root *Frame) error {
	if root.parent != nil {
		if err := s.descend(ctx, root.parent); err != nil {
			return err
		}
		id, err := root.hold(ctx)
		if err != nil {
			return root.goneOr(err)
		}
		var r injected.ResolveResult
		if err := s.frame.ask(ctx, injected.Resolve, injected.ResolveArgs{Query: s.held(id, 0), IFrame: true}, &r); err != nil {
			return root.goneOr(err)
		}
		if err := s.verdict(r.Result); err != nil {
			return root.goneOr(err)
		}
		s.into(root, r)
	}
	return nil
}
