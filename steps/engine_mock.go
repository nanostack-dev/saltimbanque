package steps

import (
	"context"
	"sync"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/glob"
)

func (e enginePage) intercept(ctx context.Context, pattern string, answer func(context.Context, heldRequest) error) (stop func(), err error) {
	l, err := e.p.Context().Route(ctx, pattern, func(ctx context.Context, r *saltimbanque.Route) error {
		return answer(ctx, engineRequest{r})
	})
	if err != nil {
		return nil, err
	}
	return l.Stop, nil
}

type engineRequest struct{ r *saltimbanque.Route }

func (q engineRequest) method() string  { return q.r.Request().Method() }
func (q engineRequest) address() string { return q.r.Request().URL() }

func (q engineRequest) asksFor() string {
	if q.r.Request().Page() == nil {
		return "" // a service worker passes on what a page wants, and does not say what
	}
	return q.r.Request().ResourceType()
}

func (q engineRequest) fulfill(ctx context.Context, reply saltimbanque.Reply) error {
	return q.r.Fulfill(ctx, reply)
}
func (q engineRequest) next(ctx context.Context) error  { return q.r.Fallback(ctx) }
func (q engineRequest) send(ctx context.Context) error  { return q.r.Continue(ctx) }
func (q engineRequest) abort(ctx context.Context) error { return q.r.Abort(ctx) }

func (e enginePage) responds(ctx context.Context, pattern string, fits func(method string, status int, address string) bool, action func(context.Context) error) error {
	addresses, err := glob.Compile("", pattern)
	if err != nil {
		return err
	}
	// An answer to a request that was under way before the action does not come from it.
	var mu sync.Mutex
	sent := map[*saltimbanque.Request]bool{}
	requests := e.p.OnRequest(func(q *saltimbanque.Request) {
		mu.Lock()
		defer mu.Unlock()
		sent[q] = addresses.MatchString(q.URL())
	})
	defer requests.Stop()
	_, err = saltimbanque.Next(ctx, e.p.OnResponse, action, func(r *saltimbanque.Response) bool {
		mu.Lock()
		defer mu.Unlock()
		return sent[r.Request()] && fits(r.Request().Method(), r.Status(), r.URL())
	})
	return err
}
