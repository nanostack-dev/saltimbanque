package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// errorPageLimit is how long a failed navigation waits for the browser to show
// its error page, so that the late commit does not disturb the next step.
const errorPageLimit = 500 * time.Millisecond

// goTo navigates a frame. It follows Playwright's Frame.gotoImpl (server/frames.ts),
// which fails when the error page of an earlier navigation commits late.
func (f *Frame) goTo(ctx context.Context, address, referer string, until WaitUntil) (*Response, error) {
	if err := f.page.awaitRefusal(ctx); err != nil {
		return nil, err
	}
	mu := &f.page.browser.mu
	mu.Lock()
	events := f.collect() // before the command: its events can overtake the reply
	earlier := f.pending
	downloads := f.page.downloads
	mu.Unlock()
	defer func() {
		mu.Lock()
		events.stop()
		mu.Unlock()
	}()

	id, err := f.page.driver.Navigate(ctx, f.currentID(), address, referer)
	err = f.page.driverError(err)
	refused, isRefused := errors.AsType[*driver.LoadError](err)
	switch {
	case errors.Is(err, errContextLost):
		// An iframe that comes back to the process of its parent closes the session
		// that would have answered. Its next document is the one asked for.
		n, err := f.awaitNavigation(ctx, events)
		if err != nil {
			return nil, err
		}
		return f.finish(ctx, n.doc, until)
	case errors.Is(err, errDownload):
		f.awaitDownload(ctx, downloads)
		return nil, err
	case isRefused:
		f.failedNavigation(ctx, events, id, refused)
		return nil, err
	case err != nil:
		return nil, phase("the server did not answer", err)
	case id == "":
		return nil, f.awaitSameDocument(ctx, events, address)
	}
	doc, err := f.awaitDocument(ctx, events, id, earlier)
	if err != nil {
		return nil, err
	}
	return f.finish(ctx, doc, until)
}

func (p *Page) downloadsSoFar() int {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	return p.downloads
}

// awaitDownload waits until the browser has announced a download, which is after its
// answer. Else the next call of Download would get this one.
func (f *Frame) awaitDownload(ctx context.Context, before int) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_ = f.await(ctx, func() bool { return f.page.downloads != before })
}

func (f *Frame) currentID() driver.FrameID {
	f.page.browser.mu.Lock()
	defer f.page.browser.mu.Unlock()
	return f.id
}

// phase says what a navigation was waiting for when its time ran out.
func phase(what string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: %w", what, err)
	}
	return err
}

// failedNavigation notes a refused navigation and gives its error page a moment to commit.
func (f *Frame) failedNavigation(ctx context.Context, events *navCollector, id driver.NavigationID, reason *driver.LoadError) {
	mu := &f.page.browser.mu
	mu.Lock()
	f.failed[id] = true
	f.abort(id, reason.Reason, reason.Canceled)
	mu.Unlock()
	if id == "" || reason.Canceled {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, errorPageLimit)
	defer cancel()
	// Nobody depends on this wait: the commit is recognised whenever it comes.
	_ = f.await(ctx, func() bool { return events.committed(id) != nil })
}

func (c *navCollector) committed(id driver.NavigationID) *document {
	for _, e := range c.events {
		if e.doc != nil && e.doc.id == id && e.err == "" {
			return e.doc
		}
	}
	return nil
}

// awaitDocument waits until the document commits. Another document that takes its
// place is an error, except one that was already on its way before.
func (f *Frame) awaitDocument(ctx context.Context, events *navCollector, id driver.NavigationID, earlier *document) (*document, error) {
	var doc *document
	var failure error
	err := f.await(ctx, func() bool {
		for _, e := range events.events {
			switch {
			case e.doc == nil || e.late:
			// First, because our request can have taken the place of an earlier wish.
			case e.doc.id == id && e.err != "":
				failure = errors.New(e.err)
				return true
			case e.doc.id == id:
				doc = e.doc
				return true
			case e.doc.same(earlier):
			case e.err == "":
				failure = fmt.Errorf("interrupted by another navigation to %q", e.url)
				return true
			}
		}
		return false
	})
	if err != nil {
		return nil, phase("the new document did not commit", err)
	}
	return doc, failure
}

// awaitSameDocument waits until the address of the frame changed without a new
// document, as for goto("#part").
func (f *Frame) awaitSameDocument(ctx context.Context, events *navCollector, address string) error {
	want := fragment(address)
	start := time.Now()
	settled := time.AfterFunc(errorPageLimit, func() {
		f.page.browser.mu.Lock()
		defer f.page.browser.mu.Unlock()
		f.page.notify()
	})
	defer settled.Stop()
	err := f.await(ctx, func() bool {
		for _, e := range events.events {
			if e.err == "" && fragment(e.url) == want {
				return true
			}
		}
		// The page can change the address again at once, or it had it before.
		return fragment(f.url) == want || time.Since(start) >= errorPageLimit
	})
	return phase("the address did not change", err)
}

func fragment(address string) string {
	_, part, _ := strings.Cut(address, "#")
	if plain, err := url.PathUnescape(part); err == nil {
		return plain
	}
	return part
}

// finish waits for the state of the frame's current document, which can be a later
// one after a redirect by script, and returns the response of doc.
func (f *Frame) finish(ctx context.Context, doc *document, until WaitUntil) (*Response, error) {
	if err := f.awaitState(ctx, until); err != nil {
		return nil, err
	}
	if doc == nil || doc.request == nil {
		return nil, nil //nolint:nilnil // a document without a request, such as about:blank
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var res *Response
	_ = f.page.await(ctx, func() bool {
		res = doc.request.response
		return res != nil || doc.request.ended
	})
	return res, nil
}

func (f *Frame) awaitState(ctx context.Context, until WaitUntil) error {
	err := f.await(ctx, func() bool { return f.reached(until) })
	return phase(fmt.Sprintf("the page did not reach %q", until), err)
}

// awaitNavigation waits for the next document of the frame.
func (f *Frame) awaitNavigation(ctx context.Context, events *navCollector) (navigation, error) {
	var found navigation
	err := f.await(ctx, func() bool {
		for _, e := range events.events {
			if e.late || e.doc == nil && e.err == "" {
				continue
			}
			found = e
			return true
		}
		return false
	})
	if err != nil {
		return found, phase("no navigation", err)
	}
	if found.err != "" {
		return found, errors.New(found.err)
	}
	return found, nil
}

var errOnlyGotoRefers = fmt.Errorf("%w: only Goto can send a Referer of the program", ErrInvalid)

func (p *Page) reload(ctx context.Context, cfg gotoConfig) (*Response, error) {
	if cfg.referer != "" {
		return nil, errOnlyGotoRefers
	}
	if err := p.awaitRefusal(ctx); err != nil {
		return nil, err
	}
	f := p.mainFrame()
	mu := &p.browser.mu
	mu.Lock()
	events := f.collect()
	mu.Unlock()
	defer func() {
		mu.Lock()
		events.stop()
		mu.Unlock()
	}()
	if err := p.driver.Reload(ctx); err != nil {
		return nil, p.driverError(err)
	}
	n, err := f.awaitNavigation(ctx, events)
	if err != nil {
		return nil, err
	}
	return f.finish(ctx, n.doc, cfg.until)
}

var (
	errNothingBack    = errors.New("there is nothing to go back to: this is the first page of the history")
	errNothingForward = errors.New("there is nothing to go forward to: this is the last page of the history")
)

// history moves one entry. It reports nil when there is no such entry, or an error when
// cfg.needsEntry is set.
func (p *Page) history(ctx context.Context, delta int, cfg gotoConfig) (*Response, error) {
	if cfg.referer != "" {
		return nil, errOnlyGotoRefers
	}
	if err := p.awaitRefusal(ctx); err != nil {
		return nil, err
	}
	mu := &p.browser.mu
	mu.Lock()
	var all []*navCollector
	earlier := map[*Frame]*document{} // on their way already: the step takes their place
	for _, f := range p.main.subtree() {
		all, earlier[f] = append(all, f.collect()), f.pending
	}
	mu.Unlock()
	defer func() {
		mu.Lock()
		for _, c := range all {
			c.stop()
		}
		mu.Unlock()
	}()
	move, err := p.driver.History(ctx, delta, cfg.needsEntry)
	switch {
	case err != nil:
		return nil, p.driverError(err)
	case !move.Found && cfg.needsEntry && delta < 0:
		return nil, errNothingBack
	case !move.Found && cfg.needsEntry:
		return nil, errNothingForward
	case !move.Found:
		return nil, nil //nolint:nilnil // as in Playwright
	case !move.MaybeInFrame:
		all = all[:1] // an iframe that goes somewhere else meanwhile does not count
	}
	in, n, err := p.awaitMove(ctx, all, earlier, move)
	if err != nil {
		return nil, err
	}
	return in.finish(ctx, n.doc, cfg.until)
}

// awaitMove waits for the navigation that a step in the history causes, in the main frame, which
// is the first, or in an iframe. The page can change its address by itself just before: that
// address is another one.
func (p *Page) awaitMove(ctx context.Context, all []*navCollector, earlier map[*Frame]*document, move driver.Move) (in *Frame, found navigation, err error) {
	err = p.await(ctx, func() bool {
		for _, c := range all {
			for _, e := range c.events {
				isMain := c.frame == p.main
				if e.late || e.doc != nil && e.doc.same(earlier[c.frame]) || isMain && e.doc == nil && e.err == "" && e.url != move.URL {
					continue
				}
				in, found = c.frame, e
				return true
			}
		}
		return false
	})
	switch {
	case err != nil:
		return in, found, phase("no navigation", err)
	case found.err != "":
		return in, found, errors.New(found.err)
	}
	return in, found, nil
}

// waitForURL waits until the address of the frame matches, now or later.
// Addresses that last only a moment count too.
func (f *Frame) waitForURL(ctx context.Context, match urlMatcher) error {
	mu := &f.page.browser.mu
	mu.Lock()
	events := f.collect()
	address := f.url
	mu.Unlock()
	defer func() {
		mu.Lock()
		events.stop()
		mu.Unlock()
	}()
	for seen := 0; ; seen++ {
		ok, err := match(ctx, address)
		if err != nil || ok {
			return err
		}
		var next navigation
		err = f.await(ctx, func() bool {
			if seen < len(events.events) {
				next = events.events[seen]
				return true
			}
			return false
		})
		if err != nil {
			return phase(fmt.Sprintf("the address is still %q", address), err)
		}
		// A navigation that another one replaced says nothing about the next one.
		if next.err != "" && !next.canceled {
			return errors.New(next.err)
		}
		address = next.url
	}
}

// setContent replaces the document. It follows Playwright's Frame.setContent: a
// console message marks the moment in the event stream after which "load" belongs
// to the new content.
func (f *Frame) setContent(ctx context.Context, html string, until WaitUntil) error {
	p := f.page
	x, err := f.context(ctx, utilityWorld)
	if err != nil {
		return err
	}
	tag := "saltimbanque-content-" + randomID()
	opened := false
	mu := &p.browser.mu
	mu.Lock()
	p.contentTags[tag] = func() {
		opened = true
		f.domReady, f.loaded = false, false
	}
	p.watch()
	mu.Unlock()
	defer func() {
		mu.Lock()
		delete(p.contentTags, tag)
		p.watch()
		mu.Unlock()
	}()
	const write = `function(html, tag) {
		document.open();
		console.debug(tag);
		document.write(html);
		document.close();
	}`
	if _, err := x.callFunction(ctx, nil, write, false, []any{html, tag}); err != nil && !errors.Is(err, errContextLost) {
		return err
	}
	err = f.await(ctx, func() bool { return opened && f.reached(until) })
	return phase("the content did not load", err)
}

// pageAddress completes an address given to Goto.
func (p *Page) pageAddress(address string) (string, error) {
	address, u, err := p.config().address(address)
	if err != nil {
		return "", err
	}
	return address, p.checkScheme(u)
}

// address completes an address that the program gives.
func (c *contextConfig) address(address string) (whole string, u *url.URL, err error) {
	if base := c.baseURL; base != "" {
		b, err := url.Parse(base)
		if err != nil {
			return "", nil, fmt.Errorf("%w: base URL: %w", ErrInvalid, withoutAddress(err))
		}
		ref, err := b.Parse(address)
		if err != nil {
			return "", nil, fmt.Errorf("%w: %w", ErrInvalid, withoutAddress(err))
		}
		address = ref.String()
	}
	if strings.HasPrefix(address, "localhost") || strings.HasPrefix(address, "127.0.0.1") {
		address = "http://" + address
	}
	u, err = url.Parse(address)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", ErrInvalid, withoutAddress(err))
	}
	if u.Scheme == "" {
		return "", nil, fmt.Errorf("%w: %q has no scheme such as https://, and the page has no BaseURL", ErrInvalid, address)
	}
	return address, u, nil
}

// withoutAddress returns what is wrong with an address, without the address and the password
// that it can have.
func withoutAddress(err error) error {
	if e, ok := errors.AsType[*url.Error](err); ok {
		return e.Err
	}
	return err
}

// Hosts of chrome:// pages that crash the browser in an isolated context.
// From Playwright's crPage.ts.
var crashingHosts = map[string]bool{"apps": true, "extensions": true, "help": true, "history": true, "password-manager": true, "settings": true}

func (p *Page) checkScheme(u *url.URL) error {
	scheme := strings.ToLower(u.Scheme)
	inner := u
	if scheme == "view-source" {
		if parsed, err := url.Parse(u.Opaque); err == nil {
			inner = parsed
		}
	}
	if strings.EqualFold(inner.Scheme, "chrome") && crashingHosts[strings.ToLower(inner.Hostname())] {
		return fmt.Errorf("%w: %s crashes the browser", ErrInvalid, u)
	}
	if p.browser.dial == nil {
		return nil
	}
	switch scheme {
	case "http", "https", "about", "data", "blob":
		return nil
	}
	// These never reach the network, so the dialer cannot refuse them.
	return fmt.Errorf("%w: only web pages can be opened with the Dialer option, not %s", ErrBlocked, scheme)
}
