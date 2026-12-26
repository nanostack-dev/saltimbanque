package steps

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Marshal writes the script as YAML, in one canonical layout. Parse reads back
// the same script. Comments of the original file are not kept. A script that
// Validate refuses, or that takes more than 1 MiB, is an error.
func Marshal(s *Script) ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	for _, f := range scriptFields {
		switch v := f.get(s).(type) {
		case nil:
		case []Overlay:
			fmt.Fprintf(&b, "%s:\n", f.name)
			for i := range v {
				writeOverlay(&b, &v[i])
			}
		default:
			value := blockValue(v)
			if value[0] != '\n' { // a list with a line for each entry
				value = " " + value
			}
			fmt.Fprintf(&b, "%s:%s\n", f.name, value)
		}
	}
	b.WriteString("steps:\n")
	for i := range s.Steps {
		writeStep(&b, &s.Steps[i])
	}
	if b.Len() > maxFileBytes {
		return nil, Problems{{Message: fileTooLarge}}
	}
	return b.Bytes(), nil
}

func writeOverlay(b *bytes.Buffer, o *Overlay) {
	mark := "-"
	for _, f := range overlayFields {
		if v := f.get(o); v != nil {
			fmt.Fprintf(b, "  %s %s: %s\n", mark, f.name, blockValue(v))
			mark = " "
		}
	}
}

func writeStep(b *bytes.Buffer, s *Step) {
	verb := string(s.Verb())
	fmt.Fprintf(b, "  - %s: %s\n", verb, blockValue(keyByName[verb].get(s)))
	for _, f := range stepFields {
		if v := f.get(s); v != nil && f.name != verb {
			fmt.Fprintf(b, "    %s: %s\n", f.name, blockValue(v))
		}
	}
}

// blockValue writes a value that has the rest of the line for itself.
func blockValue(v any) string {
	if s, ok := v.(*Subject); ok {
		if s.Page {
			return "page"
		}
		v = s.Target
	}
	switch v := v.(type) {
	case string:
		return blockText(v)
	case *Text:
		if v.Matches == "" && v.Contains == "" {
			return blockText(v.Is)
		}
	case *Target:
		return blockTarget(v)
	case Frames:
		if len(v) == 1 {
			return blockTarget(&v[0])
		}
	}
	return flowValue(v)
}

func blockTarget(t *Target) string {
	s := t.String()
	if t.isShort() && !plain(s, false) {
		return single(s)
	}
	return s
}

func blockText(s string) string {
	switch {
	case plain(s, false):
		return s
	case lines(s):
		return "|\n      " + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n      ")
	}
	return quote(s)
}

var literal = regexp.MustCompile(`^[!-~][ -~]*[!-~](\n( *[!-~]([ -~]*[!-~])?))+\n$`)

// lines reports whether the text can stand as it is in a block after |.
func lines(s string) bool { return literal.MatchString(s) }

func flowValue(v any) string {
	switch v := v.(type) {
	case string:
		if plain(v, true) {
			return v
		}
		return quote(v)
	case *Text:
		switch {
		case v.Matches != "":
			return "{matches: " + quote(v.Matches) + "}"
		case v.Contains != "":
			return "{contains: " + flowValue(v.Contains) + "}"
		}
		return flowValue(v.Is)
	case *Target:
		if s := v.String(); v.isShort() && !plain(s, true) {
			return single(s)
		}
		return v.String()
	case Frames:
		items := make([]string, len(v))
		for i := range v {
			items[i] = flowValue(&v[i])
		}
		return "[" + strings.Join(items, ", ") + "]"
	case []string:
		items := make([]string, len(v))
		for i := range v {
			items[i] = flowValue(v[i])
		}
		return "[" + strings.Join(items, ", ") + "]"
	case flower:
		return v.flow()
	}
	return fmt.Sprint(v) // int, bool
}

// flower is a value that writes itself in one line.
type flower interface{ flow() string }

func (v Viewport) flow() string { return v.String() }
func (p Position) flow() string { return "{x: " + float(p.X) + ", y: " + float(p.Y) + "}" }

func (a Answer) flow() string {
	switch {
	case a.Text != nil:
		return "{accept: " + flowValue(*a.Text) + "}"
	case a.Accept:
		return "accept"
	}
	return "dismiss"
}

func float(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func flow(t *Target) string { return flowFields(targetFields, t) }

func flowFields[T any](fields []field[T], from *T) string {
	var pairs []string
	for _, f := range fields {
		if v := f.get(from); v != nil {
			pairs = append(pairs, f.name+": "+flowValue(v))
		}
	}
	return "{" + strings.Join(pairs, ", ") + "}"
}

// reserved words are not text in some YAML version.
var reserved = strings.Fields("true false null yes no on off y n")

// plain reports whether YAML reads s back as the same text without quotes.
func plain(s string, inFlow bool) bool {
	if s == "" || slices.Contains(reserved, strings.ToLower(s)) {
		return false
	}
	if first := rune(s[0]); first >= 0x80 || !unicode.IsLetter(first) && first != '/' && first != '_' {
		return false
	}
	if strings.Contains(s, ": ") || strings.Contains(s, " #") || strings.HasSuffix(s, ":") || strings.HasSuffix(s, " ") {
		return false
	}
	if inFlow && strings.ContainsAny(s, `,[]{}:"?`) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) || r == '\\' {
			return false
		}
	}
	return true
}
