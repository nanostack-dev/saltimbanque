package saltimbanque

import (
	"net/http"
	"strings"
	"time"
)

// Default limits for calls whose context has no deadline.
const (
	DefaultActionTimeout = 30 * time.Second
	DefaultExpectTimeout = 5 * time.Second
)

// DefaultMaxDownload is the largest download, in bytes, without the MaxDownload option.
const DefaultMaxDownload = 256 << 20

type contextConfig struct {
	width, height     int
	baseURL           string
	locale            string
	timezone          string
	userAgent         string
	headers           map[string]string
	colorScheme       string
	ignoreHTTPSErrors bool
	testIDAttribute   string
	actionTimeout     time.Duration
	expectTimeout     time.Duration
	hydrationGrace    time.Duration
	storageState      *StorageState
	maxDownload       int64
	acceptDownloads   bool
	history           bool
	keepBodies        int64
}

// ContextOption configures an isolated browser context, or the context that
// NewPage creates.
type ContextOption interface{ applyContext(*contextConfig) }

type contextOption func(*contextConfig)

func (o contextOption) applyContext(c *contextConfig) { o(c) }

// Viewport sets the page size, at most 25 million pixels. The default is 1280 by 720.
func Viewport(width, height int) ContextOption {
	return contextOption(func(c *contextConfig) { c.width, c.height = width, height })
}

// BaseURL resolves relative addresses given to Goto, WaitForURL and ToHaveURL.
func BaseURL(url string) ContextOption {
	return contextOption(func(c *contextConfig) { c.baseURL = url })
}

// Locale sets navigator.language, Accept-Language and number formats.
func Locale(tag string) ContextOption {
	return contextOption(func(c *contextConfig) { c.locale = tag })
}

// Timezone sets the time zone, for example "Europe/Paris".
func Timezone(id string) ContextOption {
	return contextOption(func(c *contextConfig) { c.timezone = id })
}

// UserAgent replaces the user agent.
func UserAgent(ua string) ContextOption {
	return contextOption(func(c *contextConfig) { c.userAgent = ua })
}

// Headers adds these headers to every request. Several values of one name go out as one,
// with commas between them, or semicolons for Cookie.
func Headers(h http.Header) ContextOption {
	return contextOption(func(c *contextConfig) {
		c.headers = map[string]string{}
		for name, values := range h {
			separator := ", "
			if http.CanonicalHeaderKey(name) == "Cookie" {
				separator = "; "
			}
			if len(values) > 0 {
				c.headers[name] = strings.Join(values, separator)
			}
		}
	})
}

// ColorScheme sets prefers-color-scheme: "light" (default) or "dark".
func ColorScheme(s string) ContextOption {
	return contextOption(func(c *contextConfig) { c.colorScheme = s })
}

// IgnoreHTTPSErrors accepts invalid certificates.
func IgnoreHTTPSErrors() ContextOption {
	return contextOption(func(c *contextConfig) { c.ignoreHTTPSErrors = true })
}

// TestIDAttribute changes the attribute GetByTestID reads. Default: data-testid.
func TestIDAttribute(name string) ContextOption {
	return contextOption(func(c *contextConfig) { c.testIDAttribute = name })
}

// Timeouts replaces the default limits for actions and expectations.
func Timeouts(action, expect time.Duration) ContextOption {
	return contextOption(func(c *contextConfig) { c.actionTimeout, c.expectTimeout = action, expect })
}

// HydrationGrace bounds the time an action waits for a server-rendered control
// to get its event listeners, counted from the load of the page. A document whose
// controls have none is waited for only once. Zero turns the wait off.
func HydrationGrace(d time.Duration) ContextOption {
	return contextOption(func(c *contextConfig) { c.hydrationGrace = d })
}

// MaxDownload limits the size of one download in bytes, and that of all files of
// the context to four times as much. Above it the download is cancelled and its
// error says so. The browser reports the size twice a second, so a fast server can
// pass the limit for a moment. The default is DefaultMaxDownload.
func MaxDownload(bytes int64) ContextOption {
	return contextOption(func(c *contextConfig) { c.maxDownload = bytes })
}

// AcceptDownloads lets the pages of the context write files at any time, up to the limits
// of MaxDownload. Without it a download is refused unless a call of Page.Download waits for
// it.
func AcceptDownloads() ContextOption {
	return contextOption(func(c *contextConfig) { c.acceptDownloads = true })
}

// KeepBodies lets the browser keep the content of every response, up to this many bytes
// for each renderer, for the methods Body, Text and JSON. It forgets the oldest first, and
// all of them when the page leaves.
func KeepBodies(bytes int64) ContextOption {
	return contextOption(func(c *contextConfig) { c.keepBodies = bytes })
}

// History keeps the last 200 messages of the console, the last 200 exceptions and the last
// 100 requests of each page, for ConsoleMessages, PageErrors and Requests.
func History() ContextOption {
	return contextOption(func(c *contextConfig) { c.history = true })
}

// WithStorageState starts the context with saved cookies and local storage.
func WithStorageState(s *StorageState) ContextOption {
	return contextOption(func(c *contextConfig) { c.storageState = s })
}
