package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// ChromiumConnect changes ConnectChromium. The zero value is fine for most.
type ChromiumConnect struct {
	// Local tells that the browser sees the files of this machine. Downloads need it, and with
	// it uploads have no limit.
	Local bool

	// Untouched leaves the media settings, such as dark mode, and the downloads of the context
	// of the profile alone. Take it for the browser of a person. Contexts of NewContext are not
	// affected.
	Untouched bool
}

// ConnectChromium uses a Chromium that runs already, by its debugging port. The first of Contexts
// is that of its profile, with the pages that are open, in no particular order. NewContext makes others beside it.
//
//	browser, err := saltimbanque.ConnectChromium(ctx, "http://127.0.0.1:9222", saltimbanque.ChromiumConnect{Local: true})
//	if err != nil {
//		return err
//	}
//	defer browser.Close()
//	page := browser.Contexts()[0].Pages()[0]
//
// endpoint can also be the address of the browser itself, which begins with ws:// or wss://.
// Close ends only the connection, and the contexts that were made through it. The browser and
// its open pages stay. Pages that have crashed are left out. One that does not answer within
// some seconds comes later, see OnPage.
//
// Files that the pages load for their user stay where the browser puts them: Page.Download takes
// one, and it needs Local. The options of Launch that a running browser cannot take over, such
// as Dialer, are those of the program that has started it.
//
// A Chromium that was started without --disable-features=IgnoreDuplicateNavs can ignore a link that
// a page has followed less than three seconds before, such as a second download of one file. The
// click fails then, and says so.
//
//saltimbanquetest:plain
func ConnectChromium(ctx context.Context, endpoint string, o ChromiumConnect, opts ...ConnectOption) (*Browser, error) {
	cfg := &connectConfig{}
	for _, o := range opts {
		o.applyConnect(cfg)
	}
	cfg.browser = Chromium
	b, err := connectChromium(ctx, endpoint, &o, cfg)
	if err != nil {
		return nil, launchError("connect", err)
	}
	return b, nil
}

func connectChromium(ctx context.Context, endpoint string, o *ChromiumConnect, cfg *connectConfig) (*Browser, error) {
	ctx, cancel := withDefaultTimeout(ctx, launchLimit)
	defer cancel()
	address, err := url.Parse(endpoint)
	if err == nil && (address.Scheme == "http" || address.Scheme == "https") && address.Host != "" {
		address, err = findDebugger(ctx, address, cfg.headers)
		if err != nil {
			return nil, err
		}
	}
	if err != nil || !isWebSocket(address) {
		return nil, fmt.Errorf("%w: the endpoint has to start with http:// or ws:// and a host, such as http://127.0.0.1:9222", ErrInvalid)
	}
	b, err := connect(ctx, address, cfg, func(r *remote, _ *connectConfig, _ *url.URL, _ http.Header) error {
		r.isLocal, r.isShared = o.Local, true
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := b.openShared(ctx, o.Untouched); err != nil {
		return nil, errors.Join(b.rootError(err), b.Close())
	}
	return b, nil
}

// findDebugger asks a debugging port for the address of its browser.
func findDebugger(ctx context.Context, at *url.URL, headers http.Header) (*url.URL, error) {
	client := connectClient()
	defer client.CloseIdleConnections()
	asked := *at
	asked.Path = strings.TrimSuffix(at.Path, "/") + "/json/version/"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asked.String(), nil)
	if err != nil {
		return nil, connectError(at, err)
	}
	maps.Copy(req.Header, headers)
	res, err := client.Do(req)
	if err != nil {
		return nil, connectError(at, err)
	}
	defer res.Body.Close()
	var known struct {
		Address string `json:"webSocketDebuggerUrl"`
	}
	text, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, connectError(at, err)
	}
	if res.StatusCode == http.StatusOK && json.Unmarshal(text, &known) == nil && known.Address != "" {
		return url.Parse(known.Address)
	}
	return nil, fmt.Errorf("%w: %s answers with status %d and is no debugging port: start the browser with --remote-debugging-port, or give the ws:// address of the browser", ErrInvalid, at.Host, res.StatusCode)
}

// pageLimit is how long ConnectChromium waits for each open page. One can be busy for ever.
const pageLimit = 5 * time.Second

// openShared takes over the context of a profile that somebody else uses.
func (b *Browser) openShared(ctx context.Context, untouched bool) error {
	cfg := makeContextConfig(func(c *contextConfig) {
		c.page.Size = driver.Size{} // that of the window
		if untouched {
			c.page.Untouched, c.page.Media = true, driver.Media{}
		}
	})
	c, err := b.openProfile(ctx, cfg, nil)
	if err != nil {
		return err
	}
	b.mu.Lock()
	pages := slices.Clone(c.pages)
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, pageLimit)
	defer cancel()
	for _, p := range pages {
		select {
		case <-p.introduced:
		case <-ctx.Done():
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c.arriving = false
	return nil
}
