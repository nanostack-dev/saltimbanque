package saltimbanque

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Regex is a JavaScript regular expression, because it runs in the page.
type Regex struct{ Source, Flags string }

// RE builds a Regex. It panics on syntax that JavaScript does not know, such as
// \A, \z, (?i) or (?P<name>).
func RE(source string, flags ...string) Regex {
	r := Regex{Source: source, Flags: strings.Join(flags, "")}
	if err := r.validate(); err != nil {
		panic("saltimbanque.RE: " + err.Error())
	}
	return r
}

// validate finds Go syntax that JavaScript refuses, or takes for something else
// without a word: there, \A matches the letter A.
func (r Regex) validate() error {
	fail := func(err error) error { return fmt.Errorf("regular expression %q: %w", r.Source, err) }
	if err := checkFlags(r.Flags); err != nil {
		return fail(err)
	}
	unicode := strings.ContainsAny(r.Flags, "uv")
	groups, inClass := 0, false
	for i := 0; i < len(r.Source); i++ {
		rest := r.Source[i:]
		switch c := r.Source[i]; {
		case c == '\\':
			if err := checkEscape(rest, unicode); err != nil {
				return fail(err)
			}
			i++
		case inClass:
			if strings.HasPrefix(rest, "[:") && strings.Contains(rest, ":]") {
				return fail(errors.New("JavaScript has no classes such as [:alpha:]"))
			}
			inClass = c != ']'
		case c == '[':
			inClass = true
		case c == '(':
			groups++
			if err := checkGroup(rest); err != nil {
				return fail(err)
			}
		case c == ')':
			if groups--; groups < 0 {
				return fail(errors.New("unmatched )"))
			}
		}
	}
	if inClass {
		return fail(errors.New("missing ]"))
	}
	if groups > 0 {
		return fail(errors.New("missing )"))
	}
	return nil
}

func checkFlags(flags string) error {
	for i, f := range flags {
		if !strings.ContainsRune("dgimsuvy", f) {
			return fmt.Errorf("JavaScript has no flag %q", f)
		}
		if strings.ContainsRune(flags[:i], f) {
			return fmt.Errorf("flag %q is given twice", f)
		}
	}
	if strings.Contains(flags, "u") && strings.Contains(flags, "v") {
		return errors.New("the flags u and v exclude each other")
	}
	return nil
}

// checkEscape looks at a source that starts with a backslash.
func checkEscape(s string, unicode bool) error {
	if len(s) == 1 {
		return errors.New(`ends with \`)
	}
	instead := map[byte]string{
		'A': "use ^", 'z': "use $", 'Z': "use $", 'Q': "escape each character", 'E': "escape each character",
		'a': `use \x07`, 'C': "use [^]", 'G': "leave it out",
	}
	if hint, ok := instead[s[1]]; ok {
		return fmt.Errorf(`JavaScript has no \%c: %s`, s[1], hint)
	}
	if strings.HasPrefix(s, `\x{`) {
		return errors.New(`JavaScript has no \x{...}: use \u{...} with the flag u`)
	}
	if s[1] == 'p' || s[1] == 'P' {
		if !unicode {
			return fmt.Errorf(`\%c needs the flag u`, s[1])
		}
		if len(s) < 3 || s[2] != '{' {
			return fmt.Errorf(`\%c needs a name in braces, such as \%c{L}`, s[1], s[1])
		}
	}
	return nil
}

// checkGroup looks at a source that starts with an opening parenthesis.
func checkGroup(s string) error {
	body, special := strings.CutPrefix(s, "(?")
	if !special {
		return nil
	}
	if strings.HasPrefix(body, "P") {
		return errors.New("JavaScript has no (?P...): write (?<name>...)")
	}
	if strings.HasPrefix(body, "<") || strings.HasPrefix(body, "=") || strings.HasPrefix(body, "!") {
		return nil
	}
	flags := body[:len(body)-len(strings.TrimLeft(body, "ims-"))]
	switch {
	case strings.HasPrefix(body[len(flags):], ":"):
		return nil
	case flags != "" && strings.HasPrefix(body[len(flags):], ")"):
		return fmt.Errorf("JavaScript has no (?%s): give the flags to RE", flags)
	}
	return errors.New("JavaScript does not know this group")
}

// literal writes the expression as JavaScript prints it: /source/flags.
func (r Regex) literal() string {
	var b strings.Builder
	b.WriteByte('/')
	if r.Source == "" {
		b.WriteString("(?:)")
	}
	escaped, inClass := false, false
	for _, c := range r.Source {
		name, isBreak := map[rune]string{'\n': "n", '\r': "r", '\u2028': "u2028", '\u2029': "u2029"}[c]
		switch {
		case isBreak && escaped:
			b.WriteString(name)
		case isBreak:
			b.WriteString(`\` + name)
		case c == '/' && !escaped && !inClass:
			b.WriteString(`\/`)
		default:
			b.WriteRune(c)
		}
		if !escaped {
			inClass = c == '[' || inClass && c != ']'
		}
		escaped = c == '\\' && !escaped
	}
	flags := []byte(r.Flags)
	slices.SortFunc(flags, cmp.Compare[byte])
	return b.String() + "/" + string(flags)
}

// selectorBody escapes what the selector tokenizer would take for the end of the
// part: quotes and >>.
func (r Regex) selectorBody() string {
	literal := r.literal()
	if strings.ContainsAny(r.Flags, "uv") {
		// These flags forbid an escape without need, such as \".
		return strings.NewReplacer(`"`, `\x22`, `'`, `\x27`, "`", `\x60`, ">>", `\x3e\x3e`).Replace(literal)
	}
	var b strings.Builder
	escaped := false
	for i := range len(literal) {
		c := literal[i]
		if !escaped && (c == '"' || c == '\'' || c == '`') {
			b.WriteByte('\\')
		}
		escaped = c == '\\' && !escaped
		b.WriteByte(c)
	}
	return strings.ReplaceAll(b.String(), ">>", `\>\>`)
}

// parseSelectorRegex reads back what selectorBody wrote.
func parseSelectorRegex(body string) (Regex, bool) {
	end := strings.LastIndexByte(body, '/')
	if end <= 0 || body[0] != '/' {
		return Regex{}, false
	}
	source := strings.NewReplacer(`\\`, `\\`, `\/`, `/`, `\"`, `"`, `\'`, `'`, "\\`", "`", `\>`, `>`).Replace(body[1:end])
	return Regex{Source: source, Flags: body[end+1:]}, true
}
