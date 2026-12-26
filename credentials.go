package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/egress"
)

// NetworkOption works for Launch, for a context and for a client of NewAPI.
type NetworkOption interface {
	LaunchOption
	SharedOption
}

type networkOption struct {
	launchOption
	sharedOption
}

// ProxyServer is a proxy that speaks HTTP or SOCKS5.
type ProxyServer struct {
	URL                string // http://proxy:3128, https://proxy:443 or socks5://proxy:1080
	Username, Password string

	// Bypass has the hosts to reach without the proxy: "shop.test", ".shop.test" for the hosts
	// below it, or "10.0.0.0/8". With a port, only that one counts.
	Bypass []string
}

// Proxy sends the traffic of a browser, a context or a client of NewAPI through a proxy. That
// of a context replaces that of its browser.
//
//	page, err := browser.NewPage(ctx, saltimbanque.Proxy(saltimbanque.ProxyServer{
//		URL: "http://proxy.shop.test:3128", Username: "ci", Password: os.Getenv("PROXY_PASSWORD"),
//	}))
//
// saltimbanque itself connects to the proxy, so the browser never has the password. It does so
// through the Dialer of the browser, if there is one, and Bypass does not go around that.
func Proxy(p ProxyServer) NetworkOption {
	return networkOption{func(c *launchConfig) { c.proxy = &p }, func(c *contextConfig) { c.proxy = &p }}
}

// applyPersistent gives the proxy to the browser, whose switches then hold for its one context.
func (o networkOption) applyPersistent(c *launchConfig, _ *contextConfig) { o.applyLaunch(c) }

// chain returns the proxy for package egress, nil without one.
func (p *ProxyServer) chain(ignoreErrors bool) (*egress.Chain, error) {
	if p == nil {
		return nil, nil //nolint:nilnil // no proxy
	}
	chain, err := egress.NewChain(p.URL, p.Username, p.Password, p.Bypass, !ignoreErrors)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return chain, nil
}

// HTTPCredentials answer a server that asks for a login with status 401.
type HTTPCredentials struct {
	Username, Password string

	// Origin is the server that they are for, such as https://shop.test or
	// http://localhost:8080. AnyOrigin takes its place for all: then every server that a page
	// reaches can ask for the password, those of images and advertisements too.
	Origin    string
	AnyOrigin bool

	// Always makes APIContext send them with each request, before the server asks.
	Always bool
}

// Credentials answers servers that ask for a login. The first entry for an origin counts.
//
//	page, err := browser.NewPage(ctx, saltimbanque.Credentials(saltimbanque.HTTPCredentials{
//		Username: "ada", Password: os.Getenv("SHOP_PASSWORD"), Origin: "https://shop.test",
//	}))
//
// Each request to one of these origins waits for one more message between the browser and the
// program.
func Credentials(list ...HTTPCredentials) SharedOption {
	return sharedOption(func(c *contextConfig) { c.credentials = list })
}

// SetCredentials replaces those of the option Credentials. Without any, nobody answers the
// servers. A browser goes on to use a login that a server has accepted.
func (c *BrowserContext) SetCredentials(ctx context.Context, list ...HTTPCredentials) error {
	return c.do(ctx, "set credentials", "", func(ctx context.Context) error {
		next, err := newLogins(list)
		if err != nil {
			return err
		}
		c.browser.mu.Lock()
		c.useLogins(next)
		told := c.applied()
		c.browser.mu.Unlock()
		for _, ready := range told {
			select {
			case <-ready:
			case <-c.goneCh:
				return errContextClosed
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})
}

// logins are the credentials of a context, in the form for the driver and for APIContext.
type logins struct {
	list   []driver.Login // nil without any
	always []bool
}

func newLogins(list []HTTPCredentials) (*logins, error) {
	if len(list) == 0 {
		return nil, nil //nolint:nilnil // without any
	}
	all := &logins{}
	for _, k := range list {
		origin, err := k.origin()
		if err != nil {
			return nil, fmt.Errorf("%w: credentials of %q: %w", ErrInvalid, k.Username, err)
		}
		all.list = append(all.list, driver.Login{Origin: origin, Username: k.Username, Password: k.Password})
		all.always = append(all.always, k.Always)
	}
	return all, nil
}

func (k *HTTPCredentials) origin() (string, error) {
	switch {
	case k.AnyOrigin && k.Origin != "":
		return "", errors.New("give them an Origin or AnyOrigin, not both")
	case k.AnyOrigin:
		return "", nil
	case k.Origin == "":
		return "", errors.New("say which server they are for, with an Origin such as https://shop.test")
	}
	u, err := url.Parse(k.Origin)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || strings.Trim(u.Path, "/") != "" || u.User != nil || u.RawQuery != "" || strings.Contains(u.Host, "*") {
		return "", fmt.Errorf("an Origin is like https://shop.test or http://localhost:8080, not %q", withoutLogin(k.Origin))
	}
	if strings.ContainsFunc(u.Host, func(r rune) bool { return r > unicode.MaxASCII }) {
		return "", fmt.Errorf("the browser writes the host of %q with xn-- and plain letters: write it in that form", k.Origin)
	}
	return siteOrigin(u), nil
}

// siteOrigin writes the origin of an http address as a browser does.
func siteOrigin(u *url.URL) string {
	host := strings.ToLower(u.Host)
	if port := map[string]string{"http": ":80", "https": ":443"}[u.Scheme]; port != "" {
		host = strings.TrimSuffix(host, port)
	}
	return u.Scheme + "://" + strings.TrimSuffix(host, ":")
}

// login returns the entry for an address, nil without one.
func (l *logins) login(u *url.URL) (login *driver.Login, always bool) {
	if l == nil {
		return nil, false
	}
	i := slices.IndexFunc(l.list, func(k driver.Login) bool { return k.Origin == "" || k.Origin == siteOrigin(u) })
	if i < 0 {
		return nil, false
	}
	return &l.list[i], l.always[i]
}

// useLogins changes the credentials. Their passwords are secrets, and so is the header that
// has them. browserState.mu is held.
func (c *BrowserContext) useLogins(next *logins) {
	c.logins = next
	if next == nil {
		return
	}
	for _, k := range next.list {
		c.AddSecrets(k.Password, strings.TrimPrefix(basicAuth(k.Username, k.Password), "Basic "))
	}
}

// wantedLogins is what the driver has to answer with. browserState.mu is held.
func (c *BrowserContext) wantedLogins() *[]driver.Login {
	if c.logins == nil {
		return nil
	}
	return &c.logins.list
}
