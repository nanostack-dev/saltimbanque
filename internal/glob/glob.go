// Package glob matches addresses with patterns such as **/api/*.
package glob

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Compile returns an expression for the addresses that the pattern means. A relative pattern
// starts from base, which can be empty.
func Compile(base, pattern string) (*regexp.Regexp, error) { return translate(resolve(base, pattern)) }

// Quote returns a pattern that matches s alone.
func Quote(s string) string { return special.ReplaceAllString(s, `\$0`) }

var special = regexp.MustCompile(`[\\*{},]`)

// translate turns a glob into an expression the way Playwright does (isomorphic/urlMatch.ts):
// "*" stops at a slash, "**" does not, {a,b} is a choice, everything else, "?"
// included, is literal.
func translate(glob string) (*regexp.Regexp, error) {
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
				return nil, fmt.Errorf("the pattern %q has a { inside {}", glob)
			}
			group = true
			b.WriteString("(?:")
		case c == '}':
			if !group {
				return nil, fmt.Errorf("the pattern %q has a } without {", glob)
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
		return nil, fmt.Errorf("the pattern %q has a { without }", glob)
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

// resolve completes a relative glob with the base URL, and an address without
// a path with a slash, as browsers do.
func resolve(base, glob string) string {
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
