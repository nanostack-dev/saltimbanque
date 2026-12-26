package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// PollOption configures Eventually.
type PollOption interface{ applyPoll(*pollConfig) }

type pollConfig struct {
	pauses []time.Duration
	err    error
}

type pollOption func(*pollConfig)

func (o pollOption) applyPoll(c *pollConfig) { o(c) }

// Every sets the pauses between the calls of Eventually; the last one repeats. The default is
// 100, 250, 500 and 1000 milliseconds.
func Every(d ...time.Duration) PollOption {
	return pollOption(func(c *pollConfig) {
		c.pauses = d
		if len(d) == 0 {
			c.err = errors.New("Every needs a pause, such as time.Second")
		}
		for _, pause := range d {
			if pause <= 0 {
				c.err = fmt.Errorf("Every needs pauses above 0, not %s", pause)
			}
		}
	})
}

// Eventually calls check until it returns nil, for a condition outside of a page. Without a
// deadline in ctx it gives up after DefaultExpectTimeout, with the last error of check.
//
//	err := saltimbanque.Eventually(ctx, func(ctx context.Context) error {
//		r, err := http.Get("http://localhost:5173")
//		if err != nil {
//			return err
//		}
//		return r.Body.Close()
//	}, saltimbanque.Every(time.Second))
//
// check runs again and again, so it should read and not write. It has to end when its ctx
// does. An action or an Expect in it waits by itself, up to that same end: give it less time,
// or check runs only once.
//
//saltimbanquetest:plain
func Eventually(ctx context.Context, check func(ctx context.Context) error, opts ...PollOption) error {
	const op = "eventually"
	c := pollConfig{pauses: []time.Duration{100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, time.Second}}
	for _, o := range opts {
		o.applyPoll(&c)
	}
	if check == nil {
		c.err = errors.New("it needs a function")
	}
	if c.err != nil {
		return &Error{Op: op, Kind: ErrInvalid, Reason: c.err.Error()}
	}
	ctx, cancel := withDefaultTimeout(ctx, DefaultExpectTimeout)
	defer cancel()
	var last error
	for i := 0; ctx.Err() == nil; i++ {
		err := check(ctx)
		if err == nil {
			return nil
		}
		// One that ran out of time in the middle says less than the one before it.
		if last == nil || ctx.Err() == nil || !isOnlyEnd(err) {
			last = err
		}
		// The outside has no event that would tell when to look again.
		_ = pause(ctx, c.pauses[min(i, len(c.pauses)-1)])
	}
	end := endOf(ctx)
	if last == nil {
		return &Error{Op: op, Kind: ErrExpectation, Reason: "no time was left for a first look", Err: end}
	}
	reason := strings.Replace(last.Error(), " (timed out)", "", 1) // it comes again at the end
	return &Error{Op: op, Kind: ErrExpectation, Reason: reason, Err: fmt.Errorf("%w: %w", end, last)}
}

// isOnlyEnd reports whether an error tells nothing but that the time was over.
func isOnlyEnd(err error) bool {
	if e, ok := errors.AsType[*Error](err); ok && e.Kind != nil {
		return false
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}
