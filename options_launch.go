package saltimbanque

import (
	"context"
	"log/slog"
	"net"
	"time"
)

// DialFunc opens a network connection, like net.Dialer.DialContext.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

type launchConfig struct {
	browser    BrowserName
	chromium   ChromiumOptions
	executable string
	headed     bool
	workDir    string        // empty for that of temporary files
	slowMo     time.Duration // see SlowMo
	env        []string
	dial       DialFunc
	proxy      *ProxyServer
	logger     *slog.Logger

	// Of LaunchPersistent.
	persistent bool
	userData   string // empty for a temporary directory

	certificates []ClientCertificate // of its context, whose traffic goes through the proxy of the browser
	lax          bool                // it accepts wrong certificates of servers
}

// LaunchOption changes how the browser starts.
type LaunchOption interface {
	PersistentOption
	ServeOption
	applyLaunch(*launchConfig)
}

type launchOption func(*launchConfig)

func (o launchOption) applyLaunch(c *launchConfig) { o(c) }

func (o launchOption) applyServe(c *serveConfig) { o(&c.launch) }

func (o launchOption) applyPersistent(c *launchConfig, _ *contextConfig) { o(c) }

// BrowserOption works for a browser that starts, and for one that runs elsewhere.
type BrowserOption interface {
	LaunchOption
	ConnectOption
}

type browserOption struct{ launchOption }

func (o browserOption) applyConnect(c *connectConfig) { o.launchOption(&c.launchConfig) }

// Executable uses this program. The default is the first match of SALTIMBANQUE_CHROMIUM,
// the browser that `saltimbanque install` downloaded, and one found on the machine.
func Executable(path string) LaunchOption {
	return launchOption(func(c *launchConfig) { c.executable = path })
}

// Headed shows the browser window. "saltimbanque install --headed" brings a browser that has one.
func Headed() LaunchOption { return launchOption(func(c *launchConfig) { c.headed = true }) }

// WorkDir makes the private directory of the browser in dir, in place of the directory for
// temporary files, and dir itself if it is missing. It holds the profile, downloads, traces and
// videos until Browser.Close. Take a local disk with enough space.
func WorkDir(dir string) BrowserOption {
	return browserOption{func(c *launchConfig) { c.workDir = dir }}
}

// SlowMo waits this long after each action that a person could do, such as a click or a Goto, so
// that you can follow a headed browser. Reads and expectations do not wait.
//
//	browser, err := saltimbanque.Launch(ctx, saltimbanque.Headed(), saltimbanque.SlowMo(500*time.Millisecond))
func SlowMo(d time.Duration) BrowserOption {
	return browserOption{func(c *launchConfig) { c.slowMo = d }}
}

// Env replaces the environment of the browser process. By default it gets only
// PATH, HOME, TMPDIR, LANG, TZ, DISPLAY and font settings, never the whole
// environment of the program.
func Env(env ...string) LaunchOption { return launchOption(func(c *launchConfig) { c.env = env }) }

// DialOption works for a browser and for a client of NewAPI.
type DialOption interface {
	LaunchOption
	APIOption
}

type dialOption struct {
	launchOption
	dial DialFunc
}

func (o dialOption) applyAPI(c *apiConfig) { c.dial = o.dial }

// Dialer sends every connection of the browser, or of a client of NewAPI, through dial: pages,
// redirects, WebSockets, downloads. Return an error that wraps ErrBlocked to refuse an address;
// addr is the host and port the page asked for, before name resolution.
func Dialer(dial DialFunc) DialOption {
	return dialOption{func(c *launchConfig) { c.dial = dial }, dial}
}

// Logger receives debug records of protocol traffic: names, sizes and times, and
// for some commands also ids and the hosts of addresses.
func Logger(l *slog.Logger) BrowserOption {
	return browserOption{func(c *launchConfig) { c.logger = l }}
}
