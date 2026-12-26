package saltimbanque

import (
	"context"
	"slices"
)

// This file and those named chromium_* hold what only Chromium has.

// ChromiumOptions are settings that only Chromium has.
//
// An extension needs the full Chromium and LaunchPersistent. Its background script is among
// ServiceWorkers:
//
//	saltimbanque.WithChromium(saltimbanque.ChromiumOptions{
//		Channel:  "chromium",
//		DropArgs: []string{"--disable-extensions"},
//		Args:     []string{"--disable-extensions-except=/my/extension", "--load-extension=/my/extension"},
//	})
type ChromiumOptions struct {
	// Args are more switches. Those that hold a list, such as --disable-features, are
	// merged with the default ones.
	//
	// A switch that makes Chromium log more, such as --v, also makes it log the console
	// of every page. Errors about a browser that is gone then show it to all contexts.
	Args []string

	// DropArgs names default switches to leave out, such as --mute-audio.
	DropArgs []string

	// Channel is an installed browser: "chrome", "chrome-beta", "msedge" and the like, or
	// "chromium" for the full Chromium of "saltimbanque install --headed", which has a window
	// and extensions, and works without a window too.
	Channel string

	// Sandbox keeps Chromium's own sandbox on. It needs user namespaces, which most
	// containers refuse, so it is off by default, as in Playwright.
	Sandbox bool

	// FastFrames lets a page draw as often as it can, instead of 60 times a second. A
	// click waits for a frame to see that its target stands still, so clicks take less
	// time, up to a third. The price:
	//   - A page that is never still, such as one with a spinner, keeps two processor
	//     cores busy, and its animation frames run thousands of times a second. A script
	//     that moves something by a fixed step in each of them is that much faster.
	//   - Two frames can be less than a millisecond apart. A target that a timer moves
	//     then looks still between two steps. The click still arrives at the target or is
	//     tried again, but the page can get it earlier than a user could make it.
	FastFrames bool
}

// ChromiumContext is what only a context of Chromium has.
//
//saltimbanquetest:wrap
type ChromiumContext struct{ context *BrowserContext }

// Chromium gives access to what only Chromium has.
func (c *BrowserContext) Chromium() *ChromiumContext { return &ChromiumContext{c} }

// OnServiceWorker calls fn for each service worker of the context that starts from now on,
// before its script runs. What the worker writes meanwhile waits for fn.
//
//	worker, err := saltimbanque.Next(ctx, page.Context().Chromium().OnServiceWorker, open, nil)
func (c *ChromiumContext) OnServiceWorker(fn func(*Worker)) *Listener {
	c.follow()
	return listen(&c.context.onWorker, fn, c.context, c.context.heard)
}

// ServiceWorkers returns the service workers of the context that run now, oldest first. The
// browser stops one that has nothing to do, except those that this method or OnServiceWorker
// has returned.
func (c *ChromiumContext) ServiceWorkers(ctx context.Context) (list []*Worker, err error) {
	c.follow()
	err = c.context.do(ctx, "list service workers", "", func(context.Context) error {
		c.context.browser.mu.Lock()
		defer c.context.browser.mu.Unlock()
		if c.context.closed {
			return errContextClosed
		}
		list = slices.Clone(c.context.workers)
		return nil
	})
	return list, err
}

// follow keeps the service workers from now on. The next action waits until the browser
// tells of them, see awaitWatch.
func (c *ChromiumContext) follow() {
	c.context.browser.mu.Lock()
	defer c.context.browser.mu.Unlock()
	c.context.follows = true
	c.context.watchWorkers()
}

// WithChromium sets options that only Chromium has. Several of them add up. Launch fails
// with ErrInvalid for a switch that takes the control of the browser away, and together
// with Dialer or Proxy for one that leads connections around them.
func WithChromium(o ChromiumOptions) LaunchOption {
	return launchOption(func(c *launchConfig) {
		c.chromium.Args = append(c.chromium.Args, o.Args...)
		c.chromium.DropArgs = append(c.chromium.DropArgs, o.DropArgs...)
		if o.Channel != "" {
			c.chromium.Channel = o.Channel
		}
		c.chromium.Sandbox = c.chromium.Sandbox || o.Sandbox
		if o.FastFrames {
			c.chromium.Args = append(c.chromium.Args, "--disable-frame-rate-limit")
		}
	})
}
