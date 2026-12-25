package saltimbanque

import (
	"context"
	"log/slog"
	"net"
)

// DialFunc opens a network connection, like net.Dialer.DialContext.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

type launchConfig struct {
	browser    BrowserName
	chromium   ChromiumOptions
	executable string
	headed     bool
	env        []string
	dial       DialFunc
	logger     *slog.Logger
}

// LaunchOption changes how the browser starts.
type LaunchOption interface{ applyLaunch(*launchConfig) }

type launchOption func(*launchConfig)

func (o launchOption) applyLaunch(c *launchConfig) { o(c) }

// Executable uses this program. The default is the first match of SALTIMBANQUE_CHROMIUM,
// the browser that `saltimbanque install` downloaded, and one found on the machine.
func Executable(path string) LaunchOption {
	return launchOption(func(c *launchConfig) { c.executable = path })
}

// Headed shows the browser window.
func Headed() LaunchOption { return launchOption(func(c *launchConfig) { c.headed = true }) }

// Env replaces the environment of the browser process. By default it gets only
// PATH, HOME, TMPDIR, LANG, TZ, DISPLAY and font settings, never the whole
// environment of the program.
func Env(env ...string) LaunchOption { return launchOption(func(c *launchConfig) { c.env = env }) }

// Dialer sends every connection of the browser through dial: pages, redirects,
// WebSockets, downloads. Return an error that wraps ErrBlocked to refuse an address;
// addr is the host and port the page asked for, before name resolution.
func Dialer(dial DialFunc) LaunchOption { return launchOption(func(c *launchConfig) { c.dial = dial }) }

// Logger receives debug records of protocol traffic: names, sizes and times, and
// for some commands also ids and the hosts of addresses.
func Logger(l *slog.Logger) LaunchOption { return launchOption(func(c *launchConfig) { c.logger = l }) }
