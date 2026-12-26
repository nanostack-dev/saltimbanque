// Package redact finds secrets in texts and replaces them. A page or a customer can
// write both the secret and the text, so the time grows only with the size of the
// text times the number of secrets, and no secret becomes a pattern of package regexp.
package redact

import (
	"context"
	"encoding/base64"
	"net/url"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Mark is written in place of each secret.
const Mark = "***"

const (
	shortestEncoded = 8       // bytes of a secret that is also looked for in base64
	longestEncoded  = 4 << 10 // a longer text is a document, not a credential
	shortestLine    = 8       // a line of a secret that counts on its own
	mostLines       = 200
	shortestDecoded = 4 // or %61 would hide each a
)

// Set holds secrets. The zero value is ready, and safe for concurrent use.
type Set struct {
	mu       sync.Mutex
	plain    []string
	known    map[string]bool // the texts of plain
	patterns []*pattern
	squeezed []*pattern // without white space, see Across
}

// Add registers a secret. Each line of a long secret, such as a key file, counts on
// its own too, and so does what a secret stands for that is encoded for an address. It
// reports false for one that is known.
func (s *Set) Add(secret string) (added bool) {
	added = s.add(secret)
	if text, err := url.QueryUnescape(secret); err == nil && strings.Contains(secret, "%") && len(text) >= shortestDecoded {
		added = s.add(text) || added
	}
	return added
}

func (s *Set) add(secret string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.known[secret] {
		return false
	}
	plain, encoded := parts(secret)
	if len(plain) == 0 {
		return false
	}
	if s.known == nil {
		s.known = map[string]bool{}
	}
	s.known[secret] = true
	s.plain = append(s.plain, secret)
	for _, text := range plain {
		s.patterns = append(s.patterns, newPattern(text, false))
		s.squeezed = append(s.squeezed, newPattern(dense(text), false))
	}
	for _, text := range encoded {
		s.patterns = append(s.patterns, newPattern(text, true))
	}
	if name := fileName(plain[0]); name != plain[0] && strings.Trim(name, "_") != "" {
		s.patterns = append(s.patterns, newPattern(name, false))
	}
	return true
}

// fileName returns what Chromium makes of a secret in the name of a download.
func fileName(secret string) string {
	return strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cc, unicode.Cf) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, strings.Trim(secret, ".~"))
}

// parts returns the texts that count as the secret: the whole, with and without its
// line breaks, the lines of a long one, and what base64 makes of the whole.
func parts(secret string) (plain, encoded []string) {
	trim := func(s string) string {
		return strings.TrimFunc(s, func(r rune) bool { return symbol(r) == ' ' || invisible(r) })
	}
	text := trim(secret)
	if text == "" {
		return nil, nil
	}
	plain = []string{text}
	if n := len(text); n >= shortestEncoded && n <= longestEncoded {
		encoded = inBase64(text)
	}
	lines := strings.Split(text, "\n")
	if len(lines) == 1 || len(lines) > mostLines {
		return plain, encoded
	}
	// A field of one line drops the line breaks.
	plain = append(plain, strings.NewReplacer("\r", "", "\n", "").Replace(text))
	for _, line := range lines {
		if line = trim(line); len(line) >= shortestLine {
			plain = append(plain, line)
		}
	}
	return plain, encoded
}

// inBase64 returns what base64 makes of a secret at each of the three places where it
// can start, without the characters at both ends that depend on its neighbours.
func inBase64(secret string) []string {
	var out []string
	for before, first := range []int{0, 2, 3} {
		bytes := append(make([]byte, before), secret...)
		out = append(out, base64.StdEncoding.EncodeToString(bytes)[first:len(bytes)*8/6])
	}
	return out
}

// Secrets returns the values as they were given, and decoded.
func (s *Set) Secrets() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.plain)
}

// Holds reports whether the text has a secret. When ctx ends first, it says yes.
func (s *Set) Holds(ctx context.Context, text string) bool {
	hidden, err := s.find(ctx, text, false)
	return err != nil || slices.Contains(hidden, true)
}

// Text replaces every secret with Mark. When ctx ends first, it replaces everything.
func (s *Set) Text(ctx context.Context, text string) string { return s.replace(ctx, text, false) }

// Short is Text for at most limit bytes of the text, with dots where it was cut. The
// text is cut before the search. So the start of a secret at the cut is replaced too,
// however short it is.
func (s *Set) Short(ctx context.Context, text string, limit int) string {
	if len(text) <= limit {
		return s.Text(ctx, text)
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return s.replace(ctx, text[:limit], true) + "…"
}

func (s *Set) replace(ctx context.Context, text string, cut bool) string {
	hidden, err := s.find(ctx, text, cut)
	if err != nil {
		return Mark
	}
	if !slices.Contains(hidden, true) {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); {
		end := i + 1
		for end < len(text) && hidden[end] == hidden[i] {
			end++
		}
		if hidden[i] {
			b.WriteString(Mark)
		} else {
			b.WriteString(text[i:end])
		}
		i = end
	}
	return b.String()
}

// find tells for each byte of the text whether it belongs to a secret. cut says that
// the text goes on after its end.
func (s *Set) find(ctx context.Context, text string, cut bool) ([]bool, error) {
	s.mu.Lock()
	patterns := slices.Clone(s.patterns)
	s.mu.Unlock()
	return find(ctx, patterns, text, cut)
}

func find(ctx context.Context, patterns []*pattern, text string, cut bool) ([]bool, error) {
	if len(patterns) == 0 || text == "" {
		return nil, nil
	}
	c := &scan{
		text: text, cut: cut, escapes: escapes(text), hidden: make([]bool, len(text)),
		matches: make([][ways]match, len(text)+1),
	}
	for _, p := range patterns {
		if err := c.run(ctx, p); err != nil {
			return nil, err
		}
	}
	return c.hidden, nil
}

// symbol is a character without what a page may change: its case, and the kind of
// white space.
func symbol(r rune) rune {
	switch {
	case r >= 'A' && r <= 'Z':
		return r + 'a' - 'A'
	case r > ' ' && r < 0x7F:
		return r
	case unicode.IsSpace(r) || unicode.Is(unicode.Z, r):
		return ' '
	}
	return unicode.ToLower(unicode.ToUpper(r))
}

// invisible characters come and go when a page shows a text.
func invisible(r rune) bool { return r == 0x200B || r == 0xAD }
