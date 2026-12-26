package saltimbanque

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestEventually(t *testing.T) {
	broken := errors.New("still broken")
	for name, c := range map[string]struct {
		check func(ctx context.Context, call int) error
		limit time.Duration // 0 without a deadline
		opts  []PollOption
		calls int
		took  time.Duration
		says  string // nothing for a check that passes
		cause error
	}{
		"at once":       {check: func(context.Context, int) error { return nil }, calls: 1},
		"later":         {check: func(_ context.Context, n int) error { return errorUntil(n, 5, broken) }, calls: 5, took: 1850 * time.Millisecond},
		"default limit": {check: func(context.Context, int) error { return broken }, calls: 8, took: DefaultExpectTimeout, says: "still broken (timed out)", cause: broken},
		"own limit":     {check: func(context.Context, int) error { return broken }, limit: 200 * time.Millisecond, calls: 2, took: 200 * time.Millisecond, says: "still broken (timed out)", cause: broken},
		"long limit":    {check: func(_ context.Context, n int) error { return errorUntil(n, 20, broken) }, limit: time.Minute, calls: 20, took: 16850 * time.Millisecond},
		"own pauses": {check: func(_ context.Context, n int) error { return errorUntil(n, 4, broken) }, opts: []PollOption{Every(time.Millisecond, time.Second)},
			calls: 4, took: 2001 * time.Millisecond},
		"slow call": {check: func(ctx context.Context, n int) error {
			if n == 1 {
				return broken
			}
			<-ctx.Done()
			return ctx.Err()
		}, limit: time.Second, calls: 2, took: time.Second, says: "still broken (timed out)", cause: broken},
		"first call too slow": {check: func(ctx context.Context, _ int) error { <-ctx.Done(); return ctx.Err() }, limit: time.Second, calls: 1, took: time.Second, says: "timed out", cause: context.DeadlineExceeded},
		"passes at the end":   {check: func(ctx context.Context, _ int) error { <-ctx.Done(); return nil }, limit: time.Second, calls: 1, took: time.Second},
		"no time":             {check: func(context.Context, int) error { return nil }, limit: -time.Second, says: "no time was left", cause: context.DeadlineExceeded},
	} {
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			if c.limit != 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, c.limit)
				defer cancel()
			}
			start, calls := time.Now(), 0
			err := Eventually(ctx, func(ctx context.Context) error { calls++; return c.check(ctx, calls) }, c.opts...)
			if calls != c.calls || time.Since(start) != c.took {
				t.Errorf("%s: %d calls in %s, want %d in %s", name, calls, time.Since(start), c.calls, c.took)
			}
			if c.says == "" {
				do(t, err)
				return
			}
			failsWith(t, err, ErrExpectation, c.says)
			failsWith(t, err, c.cause)
			if c.limit >= 0 {
				failsWith(t, err, context.DeadlineExceeded)
			}
		})
	}

	ctx, cancel := context.WithCancel(t.Context())
	err := Eventually(ctx, func(context.Context) error { cancel(); return broken })
	failsWith(t, err, context.Canceled, "still broken")
	for _, o := range []PollOption{Every(), Every(0), Every(time.Second, -1)} {
		failsWith(t, Eventually(t.Context(), func(context.Context) error { t.Error("called"); return nil }, o), ErrInvalid, "Every needs")
	}
	failsWith(t, Eventually(t.Context(), nil), ErrInvalid, "it needs a function")
}

func errorUntil(call, passes int, err error) error {
	if call >= passes {
		return nil
	}
	return err
}

// An error of the package keeps its reason and its type.
func TestEventuallyWithAPage(t *testing.T) {
	p := openPage(t)
	content(t, p, "<p>one</p>")
	err := Eventually(within(t, 500*time.Millisecond), func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		return Expect(p.Locator("p")).ToHaveText(ctx, "two")
	}, Every(50*time.Millisecond))
	failsWith(t, err, ErrExpectation, `"two"`, `"one"`, "timed out")
	do(t, Eventually(testContext(t), func(ctx context.Context) error {
		script[any](t, p, "document.querySelector('p').append('+'), 0")
		ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		return Expect(p.Locator("p")).ToHaveText(ctx, "one+++")
	}))
}
