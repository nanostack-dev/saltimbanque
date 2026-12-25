package saltimbanque

import (
	"context"
	"slices"
)

// await blocks until cond holds. cond runs with browserState.mu held, at once and
// after every change of the page. The end of the page ends the wait.
func (p *Page) await(ctx context.Context, cond func() bool) error {
	mu := &p.browser.mu
	for {
		mu.Lock()
		if p.gone != nil {
			defer mu.Unlock()
			return p.gone
		}
		if cond() {
			mu.Unlock()
			return nil
		}
		if p.changed == nil {
			p.changed = make(chan struct{})
		}
		changed := p.changed
		mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// await is like that of the page, and the end of the frame ends the wait too.
func (f *Frame) await(ctx context.Context, cond func() bool) error {
	gone := false
	err := f.page.await(ctx, func() bool {
		gone = f.detached
		return gone || cond()
	})
	if err == nil && gone {
		return errFrameGone
	}
	return err
}

// notify wakes the waiters of the page. browserState.mu is held.
func (p *Page) notify() {
	if p.changed != nil {
		close(p.changed)
		p.changed = nil
	}
}

// turn is a mutex that a context can stop waiting for.
type turn chan struct{}

func newTurn() turn { return make(turn, 1) }

func (t turn) take(ctx context.Context) error {
	select {
	case t <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t turn) give() { <-t }

// waiter waits for one popup or download that starts after its creation.
type waiter[T any] struct{ found chan arrival[T] }

type arrival[T any] struct {
	value T
	err   error
}

func newWaiter[T any]() *waiter[T] { return &waiter[T]{found: make(chan arrival[T], 1)} }

// deliver gives the value to the oldest waiter and returns the rest.
func deliver[T any](list []*waiter[T], value T, err error) []*waiter[T] {
	if len(list) == 0 {
		return list
	}
	list[0].found <- arrival[T]{value, err}
	return list[1:]
}

func without[T comparable](list []T, w T) []T {
	return slices.DeleteFunc(list, func(o T) bool { return o == w })
}
