package redact

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

// Expression returns a regular expression that finds the secrets in a page. JavaScript
// reads it, and package regexp too. It knows the forms that Set knows, but no names of
// HTML other than nbsp and the five of XML, and no letter from a to z or digit that is
// written as a number.
//
// The text must have no white space, no invisible characters and no upper case, and the
// caller makes the expression lower case in the same way.
func Expression(secrets []string) string {
	root := &tree{}
	for _, secret := range secrets {
		plain, encoded := parts(secret)
		for _, text := range plain {
			root.add(text, false)
		}
		for _, text := range encoded {
			root.add(text, true)
		}
	}
	var b strings.Builder
	root.write(&b)
	return b.String()
}

// tree joins what the secrets have in common at their start. Without it a browser tries
// each of them at each place of a text. A longer secret wins over its own start.
type tree struct {
	next map[string]*tree // by the expression for one character
	ends bool             // a secret ends here
}

func (t *tree) add(text string, base64 bool) {
	at, spaces := t, 0
	step := func(expression string) {
		if at.next == nil {
			at.next = map[string]*tree{}
		}
		if at.next[expression] == nil {
			at.next[expression] = &tree{}
		}
		at = at.next[expression]
	}
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Cf, r):
			continue
		case symbol(r) == ' ':
			spaces++
			continue
		}
		if spaces > 0 {
			step(fmt.Sprintf("%s{0,%d}", writtenSpace, 2*spaces)) // a form sends \n as \r\n
			spaces = 0
		}
		if at != t && !isLetterOrDigit(r) {
			step(`\\{0,3}`) // JSON and patterns put it before a character
		}
		step(written(r, base64))
	}
	at.ends = at != t
}

func (t *tree) write(b *strings.Builder) {
	if len(t.next) == 0 {
		return
	}
	group := t.ends || len(t.next) > 1
	if group {
		b.WriteString("(?:")
	}
	// Letters first and white space last, which can be empty: "abcdef" before "ab c".
	steps := slices.Sorted(maps.Keys(t.next))
	slices.Reverse(steps)
	for i, step := range steps {
		if i > 0 {
			b.WriteByte('|')
		}
		b.WriteString(step)
		t.next[step].write(b)
	}
	if group {
		b.WriteByte(')')
	}
	if t.ends {
		b.WriteByte('?')
	}
}

// writtenSpace is what is left of white space when a URL, HTML or JSON has encoded it.
const writtenSpace = `(?:\+|%(?:20|09|0a|0d|a0|c2%a0)|\\(?:[nrt]|u00(?:20|09|0a|0d|a0))?|&nbsp;|` +
	`&#(?:0*(?:32|9|10|13|160)|x0*(?:20|9|a|d|a0));)`

func isLetterOrDigit(r rune) bool { return r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r)) }

var names = map[rune]string{'&': "amp", '<': "lt", '>': "gt", '"': "quot", '\'': "apos"}

// written returns an expression for all ways to write a character.
func written(r rune, base64 bool) string {
	if isLetterOrDigit(r) {
		return string(r)
	}
	var ways []string
	if name := names[r]; name != "" {
		ways = append(ways, "&"+name+";")
	}
	// The other case of a letter has other numbers.
	for one, first := r, true; first || one != r; one, first = unicode.SimpleFold(one), false {
		bytes, units := "", ""
		for _, b := range []byte(string(one)) {
			bytes += fmt.Sprintf("%%%02x", b)
		}
		for _, unit := range utf16.Encode([]rune{one}) {
			units += fmt.Sprintf(`\\u%04x`, unit)
		}
		ways = append(ways, bytes, units, fmt.Sprintf("&#0*%d;", one), fmt.Sprintf("&#x0*%x;", one))
		if one >= 0x80 && one < 0x100 {
			ways = append(ways, fmt.Sprintf("%%%02x", one)) // Latin-1
		}
		ways = append(ways, regexp.QuoteMeta(string(one)))
	}
	if base64 { // the alphabet for addresses
		ways = append(ways, map[rune]string{'+': "-", '/': "_"}[r])
	}
	return "(?:" + strings.Join(ways, "|") + ")"
}
