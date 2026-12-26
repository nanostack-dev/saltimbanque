package saltimbanquetest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/nanostack-dev/saltimbanque"
)

// RouteFromHAR answers the requests of the page from a HAR file, see saltimbanque.Page. To
// make or renew the file, run the test once with SALTIMBANQUE_UPDATE=1: the page asks the
// servers then, and the file is written when the test ends.
//
//	p := saltimbanquetest.New(t)
//	p.RouteFromHAR("testdata/shop.har", saltimbanque.HARMatch("**/api/**"))
//	p.Goto("https://shop.example")
//
// The file has the requests of all pages of the context. It is only what playing needs, but
// headers are part of that: name tokens with AddSecrets before you commit it.
func (p *Page) RouteFromHAR(path string, opts ...saltimbanque.HARPlayOption) *saltimbanque.Listener {
	p.s.Helper()
	return p.s.routeFromHAR(p.raw, path, opts)
}

// RouteFromHAR is that of Page for all pages of the context.
func (c *BrowserContext) RouteFromHAR(path string, opts ...saltimbanque.HARPlayOption) *saltimbanque.Listener {
	c.s.Helper()
	return c.s.routeFromHAR(c.raw, path, opts)
}

func (s *scope) routeFromHAR(to interface {
	RouteFromHAR(ctx context.Context, path string, opts ...saltimbanque.HARPlayOption) (*saltimbanque.Listener, error)
}, path string, opts []saltimbanque.HARPlayOption) *saltimbanque.Listener {
	s.Helper()
	update, err := updates()
	s.check(err)
	ctx, cancel := s.call()
	defer cancel()
	if update {
		record := []saltimbanque.HARRecordOption{saltimbanque.HARMinimal()}
		for _, o := range opts {
			if o, both := o.(saltimbanque.HARRecordOption); both { // HARFallback has nothing to record
				record = append(record, o)
			}
		}
		// The context writes the file when it closes. The test fails when it cannot.
		s.check(s.page.Context().Tracing().StartHAR(ctx, path, record...))
		return &saltimbanque.Listener{}
	}
	l, err := to.RouteFromHAR(ctx, path, opts...)
	if errors.Is(err, fs.ErrNotExist) {
		err = fmt.Errorf("%w\nrun the test once with %s=1 to record the file", err, updateVariable)
	}
	s.check(err)
	return l
}
