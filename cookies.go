package saltimbanque

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// StorageState is what a context keeps: cookies, local storage, and with options databases,
// files and passkeys. It has Playwright's JSON format.
//
//saltimbanquetest:plain
type StorageState struct {
	Cookies []Cookie        `json:"cookies"`
	Origins []OriginStorage `json:"origins"`

	// Passkeys come with IncludePasskeys. A context that gets some has them installed.
	Passkeys []Passkey `json:"credentials,omitempty"`
}

// Cookie is a browser cookie.
type Cookie struct {
	Name         string  `json:"name"`
	Value        string  `json:"value"`
	Domain       string  `json:"domain"` // with a dot in front for its subdomains too
	Path         string  `json:"path"`
	Expires      float64 `json:"expires"` // Unix seconds; -1 or 0 for a session cookie
	HTTPOnly     bool    `json:"httpOnly"`
	Secure       bool    `json:"secure"`
	SameSite     string  `json:"sameSite,omitempty"`     // Strict, Lax or None
	PartitionKey string  `json:"partitionKey,omitempty"` // the site of the page, of a partitioned cookie

	// CrossSiteAncestor belongs to PartitionKey, under the name that Playwright gives it in
	// its files. Leave it as it was read: nil means true for a partitioned cookie.
	CrossSiteAncestor *bool `json:"_crHasCrossSiteAncestor,omitempty"`

	// URL is for AddCookies, in place of Domain, Path and Secure.
	URL string `json:"-"`
}

// OriginStorage is what one origin keeps. The databases and the files are as Playwright writes
// them.
type OriginStorage struct {
	Origin       string          `json:"origin"`
	LocalStorage []NameValue     `json:"localStorage"`
	IndexedDB    json.RawMessage `json:"indexedDB,omitempty"` // see IncludeIndexedDB
	OPFS         json.RawMessage `json:"opfs,omitempty"`      // see IncludeOPFS
}

func (o *OriginStorage) empty() bool {
	return len(o.LocalStorage) == 0 && len(o.IndexedDB) <= len("[]") && len(o.OPFS) <= len("[]")
}

// NameValue is one entry of local storage.
type NameValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Save writes the state to a file that only the current user can read, and makes the
// directories that are missing. The file holds secrets: keep it out of the repository.
func (s *StorageState) Save(path string) error {
	text, err := json.MarshalIndent(s, "", "  ")
	if err == nil {
		err = writeFile(path, func(to io.Writer) error {
			_, err := to.Write(append(text, '\n'))
			return err
		})
	}
	if err != nil {
		return &Error{Op: "save the state", Target: path, Reason: err.Error(), Err: err}
	}
	return nil
}

// LoadStorageState reads a file of Save, or one of Playwright. It fails when the file holds
// something that WithStorageState would leave out.
//
//saltimbanquetest:plain
func LoadStorageState(path string) (*StorageState, error) {
	fail := func(kind, err error) (*StorageState, error) {
		return nil, &Error{Op: "load the state", Target: path, Kind: kind, Reason: err.Error(), Err: err}
	}
	text, err := os.ReadFile(path)
	if err != nil {
		return fail(nil, err)
	}
	d := json.NewDecoder(bytes.NewReader(text))
	d.DisallowUnknownFields()
	var s StorageState
	if err := d.Decode(&s); err != nil {
		return fail(ErrInvalid, fmt.Errorf("the file holds something else than cookies, the storage of origins and passkeys: %w", err))
	}
	return &s, nil
}

// CookieFilter names cookies by a string or a Regex. An empty field matches all.
type CookieFilter struct{ Name, Domain, Path any }

// Cookies returns the cookies of the context, or those that a request to one of the
// addresses would have.
func (c *BrowserContext) Cookies(ctx context.Context, urls ...string) (list []Cookie, err error) {
	err = c.do(ctx, "read cookies", strings.Join(urls, " "), func(ctx context.Context) error {
		targets := make([]*url.URL, len(urls))
		for i, address := range urls {
			if targets[i], err = c.siteOf(address); err != nil {
				return err
			}
		}
		all, err := c.cookies(ctx)
		if err != nil {
			return err
		}
		list = []Cookie{}
		for _, k := range all {
			applies := len(targets) == 0
			for _, u := range targets {
				applies = applies || k.goesTo(u)
			}
			if applies {
				list = append(list, k)
			}
		}
		return nil
	})
	return list, err
}

// AddCookies sets cookies, or replaces those of the same name, domain and path. Each has a
// URL, or a Domain and a Path.
//
//	err := page.Context().AddCookies(ctx, saltimbanque.Cookie{Name: "banner", Value: "seen", URL: "https://shop.test"})
func (c *BrowserContext) AddCookies(ctx context.Context, cookies ...Cookie) error {
	return c.do(ctx, "add cookies", "", func(ctx context.Context) error {
		list := make([]driver.Cookie, len(cookies))
		for i, k := range cookies {
			k, err := c.placed(k)
			if err != nil {
				return fmt.Errorf("%w: cookie %q: %w", ErrInvalid, k.Name, err)
			}
			list[i] = k.wire()
		}
		return c.setCookies(ctx, list)
	})
}

// ClearCookies removes all cookies, or those that match one of the filters.
//
//	err := page.Context().ClearCookies(ctx, saltimbanque.CookieFilter{Name: "session"})
func (c *BrowserContext) ClearCookies(ctx context.Context, only ...CookieFilter) error {
	return c.do(ctx, "clear cookies", "", func(ctx context.Context) error {
		if len(only) == 0 {
			return c.contextError(c.driver.ClearCookies(ctx))
		}
		filters := make([]func(Cookie) bool, len(only))
		for i, f := range only {
			var err error
			if filters[i], err = f.matcher(); err != nil {
				return err
			}
		}
		all, err := c.cookies(ctx)
		if err != nil {
			return err
		}
		// Only these change: a page that listens hears nothing of the others.
		var gone []driver.Cookie
		for _, k := range all {
			for _, matches := range filters {
				if matches(k) {
					w := k.wire()
					w.Expires = 0
					gone = append(gone, w)
					break
				}
			}
		}
		return c.setCookies(ctx, gone)
	})
}

func (c *BrowserContext) contextError(err error) error {
	if err == nil {
		return nil
	}
	return c.closedOr(c.browser.rootError(err))
}

func (c *BrowserContext) cookies(ctx context.Context) ([]Cookie, error) {
	// A cookie that a script has just set can still be on its way. To read them there goes the
	// same way, behind it.
	var pages sync.WaitGroup
	for _, p := range c.Pages() {
		pages.Go(func() { p.evalInFrames(ctx, "() => { document.cookie; }") })
	}
	pages.Wait()
	jar, err := c.driver.Cookies(ctx)
	if err != nil {
		return nil, c.contextError(err)
	}
	list := make([]Cookie, len(jar))
	for i, k := range jar {
		list[i] = Cookie{Name: k.Name, Value: k.Value, Domain: k.Domain, Path: k.Path, Expires: k.Expires, HTTPOnly: k.HTTPOnly, Secure: k.Secure, SameSite: k.SameSite, PartitionKey: k.PartitionKey}
		if k.SameSite == "" {
			list[i].SameSite = "Lax"
		}
		if k.PartitionKey != "" {
			list[i].CrossSiteAncestor = &k.CrossSiteAncestor
		}
	}
	return list, nil
}

func (c *BrowserContext) setCookies(ctx context.Context, list []driver.Cookie) error {
	if len(list) == 0 {
		return nil
	}
	if err := c.driver.SetCookies(ctx, list); err != nil {
		return fmt.Errorf("%w: the browser refuses the cookies: %w", ErrInvalid, c.contextError(err))
	}
	return nil
}

// wire returns the cookie as the driver takes it.
func (k Cookie) wire() driver.Cookie {
	w := driver.Cookie{Name: k.Name, Value: k.Value, Domain: k.Domain, Path: k.Path, Expires: k.Expires, HTTPOnly: k.HTTPOnly, Secure: k.Secure, SameSite: k.SameSite, PartitionKey: k.PartitionKey}
	if w.Expires <= 0 {
		w.Expires = -1
	}
	w.CrossSiteAncestor = k.PartitionKey != "" && (k.CrossSiteAncestor == nil || *k.CrossSiteAncestor)
	return w
}

// lastExpiry is the end of the year 9999. The browser takes a later one for a year with five
// digits, and the cookie is gone at once.
const lastExpiry = 253402300799

// placed checks a cookie of the program and puts domain and path in place of its address.
func (c *BrowserContext) placed(k Cookie) (Cookie, error) {
	switch {
	case k.URL == "" && (k.Domain == "" || k.Path == ""):
		return k, errors.New("give it a URL, or a Domain and a Path")
	case k.URL != "" && (k.Domain != "" || k.Path != ""):
		return k, errors.New("give it a URL, or a Domain and a Path, not both")
	case k.Expires < 0 && k.Expires != -1 || k.Expires > lastExpiry:
		return k, fmt.Errorf("the expiry is in Unix seconds, or -1 for a session cookie, not %v", k.Expires)
	case k.URL == "":
		return k, nil
	}
	u, err := c.siteOf(k.URL)
	if err != nil {
		return k, err
	}
	k.URL, k.Domain, k.Secure = "", hostOf(u), u.Scheme == "https"
	k.Path = u.EscapedPath()[:strings.LastIndex(u.EscapedPath(), "/")+1]
	if len(k.Path) > 1 {
		k.Path = strings.TrimSuffix(k.Path, "/")
	}
	return k, nil
}

// siteOf reads an address that cookies belong to. A relative one starts from BaseURL.
func (c *BrowserContext) siteOf(address string) (*url.URL, error) {
	_, u, err := c.cfg.address(address)
	if err != nil {
		return nil, err
	}
	if u.Host == "" {
		return nil, fmt.Errorf("%w: %s has no cookies: write an address such as https://shop.test", ErrInvalid, address)
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

// hostOf returns the host as cookies have it.
func hostOf(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

// goesTo reports whether a request has the cookie, by RFC 6265.
func (k Cookie) goesTo(u *url.URL) bool {
	host, path := hostOf(u), u.EscapedPath()
	inDomain := host == k.Domain || strings.HasPrefix(k.Domain, ".") && strings.HasSuffix("."+host, k.Domain)
	below, inPath := strings.CutPrefix(path, k.Path)
	inPath = inPath && (below == "" || strings.HasSuffix(k.Path, "/") || strings.HasPrefix(below, "/"))
	return inDomain && inPath && (!k.Secure || u.Scheme == "https" || isLocal(host))
}

// isLocal reports whether browsers trust the host without TLS.
func isLocal(host string) bool {
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(strings.Trim(host, "[]")).IsLoopback()
}

func (f CookieFilter) matcher() (func(Cookie) bool, error) {
	field := func(name string, want any) (func(string) bool, error) {
		switch v := want.(type) {
		case nil:
			return func(string) bool { return true }, nil
		case string:
			return func(s string) bool { return s == v }, nil
		case Regex:
			if re := portableRegexp(v); re != nil {
				return re.MatchString, nil
			}
			return nil, fmt.Errorf("%w: %s: only a page can run /%s/%s: write it without lookaround, back references and named groups", ErrInvalid, name, v.Source, v.Flags)
		}
		return nil, fmt.Errorf("%w: %s of a CookieFilter is a string or a Regex, not %T", ErrInvalid, name, want)
	}
	name, err := field("Name", f.Name)
	if err != nil {
		return nil, err
	}
	domain, err := field("Domain", f.Domain)
	if err != nil {
		return nil, err
	}
	path, err := field("Path", f.Path)
	if err != nil {
		return nil, err
	}
	return func(k Cookie) bool { return name(k.Name) && domain(k.Domain) && path(k.Path) }, nil
}
