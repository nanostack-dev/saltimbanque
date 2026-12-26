package saltimbanque

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/devices"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Device gives the pages the size, the screen, the scale, the touch events and the user agent
// of a phone, a tablet or a desktop. The names are those of Playwright's list, such as
// "iPhone 15" or "Pixel 7 landscape". Options after it win. The browser stays the same: a page
// for an iPhone still runs in the engine that you have launched.
//
//	page, err := browser.NewPage(ctx, saltimbanque.Device("Pixel 7"), saltimbanque.ColorScheme("dark"))
func Device(name string) ContextOption {
	return contextOption(func(c *contextConfig) {
		var d devices.Device
		if d, c.device = devices.Find(name); c.device != nil {
			return
		}
		c.noViewport = false
		c.page.Size, c.page.Screen = driver.Size(d.Viewport), driver.Size{}
		if d.Screen != nil {
			c.page.Screen = driver.Size(*d.Screen)
		}
		c.page.Scale, c.page.Mobile, c.page.Touch, c.page.UserAgent = d.Scale, d.Mobile, d.Touch, d.UserAgent
	})
}

// Screen sets the size that window.screen has. The default is the size of the page.
func Screen(width, height int) ContextOption {
	return contextOption(func(c *contextConfig) { c.page.Screen = driver.Size{Width: width, Height: height} })
}

// DeviceScaleFactor sets how many pixels of the screen one CSS pixel has, 1 by default.
// Pictures have as many.
func DeviceScaleFactor(factor float64) ContextOption {
	return contextOption(func(c *contextConfig) { c.page.Scale = factor })
}

// Mobile shows pages as a phone does: with the meta tag viewport, 980 pixels wide without it,
// and without scroll bars.
func Mobile() ContextOption { return contextOption(func(c *contextConfig) { c.page.Mobile = true }) }

// Touch makes the device one with a touch screen: pages find touch events and a coarse pointer.
func Touch() ContextOption { return contextOption(func(c *contextConfig) { c.page.Touch = true }) }

// NoViewport gives pages the size of the window, in place of the one of Viewport.
func NoViewport() ContextOption {
	return contextOption(func(c *contextConfig) { c.noViewport, c.page.Size = true, driver.Size{} })
}

// Offline opens the pages without a network, see SetOffline.
func Offline() ContextOption { return contextOption(func(c *contextConfig) { c.page.Offline = true }) }

// NoJavaScript keeps the scripts of pages from running. Actions, checks and Evaluate work.
func NoJavaScript() ContextOption {
	return contextOption(func(c *contextConfig) { c.page.NoJavaScript = true })
}

// BypassCSP lets pages do what their content security policy forbids, such as running a script
// that AddScriptTag puts there.
func BypassCSP() ContextOption {
	return contextOption(func(c *contextConfig) { c.page.BypassCSP = true })
}

// BlockServiceWorkers keeps pages from registering service workers, which can answer requests
// in the place of the server and of a route: register does nothing, and says so in the console.
func BlockServiceWorkers() ContextOption {
	return contextOption(func(c *contextConfig) { c.blockServiceWorkers = true })
}

const blockServiceWorkersJS = `if (self.ServiceWorkerContainer)
	ServiceWorkerContainer.prototype.register = async () => { console.warn('the option BlockServiceWorkers blocks service workers'); };`

// MediaOption is a feature that style sheets ask for. It works for a context and for
// EmulateMedia. With an empty value the page has what the machine has.
type MediaOption interface {
	ContextOption
	applyMedia(*driver.Media)
}

type mediaOption func(*driver.Media)

func (o mediaOption) applyContext(c *contextConfig) { o(&c.page.Media) }

func (o mediaOption) applyPersistent(_ *launchConfig, c *contextConfig) { o(&c.page.Media) }
func (o mediaOption) applyMedia(m *driver.Media)                        { o(m) }

// ColorScheme sets prefers-color-scheme: "light" (default), "dark" or "no-preference".
func ColorScheme(v string) MediaOption {
	return mediaOption(func(m *driver.Media) { m.ColorScheme = v })
}

// ReducedMotion sets prefers-reduced-motion: "reduce" or "no-preference" (default).
func ReducedMotion(v string) MediaOption {
	return mediaOption(func(m *driver.Media) { m.ReducedMotion = v })
}

// ForcedColors sets forced-colors: "active" or "none" (default).
func ForcedColors(v string) MediaOption {
	return mediaOption(func(m *driver.Media) { m.ForcedColors = v })
}

// Contrast sets prefers-contrast: "more" or "no-preference" (default).
func Contrast(v string) MediaOption { return mediaOption(func(m *driver.Media) { m.Contrast = v }) }

// MediaType shows the page as on a "screen" (default) or as in "print".
func MediaType(v string) MediaOption { return mediaOption(func(m *driver.Media) { m.Type = v }) }

var defaultMedia = driver.Media{ColorScheme: "light", ReducedMotion: "no-preference", ForcedColors: "none", Contrast: "no-preference"}

func checkMedia(m driver.Media) error {
	for _, feature := range []struct {
		name, value string
		allowed     []string
	}{
		{"color scheme", m.ColorScheme, []string{"light", "dark", "no-preference"}},
		{"reduced motion", m.ReducedMotion, []string{"reduce", "no-preference"}},
		{"forced colors", m.ForcedColors, []string{"active", "none"}},
		{"contrast", m.Contrast, []string{"more", "no-preference"}},
		{"media type", m.Type, []string{"screen", "print"}},
	} {
		if feature.value != "" && !slices.Contains(feature.allowed, feature.value) {
			return fmt.Errorf("%w: %s %q is none of %s", ErrInvalid, feature.name, feature.value, strings.Join(feature.allowed, ", "))
		}
	}
	return nil
}

// checkPage refuses what a page cannot be.
func (c *contextConfig) checkPage() error {
	s := &c.page
	if c.device != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, c.device)
	}
	if s.Scale < 0 || math.IsNaN(s.Scale) || math.IsInf(s.Scale, 0) {
		return fmt.Errorf("%w: DeviceScaleFactor of %v", ErrInvalid, s.Scale)
	}
	if s.Screen.Width < 0 || s.Screen.Height < 0 || (s.Screen.Width == 0) != (s.Screen.Height == 0) {
		return fmt.Errorf("%w: Screen of %dx%d pixels", ErrInvalid, s.Screen.Width, s.Screen.Height)
	}
	if c.noViewport {
		if s.Mobile || s.Scale != 0 || s.Screen != (driver.Size{}) {
			return fmt.Errorf("%w: with NoViewport the window decides, so leave out Device, Mobile, DeviceScaleFactor and Screen", ErrInvalid)
		}
	} else if err := checkSize(s.Size, s.Scale); err != nil {
		return err
	}
	if err := checkMedia(s.Media); err != nil {
		return err
	}
	if err := checkPosition(s.Position); err != nil {
		return err
	}
	return checkHeaders(s.Headers)
}

// checkSize refuses a page that has no area, or of which no picture can be taken.
func checkSize(s driver.Size, scale float64) error {
	pixels := float64(s.Width) * float64(s.Height)
	if scale > 0 {
		pixels *= scale * scale
	}
	if s.Width <= 0 || s.Height <= 0 || pixels > maxPixels {
		return fmt.Errorf("viewport: %w: a page of %dx%d pixels has no area or more than %d million pixels on its screen", ErrInvalid, s.Width, s.Height, maxPixels/1_000_000)
	}
	return nil
}

// joinHeaders writes the values of a header as one, with commas between them, or semicolons
// for Cookie.
func joinHeaders(h http.Header) map[string]string {
	joined := map[string]string{}
	for name, values := range h {
		separator := ", "
		if http.CanonicalHeaderKey(name) == "Cookie" {
			separator = "; "
		}
		if len(values) > 0 {
			joined[name] = strings.Join(values, separator)
		}
	}
	return joined
}

// checkHeaders refuses what the browser would leave out or send in another way.
func checkHeaders(headers map[string]string) error {
	for name, value := range headers {
		if name == "" || strings.ContainsFunc(name, func(c rune) bool {
			return c <= ' ' || c > '~' || strings.ContainsRune(`"(),/:;<=>?@[\]{}`, c)
		}) {
			return fmt.Errorf("%w: %q is not a name of a header", ErrInvalid, name)
		}
		if strings.ContainsAny(value, "\r\n\x00") {
			return fmt.Errorf("%w: the value of the header %s has a line break", ErrInvalid, name)
		}
	}
	return nil
}

// sendsReferer reports whether the headers have a Referer.
func (p *Page) sendsReferer() bool {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	for name := range p.settings().Headers {
		if strings.EqualFold(name, "Referer") {
			return true
		}
	}
	return false
}

// mergeHeaders returns the headers of a context with those of a page over them.
func mergeHeaders(all, own map[string]string) map[string]string {
	if len(own) == 0 {
		return all
	}
	merged := map[string]string{}
	for name, value := range all {
		merged[http.CanonicalHeaderKey(name)] = value
	}
	for name, value := range own {
		merged[http.CanonicalHeaderKey(name)] = value
	}
	return merged
}

// emulation is what a page has in place of the settings of its context.
type emulation struct {
	size, screen driver.Size
	media        driver.Media
	headers      map[string]string
}

// settings returns the settings of the context with those of the page over them.
// browserState.mu is held.
func (p *Page) settings() driver.Settings {
	s := p.context.settings
	s.Size, s.Screen, s.Media = p.own.size, p.own.screen, p.own.media
	s.Headers = mergeHeaders(s.Headers, p.own.headers)
	return s
}

// emulate changes what the page has of its own, and waits until all its processes have it.
func (p *Page) emulate(ctx context.Context, op string, change func(*emulation) error) error {
	return p.do(ctx, op, "", func(ctx context.Context) error {
		applied := make(chan error, 1)
		p.browser.mu.Lock()
		own := p.own
		err := change(&own)
		if err == nil {
			p.own = own
			p.driver.Apply(p.settings(), func(err error) { applied <- err })
		}
		p.browser.mu.Unlock()
		if err != nil {
			return err
		}
		select {
		case err := <-applied:
			return p.goneOr(p.driverError(err))
		case <-p.goneCh:
			return p.goneOr(errPageClosed)
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

// EmulateMedia changes these features and keeps the others. Pages that this one opens have
// those of the context.
//
//	err := page.EmulateMedia(ctx, saltimbanque.ColorScheme("dark"), saltimbanque.MediaType("print"))
func (p *Page) EmulateMedia(ctx context.Context, opts ...MediaOption) error {
	return p.emulate(ctx, "emulate media", func(own *emulation) error {
		for _, o := range opts {
			o.applyMedia(&own.media)
		}
		return checkMedia(own.media)
	})
}

// SetViewport changes the size of the page and of its screen.
func (p *Page) SetViewport(ctx context.Context, width, height int) error {
	return p.emulate(ctx, "set the viewport", func(own *emulation) error {
		own.size = driver.Size{Width: width, Height: height}
		own.screen = own.size
		return checkSize(own.size, p.context.settings.Scale)
	})
}

// ViewportSize returns the size that the page got from Viewport, SetViewport or the page that
// opened it, and 0, 0 with NoViewport.
func (p *Page) ViewportSize() (width, height int) {
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	return p.own.size.Width, p.own.size.Height
}

// SetHeaders adds these headers to every request of the page, in place of those of an earlier
// call. They win over the headers of the context with the same name.
func (p *Page) SetHeaders(ctx context.Context, h http.Header) error {
	return p.emulate(ctx, "set headers", func(own *emulation) error {
		own.headers = joinHeaders(h)
		return checkHeaders(own.headers)
	})
}

// SetHeaders adds these headers to every request of all pages and workers, in place of those
// of the option Headers and of an earlier call.
//
//	err := page.Context().SetHeaders(ctx, http.Header{"Authorization": {"Bearer " + token}})
func (c *BrowserContext) SetHeaders(ctx context.Context, h http.Header) error {
	return c.change(ctx, "set headers", func(s *driver.Settings) error {
		s.Headers = joinHeaders(h)
		return checkHeaders(s.Headers)
	})
}

// now returns the settings that new pages get.
func (c *BrowserContext) now() driver.Settings {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	return c.settings
}

// change replaces settings of the context, and waits until all pages have them.
func (c *BrowserContext) change(ctx context.Context, op string, change func(*driver.Settings) error) error {
	return c.do(ctx, op, "", func(ctx context.Context) error { return c.apply(ctx, change) })
}

func (c *BrowserContext) apply(ctx context.Context, change func(*driver.Settings) error) error {
	c.browser.mu.Lock()
	next := c.settings
	if err := change(&next); err != nil {
		c.browser.mu.Unlock()
		return err
	}
	c.settings = next
	answers := make(chan error, len(c.pages)+1)
	c.driver.Apply(next, func() { answers <- nil })
	missing := 1
	for _, p := range c.pages {
		missing++
		p.driver.Apply(p.settings(), func(err error) { answers <- err })
	}
	c.browser.mu.Unlock()
	return c.awaitAll(ctx, answers, missing)
}

// awaitAll waits for this number of answers of the browser, or for the first error.
func (c *BrowserContext) awaitAll(ctx context.Context, answers <-chan error, missing int) error {
	for range missing {
		select {
		case err := <-answers:
			if err != nil {
				return c.goneOr(err)
			}
		case <-c.goneCh:
			return c.goneOr(errContextClosed)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return c.goneOr(nil)
}

// SetOffline takes the network away from all pages and workers, and gives it back. Pages hear
// of it, and what a service worker has kept still works. It is a switch for tests, not a
// limit: the browser enforces it, and Dialer is where no request comes through.
func (c *BrowserContext) SetOffline(ctx context.Context, offline bool) error {
	op := "go online"
	if offline {
		op = "go offline"
	}
	return c.change(ctx, op, func(s *driver.Settings) error {
		s.Offline = offline
		return nil
	})
}

// goneOr returns err, or that the context is gone if it is.
func (c *BrowserContext) goneOr(err error) error {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	switch {
	case c.browser.gone != nil:
		return c.browser.gone
	case c.closed || c.closing:
		return errContextClosed
	}
	return err
}
