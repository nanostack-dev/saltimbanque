package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/har"
)

// HARPlayOption changes RouteFromHAR.
type HARPlayOption interface{ applyHARPlay(*harConfig) }

type harConfig struct {
	pattern  any // of the addresses; nil for all
	fallback bool
	minimal  bool
	bodies   string // see HARBodies
}

type harPlayOption func(*harConfig)

func (o harPlayOption) applyHARPlay(c *harConfig) { o(c) }

// HARMatch takes only the requests whose address matches, a pattern as in Page.Route. The
// others do not come to the recording, or are not in it.
func HARMatch(pattern any) HAROption {
	return harOption(func(c *harConfig) { c.pattern = pattern })
}

// HARFallback passes the requests that are not in the recording on, to the route that was
// added before or to the server.
func HARFallback() HARPlayOption { return harPlayOption(func(c *harConfig) { c.fallback = true }) }

// RouteFromHAR answers the requests of the page from a HAR file, or from a zip that holds one.
// A request that is not in the file fails, unless HARFallback passes it on.
//
//	_, err := page.RouteFromHAR(ctx, "testdata/shop.har", saltimbanque.HARMatch("**/api/**"))
//
// An entry of the file answers a request with the same address and method, and for a POST with
// the same body. Of several, the one with the most equal headers does. Redirects of the file
// are followed. A request that failed when it was recorded fails again, and one that had no
// answer yet gets none. Secrets are compared as the file has them, without their text.
//
// It is a route, with the rules of Page.Route.
func (p *Page) RouteFromHAR(ctx context.Context, path string, opts ...HARPlayOption) (*Listener, error) {
	return routeFromHAR(ctx, p, path, opts)
}

// RouteFromHAR is that of Page for all pages of the context, and for its service workers.
func (c *BrowserContext) RouteFromHAR(ctx context.Context, path string, opts ...HARPlayOption) (*Listener, error) {
	return routeFromHAR(ctx, c, path, opts)
}

func routeFromHAR(ctx context.Context, to routed, path string, opts []HARPlayOption) (*Listener, error) {
	cfg := harConfig{pattern: ""}
	for _, o := range opts {
		o.applyHARPlay(&cfg)
	}
	h := &harPlayer{fallback: cfg.fallback}
	r := &rule{of: to, name: path, handler: h.answer, times: math.MaxInt}
	return r.start(ctx, "route from HAR", func() (err error) {
		if r.matches, err = to.routeMatcher(cfg.pattern); err != nil {
			return err
		}
		if h.file, err = har.Open(path); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: record it with Tracing.StartHAR first: %w", ErrInvalid, err)
		} else if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		return nil
	})
}

type harPlayer struct {
	file     *har.File
	fallback bool
}

func (h *harPlayer) answer(ctx context.Context, r *Route) error {
	q := r.request
	asked, secrets := q.asks(), &q.context.secrets
	found, err := h.file.Find(
		har.Question{Method: asked.method, URL: asked.url, Headers: asked.headers, Body: asked.body, HasBody: asked.hasBody},
		har.Secrets{Count: len(secrets.Secrets()), Clean: func(text string) string { return secrets.Text(context.Background(), text) }},
	)
	switch {
	case err != nil:
		return err
	case found == nil && h.fallback:
		return r.Fallback(ctx)
	case found == nil:
		q.remark(fmt.Sprintf("the recording has no answer to this %s request, so it was aborted", asked.method))
		return r.Abort(ctx)
	case q.navigation && found.URL != asked.url:
		// The browser goes there itself, or the page would keep the first address.
		return r.fulfill(ctx, driver.Reply{Status: redirectStatus(asked.method, found.Method), Headers: []driver.Header{{Name: "Location", Value: found.URL}}, Routed: true})
	case found.Status >= 200 && found.Status <= 599:
		answer, err := (&Reply{Status: found.Status, Headers: plainHeaders(found.Headers, asked.method), Body: found.Body}).build()
		if err != nil {
			return err
		}
		return r.fulfill(ctx, answer)
	case found.Failure == "" || found.Failure == "net::ERR_ABORTED": // the end of the recording can have aborted it
		r.leave()
		return nil
	}
	if err := r.Abort(ctx, abortReason(found.Failure)); errors.Is(err, ErrInvalid) {
		return r.Abort(ctx)
	}
	return nil
}

// redirectStatus is the one that turns the method of a request into the next one.
func redirectStatus(from, to string) int {
	if from == to {
		return http.StatusTemporaryRedirect
	}
	return http.StatusSeeOther
}

// abortReason turns net::ERR_CONNECTION_REFUSED into connectionrefused.
func abortReason(failure string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(failure, "net::ERR_"), "_", ""))
}

// plainHeaders returns the headers for a content that is not compressed.
func plainHeaders(h http.Header, method string) http.Header {
	if method == http.MethodHead {
		return h
	}
	h = h.Clone()
	for name := range h {
		if slices.Contains([]string{"Content-Encoding", "Content-Length", "Transfer-Encoding"}, http.CanonicalHeaderKey(name)) {
			delete(h, name)
		}
	}
	return h
}
