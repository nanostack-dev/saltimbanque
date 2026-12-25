package saltimbanque

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// urlMatcher tells whether an address is the wanted one.
type urlMatcher func(ctx context.Context, address string) (bool, error)

func randomID() string { return rand.Text() }

// urlMatcher accepts a glob string, resolved against the base URL, a Regex, or a function.
// An empty string matches every address. The function it returns can be called
// while the page navigates.
func (p *Page) urlMatcher(pattern any) (urlMatcher, error) {
	switch v := pattern.(type) {
	case string:
		if v == "" {
			return func(context.Context, string) (bool, error) { return true, nil }, nil
		}
		re, err := globRegexp(resolveGlob(p.config().baseURL, v))
		if err != nil {
			return nil, err
		}
		return goMatcher(re), nil
	case Regex:
		if re := portableRegexp(v); re != nil {
			return goMatcher(re), nil
		}
		return p.scriptMatcher(v), nil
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

// globRegexp translates a glob the way Playwright does (isomorphic/urlMatch.ts):
// "*" stops at a slash, "**" does not, {a,b} is a choice, everything else, "?"
// included, is literal.
func globRegexp(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	group := false
	chars := []rune(glob)
	for i := 0; i < len(chars); i++ {
		c := chars[i]
		switch {
		case c == '\\' && i+1 < len(chars):
			i++
			b.WriteString(literalPattern(chars[i]))
		case c == '*':
			afterSlash := i > 0 && chars[i-1] == '/'
			stars := 1
			for i+1 < len(chars) && chars[i+1] == '*' {
				stars++
				i++
			}
			switch beforeSlash := i+1 < len(chars) && chars[i+1] == '/'; {
			case stars == 1:
				b.WriteString("[^/]*")
			case beforeSlash && afterSlash:
				b.WriteString("(?:.+/)?") // "/a/**/b" also matches "/a/b"
				i++
			case beforeSlash:
				b.WriteString(".*/")
				i++
			default:
				b.WriteString(".*")
			}
		case c == '{':
			if group {
				return nil, fmt.Errorf("%w: pattern %q has a { inside {}", ErrInvalid, glob)
			}
			group = true
			b.WriteString("(?:")
		case c == '}':
			if !group {
				return nil, fmt.Errorf("%w: pattern %q has a } without {", ErrInvalid, glob)
			}
			group = false
			b.WriteString(")")
		case c == ',' && group:
			b.WriteString("|")
		default:
			b.WriteString(literalPattern(c))
		}
	}
	if group {
		return nil, fmt.Errorf("%w: pattern %q has a { without }", ErrInvalid, glob)
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// literalPattern matches a character as it is or, where addresses encode it, encoded.
func literalPattern(c rune) string {
	quoted := regexp.QuoteMeta(string(c))
	if c == ' ' || c == '"' || c == '<' || c == '>' || c >= utf8.RuneSelf && c != utf8.RuneError {
		return "(?:" + quoted + "|" + strings.ReplaceAll(url.QueryEscape(string(c)), "+", "%20") + ")"
	}
	return quoted
}

// resolveGlob completes a relative glob with the base URL, and an address without
// a path with a slash, as browsers do.
func resolveGlob(base, glob string) string {
	if strings.HasPrefix(glob, "*") {
		return glob
	}
	// Characters with a meaning in a glob, or in an address, must survive the
	// resolution, so stand-ins take their place.
	var kept []string
	keep := func(s string) string {
		kept = append(kept, s)
		return fmt.Sprintf("saltimbanqueglob%dx", len(kept)-1)
	}
	guarded := globSyntax.ReplaceAllStringFunc(glob, keep)
	scheme, rest, absolute := strings.Cut(guarded, "://")
	if absolute {
		if !strings.Contains(rest, "/") {
			guarded = scheme + "://" + rest + "/"
		}
	} else if base != "" && !opaqueScheme.MatchString(glob) {
		b, err := url.Parse(base)
		if err != nil {
			return glob
		}
		u, err := b.Parse(guarded)
		if err != nil {
			return glob
		}
		guarded = u.String()
	}
	for i := len(kept) - 1; i >= 0; i-- {
		guarded = strings.Replace(guarded, fmt.Sprintf("saltimbanqueglob%dx", i), kept[i], 1)
	}
	return guarded
}

var (
	globSyntax   = regexp.MustCompile(`\{[^{}]*\}|\\.|\*+|[{}]`)
	opaqueScheme = regexp.MustCompile(`^(?:about|data|chrome|file|blob):`)
)
