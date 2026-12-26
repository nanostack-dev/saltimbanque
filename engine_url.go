package saltimbanque

import (
	"context"
	"crypto/rand"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/nanostack-dev/saltimbanque/internal/glob"
)

// urlMatcher tells whether an address is the wanted one.
type urlMatcher func(ctx context.Context, address string) (bool, error)

func randomID() string { return rand.Text() }

// urlMatcher accepts a glob string, resolved against the base URL, a Regex, or a function.
// An empty string matches every address. The function it returns can be called
// while the page navigates.
func (p *Page) urlMatcher(pattern any) (urlMatcher, error) {
	if v, ok := pattern.(Regex); ok && portableRegexp(v) == nil {
		return p.scriptMatcher(v), nil
	}
	return p.context.urlMatcher(pattern)
}

// urlMatcher is that of a page for a pattern that needs no script.
func (c *BrowserContext) urlMatcher(pattern any) (urlMatcher, error) {
	return matcherFrom(c.cfg.baseURL, pattern)
}

// socketMatcher is urlMatcher for the address of a WebSocket: a base address of http is one
// of ws then.
func (c *BrowserContext) socketMatcher(pattern any) (urlMatcher, error) {
	base := c.cfg.baseURL
	if len(base) >= 4 && strings.EqualFold(base[:4], "http") {
		base = "ws" + strings.ToLower(base[4:5]) + base[5:]
	}
	return matcherFrom(base, pattern)
}

func matcherFrom(base string, pattern any) (urlMatcher, error) {
	switch v := pattern.(type) {
	case string:
		if v == "" {
			return func(context.Context, string) (bool, error) { return true, nil }, nil
		}
		re, err := glob.Compile(base, v)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		return goMatcher(re), nil
	case Regex:
		re := portableRegexp(v)
		if re == nil {
			return nil, fmt.Errorf("%w: the regular expression /%s/%s has syntax that only the page knows, and the page waits for the route: use a func(string) bool", ErrInvalid, v.Source, v.Flags)
		}
		return goMatcher(re), nil
	case func(string) bool:
		if v != nil {
			return func(_ context.Context, address string) (bool, error) { return v(address), nil }, nil
		}
	}
	return nil, fmt.Errorf("%w: an address pattern is a string, a Regex or a func(string) bool, not %T", ErrInvalid, pattern)
}

func goMatcher(re *regexp.Regexp) urlMatcher {
	return func(_ context.Context, address string) (bool, error) { return re.MatchString(address), nil }
}

// scriptMatcher runs the expression in the page, for syntax that Go does not have.
func (p *Page) scriptMatcher(r Regex) urlMatcher {
	return func(ctx context.Context, address string) (bool, error) {
		for {
			var ok bool
			err := p.mainFrame().evalFunc(ctx, utilityWorld, "function(s, f, u) { return new RegExp(s, f).test(u) }", &ok, r.Source, r.Flags, address)
			if err == nil || !retriable(err) {
				return ok, err
			}
			if err := pause(ctx, retryPause); err != nil {
				return false, err
			}
		}
	}
}

// sameInGo reports whether an expression has only syntax that means the same in
// JavaScript and in Go: no lookaround, back reference, named group or letter escape.
func sameInGo(source string) bool {
	class := false
	for i := 0; i < len(source); i++ {
		switch c := source[i]; {
		case c == '\\':
			i++
			if i == len(source) {
				return false
			}
			letter := source[i] >= utf8.RuneSelf || source[i] >= '0' && source[i] <= '9' || source[i]|0x20 >= 'a' && source[i]|0x20 <= 'z'
			if letter && !strings.ContainsRune("dDwWsS", rune(source[i])) && (class || source[i]|0x20 != 'b') {
				return false
			}
		case class:
			if c == '[' {
				return false // "[[:alpha:]]" is a Go class
			}
			class = c != ']'
		case c == '[':
			class = true
			rest := strings.TrimPrefix(source[i+1:], "^")
			if strings.HasPrefix(rest, "]") {
				return false // the empty class of JavaScript
			}
		case c == '(':
			if strings.HasPrefix(source[i+1:], "?") && !strings.HasPrefix(source[i+1:], "?:") {
				return false
			}
		}
	}
	return !class
}

func portableRegexp(r Regex) *regexp.Regexp {
	if !sameInGo(r.Source) {
		return nil
	}
	flags := ""
	for _, f := range r.Flags {
		switch f {
		case 'i', 's', 'm':
			flags += string(f)
		case 'g', 'u':
		default:
			return nil
		}
	}
	source := r.Source
	if flags != "" {
		source = "(?" + flags + ")" + source
	}
	re, err := regexp.Compile(source)
	if err != nil {
		return nil
	}
	return re
}
