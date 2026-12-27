package saltimbanque

import (
	"context"
	"errors"
	"fmt"
)

// Page is a tab or a popup. Several goroutines may use one page: it has one mouse, one
// keyboard and one focus, so what needs them runs one after the other.
//
//saltimbanquetest:wrap nil
type Page struct{ pageState }

// Goto opens an address and waits for the load event. The response is nil for a
// same-document navigation. A 404 is a response, not an error.
func (p *Page) Goto(ctx context.Context, url string, opts ...GotoOption) (*Response, error) {
	return p.mainFrame().Goto(ctx, url, opts...)
}

// navigate runs a navigation with its options, limit and error.
func (f *Frame) navigate(ctx context.Context, op, target string, opts []GotoOption, run func(context.Context, gotoConfig) (*Response, error)) (res *Response, err error) {
	p := f.page
	err = f.do(ctx, op, target, ErrNavigation, func(ctx context.Context) error {
		cfg, err := newGotoConfig(opts)
		if err != nil {
			return err
		}
		if cfg.referer != "" && p.sendsReferer() {
			return fmt.Errorf("%w: SetHeaders or the option Headers has a Referer already", ErrInvalid)
		}
		if cfg.keepBody {
			release, err := p.keepBodies(ctx)
			if err != nil {
				return err
			}
			defer release()
		}
		p.awaitCopies(ctx)
		res, err = run(ctx, cfg)
		switch refused := f.refusal(target, res); {
		case errors.Is(refused, ErrBlocked):
			res = nil
			return p.fail(op, target, ErrBlocked, refused.Error(), refused)
		case refused != nil && err != nil: // by the proxy, of which the browser knows nothing
			return p.fail(op, target, ErrNavigation, refused.Error(), refused)
		}
		if err != nil {
			if p.isClosing() && errorKind(err) == nil {
				err = errPageClosed // the browser calls it net::ERR_ABORTED
			}
			return err
		}
		if cfg.keepBody && res != nil {
			p.browser.mu.Lock()
			res.keep()
			p.browser.mu.Unlock()
			p.awaitCopies(ctx)
		}
		return nil
	})
	return res, err
}

// Reload loads the page again.
func (p *Page) Reload(ctx context.Context, opts ...GotoOption) (*Response, error) {
	return p.mainFrame().navigate(ctx, "reload", "", opts, p.reload)
}

// GoBack goes back in history and waits for the load event. A link in an iframe has made an entry
// too: then it waits for the iframe. The response is nil when there is no entry, inside one
// document, and for a page that comes from the back-forward cache.
func (p *Page) GoBack(ctx context.Context, opts ...GotoOption) (*Response, error) {
	return p.goHistory(ctx, "go back", -1, opts)
}

// GoForward goes forward in history, as GoBack goes back.
func (p *Page) GoForward(ctx context.Context, opts ...GotoOption) (*Response, error) {
	return p.goHistory(ctx, "go forward", 1, opts)
}

func (p *Page) goHistory(ctx context.Context, op string, delta int, opts []GotoOption) (*Response, error) {
	return p.mainFrame().navigate(ctx, op, "", opts, func(ctx context.Context, cfg gotoConfig) (*Response, error) {
		return p.history(ctx, delta, cfg)
	})
}

// URL returns the current address of the main frame.
func (p *Page) URL() string { return p.mainFrame().currentURL() }

// Title reads the document title.
func (p *Page) Title(ctx context.Context) (string, error) { return p.mainFrame().Title(ctx) }

// Content returns the HTML of the main frame.
func (p *Page) Content(ctx context.Context, opts ...ContentOption) (string, error) {
	return p.mainFrame().Content(ctx, opts...)
}

// SetContent replaces the HTML of the main frame and waits for load. Of the options only
// Until works here.
func (p *Page) SetContent(ctx context.Context, html string, opts ...GotoOption) error {
	return p.mainFrame().SetContent(ctx, html, opts...)
}

// WaitForURL waits until the address matches: a string with * and ** as in a
// glob, a Regex, or a func(url string) bool. It then waits for the load event, as Goto
// does, or for the state of Until.
func (p *Page) WaitForURL(ctx context.Context, pattern any, opts ...GotoOption) error {
	return p.mainFrame().WaitForURL(ctx, pattern, opts...)
}

// WaitForLoadState waits until the current document reached a state.
func (p *Page) WaitForLoadState(ctx context.Context, w WaitUntil) error {
	return p.mainFrame().WaitForLoadState(ctx, w)
}

// Evaluate runs a JavaScript expression or function in the page and decodes its
// JSON result into out, which may be nil.
func (p *Page) Evaluate(ctx context.Context, js string, out any, args ...any) error {
	return p.mainFrame().Evaluate(ctx, js, out, args...)
}

// Popup runs action and returns the first page that p opens meanwhile. A page that
// was already opening is left out. Calls of Popup and Download on one page must not
// overlap: one could get what belongs to another.
func (p *Page) Popup(ctx context.Context, action func(context.Context) error) (*Page, error) {
	return expectArrival(ctx, p, "popup", &p.popupWaiters, action)
}

// Download runs action and returns the first file that the browser announces
// meanwhile. One that it announces while no Download call waits is refused, see
// OnDownload and AcceptDownloads.
//
// The browser announces a file when the server answers, and for a link with the
// download attribute it tells nothing before. So a click just before the call, whose
// file nobody wants, can give its file to the call. Download.URL tells which file it
// is. Calls of Popup and Download on one page must not overlap: one could get what
// belongs to another.
func (p *Page) Download(ctx context.Context, action func(context.Context) error) (*Download, error) {
	if err := p.context.takesFiles(); err != nil {
		return nil, p.do(ctx, "download", "", func(context.Context) error { return err })
	}
	allow := func(n int) {
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		p.context.allowDownloads(n)
	}
	allow(+1)
	defer allow(-1)
	return expectArrival(ctx, p, "download", &p.downloadWaiters, action)
}

// WaitForRequest runs action and returns the first request that matches: an address pattern
// as in WaitForURL, or a func(*Request) bool.
func (p *Page) WaitForRequest(ctx context.Context, match any, action func(context.Context) error) (*Request, error) {
	return waitFor(ctx, p, &p.requestLookouts, wanted[*Request]{"request", match, (*Request).URL, func(*Request) {}}, action)
}

// WaitForResponse runs action and returns the first response that matches: an address
// pattern as in WaitForURL, or a func(*Response) bool. It returns when the headers are
// there. Body, Text and JSON wait for the rest and work at any later time. The function
// gets one response after the other, so it should look at the address before it reads a body.
//
//	paid, err := page.WaitForResponse(ctx, "**/api/pay", func(ctx context.Context) error {
//		return page.GetByRole("button", saltimbanque.Name("Pay")).Click(ctx)
//	})
func (p *Page) WaitForResponse(ctx context.Context, match any, action func(context.Context) error) (*Response, error) {
	return waitFor(ctx, p, &p.responseLookouts, wanted[*Response]{"response", match, (*Response).URL, (*Response).keep}, action)
}

// Screenshot captures the page, at most 25 million pixels.
func (p *Page) Screenshot(ctx context.Context, opts ...ScreenshotOption) ([]byte, error) {
	var image []byte
	err := p.do(ctx, "screenshot", "", func(ctx context.Context) (err error) {
		cfg, err := newScreenshotConfig(opts)
		if err == nil {
			image, err = p.screenshotPage(ctx, cfg)
		}
		return err
	})
	return image, err
}

// Keyboard sends keys to the focused element.
func (p *Page) Keyboard() *Keyboard { return &Keyboard{p} }

// Mouse moves and clicks at page coordinates.
func (p *Page) Mouse() *Mouse { return &Mouse{p} }

// Touchscreen touches page coordinates.
func (p *Page) Touchscreen() *Touchscreen { return &Touchscreen{p} }

// Context returns the context of the page.
func (p *Page) Context() *BrowserContext { return p.context }

// Opener returns the page that opened this one, or nil when there is none or it is closed.
func (p *Page) Opener() *Page {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	if p.opener == nil || errors.Is(p.opener.gone, ErrClosed) {
		return nil
	}
	return p.opener
}

// Closed reports whether the page is closed or crashed.
func (p *Page) Closed() bool {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	return p.gone != nil
}

// isClosing reports whether the program has begun to close the page.
func (p *Page) isClosing() bool {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	return p.closing || p.context.closing || p.browser.closing
}
