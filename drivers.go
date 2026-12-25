package saltimbanque

import (
	"github.com/nanostack-dev/saltimbanque/internal/chromium"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// BrowserName names a browser that this version can drive.
type BrowserName string

// Chromium is the default, and today the only one.
const Chromium BrowserName = "chromium"

// drivers are the browsers that Use accepts.
var drivers = map[BrowserName]driver.Kind{Chromium: chromium.Kind{}}

// Use chooses the browser. Launch fails with ErrUnsupported for a name that this version
// does not know.
func Use(name BrowserName) LaunchOption {
	return launchOption(func(c *launchConfig) { c.browser = name })
}

// Name returns the browser that this one is, as Use takes it.
func (b *Browser) Name() BrowserName { return b.name }

// kind returns nil for a browser that this version does not know.
func (c *launchConfig) kind() driver.Kind { return drivers[c.browser] }
