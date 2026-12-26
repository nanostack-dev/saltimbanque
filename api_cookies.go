package saltimbanque

import (
	"context"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Cookies returns the cookies, or those that a request to one of the addresses would have.
func (a *APIContext) Cookies(ctx context.Context, urls ...string) ([]Cookie, error) {
	return a.context.Cookies(ctx, urls...)
}

// AddCookies sets cookies, see BrowserContext.AddCookies.
func (a *APIContext) AddCookies(ctx context.Context, cookies ...Cookie) error {
	return a.context.AddCookies(ctx, cookies...)
}

// ClearCookies removes all cookies, or those that match one of the filters.
func (a *APIContext) ClearCookies(ctx context.Context, only ...CookieFilter) error {
	return a.context.ClearCookies(ctx, only...)
}

// StorageState returns the cookies and the local storage of the context. A client of NewAPI
// has no pages, so it returns the local storage that WithStorageState gave it.
func (a *APIContext) StorageState(ctx context.Context) (*StorageState, error) {
	s, err := a.context.StorageState(ctx)
	if given := a.context.cfg.storageState; err == nil && a.alone != nil && given != nil {
		s.Origins = append(s.Origins, given.Origins...)
	}
	return s, err
}

// cookieLine is the header of a request to u.
func cookieLine(list []Cookie, u *url.URL) string {
	var parts []string
	for _, k := range list {
		switch {
		case !k.goesTo(u):
		case k.Name == "":
			parts = append(parts, k.Value)
		default:
			parts = append(parts, k.Name+"="+k.Value)
		}
	}
	return strings.Join(parts, "; ")
}

// keepCookies stores what an answer sets. One that the browser refuses does not stop the
// others, as in a page.
func (a *APIContext) keepCookies(ctx context.Context, from *url.URL, lines []string) {
	var list []driver.Cookie
	for _, line := range lines {
		if k, ok := parseSetCookie(line, from, time.Now()); ok {
			list = append(list, k)
		}
	}
	if len(list) < 2 || a.context.setCookies(ctx, list) != nil {
		for _, k := range list {
			_ = a.context.setCookies(ctx, []driver.Cookie{k})
		}
	}
}

// parseSetCookie reads a Set-Cookie header by RFC 6265. The Expires of one that is over is 0,
// which removes it.
func parseSetCookie(line string, from *url.URL, now time.Time) (driver.Cookie, bool) {
	pair, rest, _ := strings.Cut(line, ";")
	name, value, named := strings.Cut(pair, "=")
	if !named {
		name, value = "", pair
	}
	host := hostOf(from)
	isIP := net.ParseIP(strings.Trim(host, "[]")) != nil
	k := driver.Cookie{Name: strings.TrimSpace(name), Value: strings.TrimSpace(value), Domain: host, Expires: -1}
	maxAge, shared := false, false
	for attribute := range strings.SplitSeq(rest, ";") {
		key, value, _ := strings.Cut(attribute, "=")
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "max-age": // wins over Expires
			if left, ok := parseMaxAge(value); ok {
				k.Expires, maxAge = expiry(now.Add(left), now), true
			}
		case "expires":
			if at, ok := parseCookieDate(value); ok && !maxAge {
				k.Expires = expiry(at, now)
			}
		case "domain":
			if domain := strings.ToLower(strings.TrimPrefix(value, ".")); domain != "" {
				k.Domain, shared = domain, !isIP
			}
		case "path":
			k.Path = value
		case "secure":
			k.Secure = true
		case "httponly":
			k.HTTPOnly = true
		case "samesite":
			for _, known := range []string{"Strict", "Lax", "None"} {
				if strings.EqualFold(value, known) {
					k.SameSite = known
				}
			}
		}
	}
	if shared && strings.Contains(k.Domain, ".") { // nobody shares cookies with all of "com"
		k.Domain = "." + k.Domain
	}
	if !strings.HasPrefix(k.Path, "/") {
		path := from.EscapedPath()
		k.Path = path[:max(1, strings.LastIndex(path, "/"))]
	}
	valid := k.Name != "" || k.Value != ""
	return k, valid && (k.Domain == host || strings.HasPrefix(k.Domain, ".") && strings.HasSuffix("."+host, k.Domain))
}

func parseMaxAge(value string) (time.Duration, bool) {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, false
	}
	const century = 100 * 365 * 24 * 3600
	return time.Duration(max(-1, min(n, century))) * time.Second, true
}

func expiry(at, now time.Time) float64 {
	if !at.After(now) {
		return 0
	}
	return min(seconds(at), lastExpiry)
}

func seconds(at time.Time) float64 { return float64(at.UnixMilli()) / 1000 }

// parseCookieDate reads a date in any order of its parts, as RFC 6265 asks for.
func parseCookieDate(s string) (time.Time, bool) {
	day, year, clock, month := -1, -1, "", time.Month(0)
	parts := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ':' })
	for _, part := range parts {
		n, err := strconv.Atoi(part)
		switch {
		case clock == "" && strings.Count(part, ":") == 2:
			clock = part
		case err == nil && day < 0 && len(part) <= 2:
			day = n
		case err == nil && year < 0 && (len(part) == 2 || len(part) == 4):
			year = n
		case err != nil && month == 0 && len(part) >= 3:
			for m := time.January; m <= time.December; m++ {
				if strings.EqualFold(part[:3], m.String()[:3]) {
					month = m
				}
			}
		}
	}
	switch {
	case year >= 0 && year < 70:
		year += 2000
	case year >= 70 && year < 100:
		year += 1900
	}
	at, err := time.Parse("15:4:5", clock)
	if err != nil || day < 1 || day > 31 || year < 0 || month == 0 {
		return time.Time{}, false
	}
	return time.Date(year, month, day, at.Hour(), at.Minute(), at.Second(), 0, time.UTC), true
}

// jar holds the cookies of a client without a browser. The other methods of a driver are never
// called: there is no page.
type jar struct {
	driver.Context

	mu   sync.Mutex
	list []driver.Cookie
}

func (*jar) SetWatch(_ driver.Watch, done func()) { done() }

func (j *jar) Cookies(context.Context) ([]driver.Cookie, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := seconds(time.Now())
	j.list = slices.DeleteFunc(j.list, func(k driver.Cookie) bool { return k.Expires >= 0 && k.Expires <= now })
	return slices.Clone(j.list), nil
}

func (j *jar) SetCookies(_ context.Context, list []driver.Cookie) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, k := range list {
		k.Domain = strings.ToLower(k.Domain)
		at := slices.IndexFunc(j.list, func(o driver.Cookie) bool {
			return o.Name == k.Name && o.Domain == k.Domain && o.Path == k.Path && o.PartitionKey == k.PartitionKey
		})
		if at < 0 {
			j.list = append(j.list, k)
		} else {
			j.list[at] = k
		}
	}
	return nil
}

func (j *jar) ClearCookies(context.Context) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.list = nil
	return nil
}
