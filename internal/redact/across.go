package redact

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"
)

// Across tells which of the texts have a part of a secret when somebody reads them one after
// the other. White space does not count, because nobody knows what stands between two texts.
// When ctx ends first, it returns its error.
func (s *Set) Across(ctx context.Context, texts []string) ([]bool, error) {
	s.mu.Lock()
	patterns := slices.Clone(s.squeezed)
	s.mu.Unlock()
	var b strings.Builder
	ends := make([]int, len(texts))
	for i, text := range texts {
		b.WriteString(dense(text))
		ends[i] = b.Len()
	}
	hidden, err := find(ctx, patterns, b.String(), false)
	if err != nil {
		return nil, err
	}
	found := make([]bool, len(texts))
	for i, end := range ends {
		if hidden != nil && end > 0 {
			start := 0
			if i > 0 {
				start = ends[i-1]
			}
			found[i] = slices.Contains(hidden[start:end], true)
		}
	}
	return found, nil
}

// Reach is the number of characters that Across needs around a text to know whether it has a
// part of a secret.
func (s *Set) Reach() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	longest := 0
	for _, p := range s.squeezed {
		longest = max(longest, len(p.symbols))
	}
	return longest * longestEscape
}

// Piece reports whether the text is one character of a secret, as in a field for one digit.
func (s *Set) Piece(text string) bool {
	if utf8.RuneCountInString(text) != 1 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.plain, func(secret string) bool { return strings.Contains(secret, text) })
}

// Fragment reports whether the text is a part of a secret.
func (s *Set) Fragment(text string) bool {
	text = strings.ToLower(dense(text))
	if text == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.plain, func(secret string) bool { return strings.Contains(strings.ToLower(dense(secret)), text) })
}

func dense(text string) string {
	return strings.Map(func(r rune) rune {
		if symbol(r) == ' ' || invisible(r) {
			return -1
		}
		return r
	}, text)
}
