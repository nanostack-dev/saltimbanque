package saltimbanque

import (
	"net/http"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Default limits for calls whose context has no deadline.
const (
	DefaultActionTimeout = 30 * time.Second
	DefaultExpectTimeout = 5 * time.Second
)

// DefaultMaxDownload is the largest download, in bytes, without the MaxDownload option.
const DefaultMaxDownload = 256 << 20

type contextConfig struct {
	page                driver.Settings // of the pages when they open
	noViewport          bool
	device              error    // why there is no such device
	permissions         []string // for all origins
	blockServiceWorkers bool
	baseURL             string
	testIDAttribute     string
	actionTimeout       time.Duration
	navigationTimeout   time.Duration // 0 is actionTimeout
	expectTimeout       time.Duration
	hydrationGrace      time.Duration
	storageState        *StorageState
	maxDownload         int64
	acceptDownloads     bool
	history             bool
	keepBodies          int64
	proxy               *ProxyServer
	credentials         []HTTPCredentials
	certificates        []ClientCertificate
	onlyVisible         bool
	engines             []selectorEngine
	video               *videoConfig // nil without videos
}

// ContextOption configures an isolated browser context, or the context that
// NewPage creates.
type ContextOption interface {
	PersistentOption
	applyContext(*contextConfig)
}

type contextOption func(*contextConfig)

func (o contextOption) applyContext(c *contextConfig) { o(c) }

func (o contextOption) applyPersistent(_ *launchConfig, c *contextConfig) { o(c) }

// SharedOption works for a context and for a client of NewAPI.
type SharedOption interface {
	ContextOption
	APIOption
}

type sharedOption func(*contextConfig)

func (o sharedOption) applyContext(c *contextConfig) { o(c) }

func (o sharedOption) applyPersistent(_ *launchConfig, c *contextConfig) { o(c) }
func (o sharedOption) applyAPI(c *apiConfig)                             { o(&c.contextConfig) }

// HTTPOption works for a context, for a client of NewAPI and for one of its requests.
type HTTPOption interface {
	SharedOption
	RequestOption
}

type httpOption struct {
	sharedOption
	requestOption
}

// Viewport sets the page size, at most 25 million pixels. The default is 1280 by 720.
func Viewport(width, height int) ContextOption {
	return contextOption(func(c *contextConfig) { c.noViewport, c.page.Size = false, driver.Size{Width: width, Height: height} })
}

// BaseURL resolves relative addresses given to Goto, WaitForURL, ToHaveURL and APIContext.
func BaseURL(url string) SharedOption {
	return sharedOption(func(c *contextConfig) { c.baseURL = url })
}

// Locale sets navigator.language, Accept-Language and number formats.
func Locale(tag string) ContextOption {
	return contextOption(func(c *contextConfig) { c.page.Locale = tag })
}

// Timezone sets the time zone, for example "Europe/Paris".
func Timezone(id string) ContextOption {
	return contextOption(func(c *contextConfig) { c.page.Timezone = id })
}

// UserAgent replaces the user agent.
func UserAgent(ua string) SharedOption {
	return sharedOption(func(c *contextConfig) { c.page.UserAgent = ua })
}

// Headers adds these headers to every request. Several values of one name go out as one,
// with commas between them, or semicolons for Cookie.
func Headers(h http.Header) HTTPOption {
	return httpOption{
		func(c *contextConfig) { c.page.Headers = joinHeaders(h) },
		func(c *requestConfig) { c.headers = joinHeaders(h) },
	}
}

// IgnoreHTTPSErrors accepts invalid certificates.
func IgnoreHTTPSErrors() HTTPOption {
	return httpOption{
		func(c *contextConfig) { c.page.IgnoreHTTPSErrors = true },
		func(c *requestConfig) { c.ignoreHTTPSErrors = true },
	}
}

// TestIDAttribute changes the attribute GetByTestID reads. Default: data-testid.
func TestIDAttribute(name string) ContextOption {
	return contextOption(func(c *contextConfig) { c.testIDAttribute = name })
}

// Timeouts replaces the default limits for actions and expectations.
func Timeouts(action, expect time.Duration) SharedOption {
	return sharedOption(func(c *contextConfig) { c.actionTimeout, c.expectTimeout = action, expect })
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

// WithStorageState starts the context with saved cookies and storage.
func WithStorageState(s *StorageState) SharedOption {
	return sharedOption(func(c *contextConfig) { c.storageState = s })
}

// NavigationTimeout is the limit for Goto, Reload, GoBack, GoForward, SetContent, WaitForURL
// and WaitForLoadState without a deadline. The default is the limit for actions of Timeouts.
func NavigationTimeout(d time.Duration) ContextOption {
	return contextOption(func(c *contextConfig) { c.navigationTimeout = d })
}
