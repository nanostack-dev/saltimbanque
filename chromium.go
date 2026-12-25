package saltimbanque

// This file holds what only Chromium has.

// ChromiumOptions are settings that only Chromium has.
type ChromiumOptions struct {
	// Args are more switches. Those that hold a list, such as --disable-features, are
	// merged with the default ones.
	//
	// A switch that makes Chromium log more, such as --v, also makes it log the console
	// of every page. Errors about a browser that is gone then show it to all contexts.
	Args []string

	// DropArgs names default switches to leave out, such as --mute-audio.
	DropArgs []string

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

// WithChromium sets options that only Chromium has. Several of them add up. Launch fails
// with ErrInvalid for a switch that takes the control of the browser away, and together
// with Dialer for one that leads connections around it.
func WithChromium(o ChromiumOptions) LaunchOption {
	return launchOption(func(c *launchConfig) {
		c.chromium.Args = append(c.chromium.Args, o.Args...)
		c.chromium.DropArgs = append(c.chromium.DropArgs, o.DropArgs...)
		c.chromium.Sandbox = c.chromium.Sandbox || o.Sandbox
		if o.FastFrames {
			c.chromium.Args = append(c.chromium.Args, "--disable-frame-rate-limit")
		}
	})
}
