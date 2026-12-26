package saltimbanque

import (
	"context"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nanostack-dev/saltimbanque/internal/injected"
	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

// A selector is a chain of parts, "engine=body >> engine=body", in the language
// of Playwright's injected script. The functions here build the same strings as
// Playwright 1.66.1, and turn them back into Go code for people.

const enterFrame = "internal:control=enter-frame"

// jsonString quotes like JSON.stringify, which escapes less than encoding/json.
func jsonString(s string) string {
	short := map[rune]string{'"': `\"`, '\\': `\\`, '\b': `\b`, '\f': `\f`, '\n': `\n`, '\r': `\r`, '\t': `\t`}
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range s {
		switch esc, ok := short[c]; {
		case ok:
			b.WriteString(esc)
		case c < 0x20:
			fmt.Fprintf(&b, `\u%04x`, c)
		default:
			b.WriteRune(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// exactness is the suffix of a quoted string: s compares the whole text with
// case, i looks for a part and ignores case.
func exactness(exact bool) string {
	if exact {
		return "s"
	}
	return "i"
}

// textBody writes the body of internal:text, label, has-text and has-not-text.
func textBody(v any, exact bool) string {
	if r, ok := v.(Regex); ok {
		return r.selectorBody()
	}
	return jsonString(v.(string)) + exactness(exact)
}

// attrBody writes the value inside [name=value].
func attrBody(v any, exact bool) string {
	if r, ok := v.(Regex); ok {
		return r.selectorBody()
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v.(string)) + `"` + exactness(exact)
}

func attrPart(name string, v any, exact bool) string {
	return "internal:attr=[" + name + "=" + attrBody(v, exact) + "]"
}

func testIDPart(attribute string, v any) string {
	if strings.Contains(attribute, ",") {
		attribute = jsonString(attribute)
	}
	return "internal:testid=[" + attribute + "=" + attrBody(v, true) + "]"
}

// rolePart writes the attributes in the order Playwright does.
func rolePart(role string, c *locatorConfig) string {
	var b strings.Builder
	b.WriteString("internal:role=" + role)
	flag := func(name string, v *bool) {
		if v != nil {
			fmt.Fprintf(&b, "[%s=%t]", name, *v)
		}
	}
	flag("checked", c.checked)
	flag("disabled", c.disabled)
	flag("selected", c.selected)
	flag("expanded", c.expanded)
	flag("include-hidden", c.includeHidden)
	if c.level != 0 {
		fmt.Fprintf(&b, "[level=%d]", c.level)
	}
	if c.name != nil {
		b.WriteString("[name=" + attrBody(c.name, c.exact) + "]")
	}
	if c.description != nil {
		b.WriteString("[description=" + attrBody(c.description, c.exact) + "]")
	}
	flag("pressed", c.pressed)
	return b.String()
}

// splitSelector cuts a selector at every >> outside quotes. Adapted from
// Playwright's parseSelectorString.
func splitSelector(selector string) []string {
	var parts []string
	start, quote := 0, byte(0)
	for i := 0; i < len(selector); i++ {
		switch c := selector[i]; {
		case c == '\\':
			i++
		case c == quote:
			quote = 0
		case quote != 0:
		case c == '"' || c == '\'' || c == '`':
			// In text=it's the quote belongs to the text.
			if !legacyText.MatchString(selector[start:i]) {
				quote = c
			}
		case strings.HasPrefix(selector[i:], ">>"):
			parts = append(parts, strings.TrimSpace(selector[start:i]))
			i++
			start = i + 1
		}
	}
	return append(parts, strings.TrimSpace(selector[start:]))
}

var (
	legacyText = regexp.MustCompile(`^\s*text\s*=.+$`)
	enginePart = regexp.MustCompile(`^([a-zA-Z_0-9\-+:*]+)\s*=`)
	engineName = regexp.MustCompile(`^[a-zA-Z_0-9-]+$`)
)

// describeSelector writes a selector as the calls that build it, for errors:
// getByRole("button", Name("Save")).first().
func describeSelector(selector string) string {
	parts := splitSelector(selector)
	var calls []string
	for i := 0; i < len(parts); i++ {
		entersFrame := i+1 < len(parts) && parts[i+1] == enterFrame
		call := describePart(parts[i])
		switch {
		case entersFrame && strings.HasPrefix(call, "locator("):
			call = "frameLocator(" + strings.TrimPrefix(call, "locator(")
			i++
		case entersFrame:
			call += ".contentFrame()"
			i++
		}
		calls = append(calls, call)
	}
	return strings.Join(calls, ".")
}

func describePart(part string) string {
	raw := "locator(" + strconv.Quote(part) + ")"
	engine := enginePart.FindStringSubmatch(part)
	if engine == nil {
		return raw
	}
	body := part[len(engine[0]):]
	nested := func(format string) string {
		inner, ok := readQuoted(body)
		if !ok {
			return raw
		}
		return fmt.Sprintf(format, describeSelector(inner))
	}
	text := func(format string) string {
		args, ok := describeText(body)
		if !ok {
			return raw
		}
		return fmt.Sprintf(format, args)
	}
	switch engine[1] {
	case "internal:role":
		if call, ok := describeRole(body); ok {
			return call
		}
	case "internal:text":
		return text("getByText(%s)")
	case "internal:label":
		return text("getByLabel(%s)")
	case "internal:has-text":
		return text("filter(HasText(%s))")
	case "internal:has-not-text":
		return text("filter(HasNotText(%s))")
	case "internal:attr", "internal:testid":
		if call, ok := describeAttribute(engine[1], body); ok {
			return call
		}
	case "internal:has":
		return nested("filter(Has(%s))")
	case "internal:has-not":
		return nested("filter(HasNot(%s))")
	case "internal:and":
		return nested("and(%s)")
	case "internal:or":
		return nested("or(%s)")
	case "internal:chain":
		return nested("locator(%s)")
	case "aria-ref":
		return "getByRef(" + strconv.Quote(body) + ")"
	case "visible":
		return "filter(Visible(" + body + "))"
	case "nth":
		return describeNth(body)
	case chooserEngine:
		return "fileChooserInput()"
	case "internal:owner":
		if owner := ownerPart.FindStringSubmatch(part); owner != nil {
			name, _ := hex.DecodeString(owner[2]) // we wrote it
			return "frame(" + strconv.Quote(string(name)) + ").owner()"
		}
	}
	return raw
}

func describeNth(index string) string {
	switch index {
	case "0":
		return "first()"
	case "-1":
		return "last()"
	}
	return "nth(" + index + ")"
}

// describeText turns "Save"s into "Save", Exact() and /a/i into RE("a", "i").
func describeText(body string) (string, bool) {
	if strings.HasPrefix(body, "/") {
		return describeRegex(body)
	}
	if len(body) < 3 {
		return "", false
	}
	value, ok := readQuoted(body[:len(body)-1])
	if !ok {
		return "", false
	}
	if strings.HasPrefix(body, `"`) && body[len(body)-1] == 's' {
		return strconv.Quote(value) + ", Exact()", true
	}
	return strconv.Quote(value), true
}

func describeRegex(body string) (string, bool) {
	r, ok := parseSelectorRegex(body)
	if !ok {
		return "", false
	}
	if r.Flags == "" {
		return "RE(" + strconv.Quote(r.Source) + ")", true
	}
	return "RE(" + strconv.Quote(r.Source) + ", " + strconv.Quote(r.Flags) + ")", true
}

func describeRole(body string) (string, bool) {
	role, rest, _ := strings.Cut(body, "[")
	args := []string{strconv.Quote(role)}
	exact := false
	for rest != "" {
		name, value, after, ok := readAttribute(rest)
		if !ok {
			return "", false
		}
		rest = strings.TrimPrefix(after, "[")
		switch name {
		case "name", "description":
			text, ok := describeText(value)
			if !ok {
				return "", false
			}
			text, isExact := strings.CutSuffix(text, ", Exact()")
			exact = exact || isExact
			args = append(args, title(name)+"("+text+")")
		case "include-hidden":
			args = append(args, "IncludeHidden()")
		default:
			args = append(args, title(name)+"("+value+")")
		}
	}
	if exact {
		args = append(args, "Exact()")
	}
	return "getByRole(" + strings.Join(args, ", ") + ")", true
}

func describeAttribute(engine, body string) (string, bool) {
	name, value, _, ok := readAttribute(strings.TrimPrefix(body, "["))
	if !ok {
		return "", false
	}
	text, ok := describeText(value)
	if !ok {
		return "", false
	}
	if engine == "internal:testid" {
		return "getByTestID(" + strings.TrimSuffix(text, ", Exact()") + ")", true
	}
	call, ok := map[string]string{"placeholder": "getByPlaceholder", "alt": "getByAltText", "title": "getByTitle"}[name]
	return call + "(" + text + ")", ok
}

// readAttribute reads name=value] and returns what follows.
func readAttribute(s string) (name, value, rest string, ok bool) {
	// The first = after the name: a name that holds one is quoted.
	from := 0
	if strings.HasPrefix(s, `"`) {
		from = strings.Index(s[1:], `"`) + 2
	}
	eq := strings.IndexByte(s[from:], '=')
	if eq < 0 {
		return "", "", "", false
	}
	name, value = s[:from+eq], s[from+eq+1:]
	quote, inClass := byte(0), false
	if value != "" && (value[0] == '"' || value[0] == '/') {
		quote = value[0]
	}
	open := quote != 0
	for i := 0; i < len(value); i++ {
		switch c := value[i]; {
		case c == '\\':
			i++
		case i == 0 && open:
		case open && quote == '/' && c == '[':
			inClass = true
		case inClass:
			inClass = c != ']'
		case open && c == quote:
			open = false
		case !open && c == ']':
			return name, value[:i], value[i+1:], true
		}
	}
	return "", "", "", false
}

// readQuoted reads a JSON string, or an attribute value, which may hold raw line
// breaks.
func readQuoted(s string) (string, bool) {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return "", false
	}
	s = s[1 : len(s)-1]
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		if s[i] == 'u' && i+4 < len(s) {
			if code, err := strconv.ParseUint(s[i+1:i+5], 16, 16); err == nil {
				b.WriteRune(rune(code))
				i += 4
				continue
			}
		}
		if at := strings.IndexByte("bfnrt", s[i]); at >= 0 {
			b.WriteByte("\b\f\n\r\t"[at])
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String(), utf8.ValidString(b.String())
}

func title(name string) string { return strings.ToUpper(name[:1]) + name[1:] }

// describeMatches writes the candidates or near matches of the page for
// Error.Matches: getByRole("link", Name("Save")) (its role is link).
func describeMatches(matches []injected.Match, secrets *redact.Set) []string {
	var lines []string
	for _, m := range matches {
		line := shorten(hideParts(describeSelector(m.Selector), m.Around, secrets)) // the page can make an id as long as it likes
		if m.Note != "" {
			line += " (" + m.Note + ")"
		}
		lines = append(lines, line)
	}
	return lines
}

var quotedText = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// hideParts covers the texts of a locator that are parts of a secret, which the page has split
// over several elements. around is what a person reads there.
func hideParts(locator, around string, secrets *redact.Set) string {
	ctx, cancel := context.WithTimeout(context.Background(), redactLimit)
	defer cancel()
	split, err := secrets.Across(ctx, []string{around})
	if err == nil && !split[0] {
		return locator
	}
	return quotedText.ReplaceAllStringFunc(locator, func(quoted string) string {
		if text, err := strconv.Unquote(quoted); err != nil || secrets.Fragment(text) {
			return `"` + redact.Mark + `"`
		}
		return quoted
	})
}
