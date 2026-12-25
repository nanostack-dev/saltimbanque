package redact

import (
	"context"
	"html"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// pattern is a secret for the search of Knuth, Morris and Pratt.
type pattern struct {
	symbols []rune
	// shorter[i] is how many symbols still match when symbol i does not follow the
	// first i.
	shorter []int32
	base64  bool
}

func newPattern(text string, base64 bool) *pattern {
	p := &pattern{base64: base64}
	for _, r := range text {
		s := symbol(r)
		if invisible(r) || s == ' ' && len(p.symbols) > 0 && p.symbols[len(p.symbols)-1] == ' ' {
			continue
		}
		p.symbols = append(p.symbols, s)
	}
	if len(p.symbols) == 0 {
		return p
	}
	p.shorter = make([]int32, len(p.symbols)+1)
	p.shorter[0] = -1
	k := int32(0)
	for i := 1; i < len(p.symbols); i++ {
		p.shorter[i] = k
		if p.symbols[i] == p.symbols[k] {
			p.shorter[i] = p.shorter[k]
		}
		for k >= 0 && p.symbols[i] != p.symbols[k] {
			k = p.shorter[k]
		}
		k++
	}
	p.shorter[len(p.symbols)] = k
	return p
}

// next returns how many symbols match when s follows the first state symbols.
func (p *pattern) next(state int32, s rune) int32 {
	for state >= 0 && (int(state) == len(p.symbols) || p.symbols[state] != s) {
		state = p.shorter[state]
	}
	return state + 1
}

// skips reports whether a match can go on after a character that is not a symbol of
// it: more white space, or the backslash that JSON and patterns put before a character.
func (p *pattern) skips(state int32, r, s rune) bool {
	return r == '\\' || s == ' ' && p.symbols[state-1] == ' ' || invisible(r)
}

func (p *pattern) symbol(r rune) rune {
	if p.base64 {
		switch r { // the alphabet for addresses
		case '-':
			return '+'
		case '_':
			return '/'
		}
	}
	return symbol(r)
}

// escape is a place where several bytes stand for one character.
type escape struct {
	end  int
	size uint8
	r    rune
}

const longestEscape = 12

// escapes finds every place that a URL, HTML or JSON may have encoded. The bytes can
// also mean themselves: the search tries both.
func escapes(s string) []escape {
	var out []escape
	add := func(end, size int, r rune) { out = append(out, escape{end, uint8(size), r}) }
	for i := range len(s) {
		end := i + 1
		switch c := s[i]; c {
		case '+':
			add(end, 1, ' ')
		case 'n', 'r', 't':
			if i > 0 && s[i-1] == '\\' {
				add(end, 2, ' ')
			}
		case ';':
			from := max(0, end-longestEscape)
			if at := strings.LastIndexByte(s[from:i], '&'); at >= 0 {
				entity := s[from+at : end]
				if text := []rune(html.UnescapeString(entity)); len(text) == 1 {
					add(end, len(entity), text[0])
				}
			}
		}
		if r, size := percent(s[:end]); size > 0 {
			add(end, size, r)
		}
		if r, size := unicodeEscape(s[:end]); size > 0 {
			add(end, size, r)
		}
	}
	return out
}

func hex(s string) (n rune, ok bool) {
	for _, c := range []byte(s) {
		digit := strings.IndexByte("0123456789abcdef", c|0x20)
		if digit < 0 {
			return 0, false
		}
		n = n<<4 | rune(digit)
	}
	return n, true
}

// percent decodes the character of a URL at the end of s. A byte that is not UTF-8
// counts as Latin-1.
func percent(s string) (r rune, size int) {
	var raw [utf8.UTFMax]byte
	for n := 1; n <= len(raw); n++ {
		at := len(s) - 3*n
		if at < 0 || s[at] != '%' {
			break
		}
		b, ok := hex(s[at+1 : at+3])
		if !ok {
			break
		}
		if n == 1 {
			r, size = b, 3
		}
		raw[len(raw)-n] = byte(b)
		if utf8.RuneStart(byte(b)) {
			if whole, width := utf8.DecodeRune(raw[len(raw)-n:]); width == n && whole != utf8.RuneError {
				return whole, 3 * n
			}
			break
		}
	}
	return r, size
}

// unicodeEscape decodes the \u0026 of JSON at the end of s.
func unicodeEscape(s string) (r rune, size int) {
	unit := func(end int) (rune, bool) {
		if end < 6 || s[end-6] != '\\' || s[end-5] != 'u' {
			return 0, false
		}
		return hex(s[end-4 : end])
	}
	r, ok := unit(len(s))
	if !ok {
		return 0, 0
	}
	if first, ok := unit(len(s) - 6); ok && utf16.IsSurrogate(r) {
		if whole := utf16.DecodeRune(first, r); whole != utf8.RuneError {
			return whole, 12
		}
	}
	return r, 6
}

// scan looks for one pattern after the other in a text.
type scan struct {
	text    string
	cut     bool
	escapes []escape
	hidden  []bool
	// The longest matches for each place between two bytes, the longest first. One is
	// not enough: in a secret with &amp; in it, the same bytes can go on in several ways.
	matches [][ways]match
}

const (
	ways        = 3
	checkEvery  = 1 << 16
	longestPart = 64 // so many symbols are the secret itself, wherever they stand
)

// match is the start of the pattern that ends at a place, in one number: how many
// symbols it has, whether the last character is one of them, which match of the place
// before that character it continues, and the size of that character.
type match uint32

func newMatch(state int32, counts bool, from, size int) match {
	m := match(state)<<7 | match(from)<<4 | match(size)
	if counts {
		m |= 1 << 6
	}
	return m
}

func (m match) state() int32 { return int32(m >> 7) }
func (m match) counts() bool { return m>>6&1 == 1 }
func (m match) from() int    { return int(m >> 4 & 3) }
func (m match) size() int    { return int(m & 15) }

func (c *scan) run(ctx context.Context, p *pattern) error {
	next := 0
	for i, r := range c.text {
		if i%checkEvery < utf8.UTFMax && ctx.Err() != nil {
			return ctx.Err()
		}
		size := 1
		if r >= utf8.RuneSelf {
			_, size = utf8.DecodeRuneInString(c.text[i:])
			clear(c.matches[i+1 : i+size])
		}
		end := i + size
		c.matches[end] = [ways]match{}
		c.reach(p, end, size, r)
		for ; next < len(c.escapes) && c.escapes[next].end == end; next++ {
			c.reach(p, end, int(c.escapes[next].size), c.escapes[next].r)
		}
	}
	return c.hide(ctx, p)
}

// reach extends the matches before a character.
func (c *scan) reach(p *pattern, end, size int, r rune) {
	s := p.symbol(r)
	before := &c.matches[end-size]
	if before[0].state() == 0 { // nearly always
		if s == p.symbols[0] {
			c.keep(end, newMatch(1, true, 0, size))
		}
		return
	}
	for from, m := range slices.Backward(before[:]) {
		state := m.state()
		if state == 0 {
			continue
		}
		c.keep(end, newMatch(p.next(state, s), true, from, size))
		if int(state) == len(p.symbols) {
			state = p.shorter[state] // the next secret may have begun
		}
		if state > 0 && p.skips(state, r, s) {
			c.keep(end, newMatch(state, false, from, size))
		}
	}
}

// keep holds on to the longest matches of a place. Of two ways to the same length, the
// last one stays: most often it has more bytes.
func (c *scan) keep(end int, m match) {
	best := &c.matches[end]
	for i := range best {
		if m.state() == best[i].state() {
			best[i] = m
			return
		}
		if m.state() > best[i].state() {
			m, best[i] = best[i], m
		}
	}
}

// hide walks back from each match, so that long matches that overlap cost nothing more.
func (c *scan) hide(ctx context.Context, p *pattern) error {
	// How many symbols before a place to hide, for the last places.
	var needs [16][ways]int32
	for end := len(c.text); end > 0; end-- {
		if end%checkEvery == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		for i, m := range c.matches[end] {
			if m.state() == 0 {
				break
			}
			need := needs[end%16][i]
			needs[end%16][i] = 0
			if c.isMatch(p, end, m) {
				need = m.state()
				c.hideEdge(p, end)
			}
			if need == 0 {
				continue
			}
			start := end - m.size()
			for at := start; at < end; at++ {
				c.hidden[at] = true
			}
			if m.counts() {
				need--
			}
			if need == 0 {
				c.hideEdge(p, start-1)
				continue
			}
			needs[start%16][m.from()] = max(needs[start%16][m.from()], need)
		}
	}
	return nil
}

// hideEdge hides a character next to a match in base64: it has some bits of the secret.
func (c *scan) hideEdge(p *pattern, i int) {
	if !p.base64 || i < 0 || i >= len(c.text) {
		return
	}
	if b := c.text[i]; isAlphanumeric(b) || strings.IndexByte("+/-_", b) >= 0 {
		c.hidden[i] = true
	}
}

func isAlphanumeric(b byte) bool {
	return b >= '0' && b <= '9' || b|0x20 >= 'a' && b|0x20 <= 'z'
}

// isMatch reports whether the symbols that end here are the secret, or the start of one
// that was cut off.
func (c *scan) isMatch(p *pattern, end int, m match) bool {
	state := m.state()
	// One character of base64 says nothing, and would hide the end of many texts.
	if c.cut && (state > 1 || !p.base64) && end > len(c.text)-longestEscape && onlyEscape(c.text[end:]) == "" {
		return true
	}
	if !m.counts() {
		return false // the match ended earlier
	}
	size := int32(len(p.symbols))
	if state == size || state >= longestPart {
		return true
	}
	if state < 4 {
		return false
	}
	rest := onlyEscape(c.text[end:])
	if strings.HasPrefix(rest, "…") || strings.HasPrefix(rest, "...") {
		return true
	}
	// Words of a page end in front of a quote too, so ask for more.
	enough := state >= 8 || 2*state >= size
	return enough && (rest == "" || strings.IndexByte("\"'`", rest[0]) >= 0 || strings.HasPrefix(c.text[end:], "&quot;"))
}

// onlyEscape drops the first part of an escape that the cut left over.
func onlyEscape(rest string) string {
	if rest == "" || strings.IndexByte(`%&\`, rest[0]) < 0 {
		return rest
	}
	n := 1
	for n < min(len(rest), longestEscape) && (isAlphanumeric(rest[n]) || strings.IndexByte(`%&#\`, rest[n]) >= 0) {
		n++
	}
	return rest[n:]
}
