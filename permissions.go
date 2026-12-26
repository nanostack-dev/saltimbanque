package saltimbanque

import (
	"context"
	"fmt"
	"net/url"
	"slices"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Geolocation is a position on earth. Accuracy is in meters.
type Geolocation struct{ Latitude, Longitude, Accuracy float64 }

func (g Geolocation) position() *driver.Position {
	return &driver.Position{Latitude: g.Latitude, Longitude: g.Longitude, Accuracy: g.Accuracy}
}

// Permissions grants these to all pages of the context, such as "geolocation",
// "notifications", "camera" or "clipboard-write". Without a grant a page is refused, or waits
// for a person who never answers.
//
// The button of a page that copies something needs "clipboard-write", and one that pastes needs
// "clipboard-read":
//
//	page, err := browser.NewPage(ctx, saltimbanque.Permissions("clipboard-read", "clipboard-write"))
//
// The clipboard itself belongs to the browser: contexts that run side by side read what the
// others copied. A Headed browser has the clipboard of the machine, so "clipboard-read" is
// refused there with ErrInvalid: no page reads what a person has copied elsewhere.
func Permissions(names ...string) ContextOption {
	return contextOption(func(c *contextConfig) { c.permissions = append(c.permissions, names...) })
}

const geolocation = "geolocation"

// WithGeolocation sets the position of the device and grants the permission to read it.
//
//	page, err := browser.NewPage(ctx, saltimbanque.WithGeolocation(saltimbanque.Geolocation{Latitude: 48.85, Longitude: 2.35}))
func WithGeolocation(g Geolocation) ContextOption {
	return contextOption(func(c *contextConfig) {
		c.page.Position = g.position()
		c.permissions = append(c.permissions, geolocation)
	})
}

func checkPosition(p *driver.Position) error {
	// A comparison with NaN is false.
	switch {
	case p == nil || p.Unavailable:
	case !(p.Latitude >= -90 && p.Latitude <= 90):
		return fmt.Errorf("%w: a latitude goes from -90 to 90, not %v", ErrInvalid, p.Latitude)
	case !(p.Longitude >= -180 && p.Longitude <= 180):
		return fmt.Errorf("%w: a longitude goes from -180 to 180, not %v", ErrInvalid, p.Longitude)
	case !(p.Accuracy >= 0):
		return fmt.Errorf("%w: an accuracy of %v meters", ErrInvalid, p.Accuracy)
	}
	return nil
}

// SetGeolocation moves the device to another position and grants the permission to read it,
// as WithGeolocation does.
func (c *BrowserContext) SetGeolocation(ctx context.Context, g Geolocation) error {
	return c.do(ctx, "set the geolocation", "", func(ctx context.Context) error {
		if err := c.apply(ctx, func(s *driver.Settings) error {
			s.Position = g.position()
			return checkPosition(s.Position)
		}); err != nil {
			return err
		}
		return c.grant(ctx, []string{geolocation}, nil)
	})
}

// ClearGeolocation makes the position unavailable, as inside a building. The permission stays.
func (c *BrowserContext) ClearGeolocation(ctx context.Context) error {
	return c.change(ctx, "clear the geolocation", func(s *driver.Settings) error {
		s.Position = &driver.Position{Unavailable: true}
		return nil
	})
}

// GrantPermissions adds permissions for the origins, or for all without one. A page has no
// permission that was not granted: with names, an origin is asked for nothing else any more.
// Permissions has examples of names.
//
//	err := page.Context().GrantPermissions(ctx, []string{"notifications"}, "https://shop.test")
func (c *BrowserContext) GrantPermissions(ctx context.Context, names []string, origins ...string) error {
	return c.do(ctx, "grant permissions", "", func(ctx context.Context) error { return c.grant(ctx, names, origins) })
}

// ClearPermissions takes back all permissions, also those of the options.
func (c *BrowserContext) ClearPermissions(ctx context.Context) error {
	return c.do(ctx, "clear permissions", "", func(ctx context.Context) error {
		answers := make(chan error, 1)
		c.browser.mu.Lock()
		c.permissions = nil
		c.driver.ResetPermissions(func(err error) { answers <- err })
		c.browser.mu.Unlock()
		return c.awaitAll(ctx, answers, 1)
	})
}

// grant adds permissions for the origins, or for all without one.
func (c *BrowserContext) grant(ctx context.Context, names, origins []string) error {
	keys := []string{""}
	if len(origins) > 0 {
		keys = nil
	}
	for _, o := range origins {
		u, err := url.Parse(o)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("%w: %q is not an origin: write one such as https://shop.test", ErrInvalid, o)
		}
		keys = append(keys, u.Scheme+"://"+u.Host)
	}
	if slices.Contains(names, geolocation) {
		// The browser must not ask the machine where it is.
		if err := c.apply(ctx, func(s *driver.Settings) error {
			if s.Position == nil {
				s.Position = &driver.Position{Unavailable: true}
			}
			return nil
		}); err != nil {
			return err
		}
	}

	b := c.browser
	b.mu.Lock()
	granted := map[string][]string{}
	for origin, list := range c.permissions {
		granted[origin] = list
	}
	for _, key := range keys {
		granted[key] = slices.Concat(granted[key], names)
	}
	if len(origins) == 0 {
		// The browser forgets what all origins have where it finds a list of one origin.
		for origin := range granted {
			if origin != "" {
				keys = append(keys, origin)
			}
		}
	}
	answers := make(chan error, len(keys))
	for _, key := range keys {
		list := granted[key]
		if key != "" {
			list = slices.Concat(granted[""], list)
		}
		if err := c.driver.Grant(key, list, func(err error) { answers <- err }); err != nil {
			b.mu.Unlock()
			return settingError(err) // a wrong name is in the first list
		}
	}
	c.permissions = granted
	b.mu.Unlock()
	return c.awaitAll(ctx, answers, len(keys))
}
