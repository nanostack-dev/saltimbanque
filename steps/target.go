package steps

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// roles are the ARIA roles an element can have.
// Adapted from Playwright, packages/injected/src/roleUtils.ts.
var roles = strings.Fields(`alert alertdialog application article banner blockquote button caption cell
	checkbox code columnheader combobox complementary contentinfo definition deletion dialog directory
	document emphasis feed figure form generic grid gridcell group heading img insertion link list listbox
	listitem log main mark marquee math meter menu menubar menuitem menuitemcheckbox menuitemradio navigation
	none note option paragraph presentation progressbar radio radiogroup region row rowgroup rowheader
	scrollbar search searchbox separator slider spinbutton status strong subscript superscript switch tab
	table tablist tabpanel term textbox time timer toolbar tooltip tree treegrid treeitem`)

var (
	shortForm = regexp.MustCompile(`(?s)^([\w-]+)\s+(".*)$`)
	oneWord   = regexp.MustCompile(`^[A-Za-z]+$`)
	inQuotes  = regexp.MustCompile(`^["“„«][\s\x{A0}]*(.+?)[\s\x{A0}]*["”“»]$`) // also those of text editors
	afterName = regexp.MustCompile(`^("(?:[^"\\]|\\.)*")(\s*\[.*|\s+\w.*)$`)
	selector  = regexp.MustCompile(`^(css|xpath|text)=(.+)$`)
	looksCSS  = regexp.MustCompile(`^[#.\[][A-Za-z_-]|^[a-z0-9]+[#.\[][A-Za-z_-]|^\S+\s*>\s*\S+`)
)

// ParseTarget reads the short form of a target: a role alone, or a role and an
// exact accessible name, such as button "Sign in".
func ParseTarget(s string) (*Target, error) {
	if strings.TrimSpace(s) == "" {
		return nil, errors.New(`the target is empty: write button "Sign in" or {text: "Sign in"}`)
	}
	if slices.Contains(roles, s) {
		return &Target{Role: s}, nil
	}
	m := shortForm.FindStringSubmatch(s)
	if m == nil {
		return nil, plainTextError(s)
	}
	role, quoted := m[1], m[2]
	if !slices.Contains(roles, role) {
		return nil, unknownRole(role, quoted)
	}
	if a := afterName.FindStringSubmatch(quoted); a != nil && strings.Count(a[2], `"`)%2 == 0 {
		rest := strings.TrimSpace(a[2])
		if rest[0] != '[' {
			return nil, fmt.Errorf("remove %s: write %s %s here, and each option on its own line below", rest, role, a[1])
		}
		return nil, fmt.Errorf("remove %s: a target is a role and a name, %s %s", rest, role, a[1])
	}
	var name string
	if err := json.Unmarshal([]byte(quoted), &name); err != nil {
		if strings.Count(quoted, `"`) == 1 {
			return nil, fmt.Errorf(`the name has no closing quote: put the whole value in single quotes: '%s "..."'`, role)
		}
		return nil, fmt.Errorf(`cannot read the name %s: write %s "name", with \" for a quote inside the name`, quoted, role)
	}
	if name == "" {
		return nil, fmt.Errorf("the name is empty: write %s alone to match any name", role)
	}
	return &Target{Role: role, Name: Is(name)}, nil
}

func unknownRole(role, quoted string) error {
	key := closest(role, finders)
	if advice := translate(role, finders, targetWords); key == "" && strings.HasPrefix(advice, ", did you mean ") {
		key = strings.TrimSuffix(strings.TrimPrefix(advice, ", did you mean "), "?")
	}
	if slices.Contains(finders, key) && !strings.EqualFold(key, "role") && translate(role, roles, roleWords) == "" {
		return fmt.Errorf("%s is not a role: write {%s: %s}", quote(role), key, quoted)
	}
	err := unknownError("role", role, roles, roleWords)
	if err.Error() == "unknown role "+quote(role) {
		return fmt.Errorf("%w: write a role such as button, link, textbox or heading, or {text: %s}", err, quoted)
	}
	return err
}

func plainTextError(s string) error {
	word, rest, _ := strings.Cut(s, " ")
	rest = strings.TrimSpace(rest)
	if m := selector.FindStringSubmatch(s); m != nil && m[1] != "xpath" {
		return fmt.Errorf("%s is not a target: write {%s: %s}", quote(s), m[1], quote(m[2]))
	}
	s, rest = inQuotes.ReplaceAllString(s, "$1"), inQuotes.ReplaceAllString(rest, "$1")
	switch {
	case strings.HasPrefix(s, "//") || strings.HasPrefix(s, "xpath="):
		return errors.New(noXPath)
	case looksCSS.MatchString(s):
		return fmt.Errorf("%s is not a target: for a CSS selector write {css: %s}", quote(s), quote(s))
	case slices.Contains(roles, word) && len(rest) > 1 && rest[0] == '\'' && rest[len(rest)-1] == '\'':
		return fmt.Errorf("put the name in double quotes: %s %s", word, quote(rest[1:len(rest)-1]))
	case slices.Contains(roles, word) && strings.HasPrefix(rest, "/"):
		return fmt.Errorf(`for a pattern write {role: %s, name: {matches: "..."}}`, word)
	case slices.Contains(roles, word) && rest != "" && rest[0] != '[':
		return fmt.Errorf("put the name in double quotes: %s %s", word, quote(rest))
	case oneWord.MatchString(s) && slices.Contains(roles, strings.ToLower(s)):
		return fmt.Errorf("roles are in lower case: write %s, or {text: %s} for the text", strings.ToLower(s), quote(s))
	}
	return fmt.Errorf("%s is plain text, not a target: write button %s or {text: %s}", quote(s), quote(s), quote(s))
}

// String writes the target as in YAML: the short form when it says everything,
// else {label: Password}.
func (t *Target) String() string {
	if t.isShort() {
		if t.Name == nil {
			return t.Role
		}
		return t.Role + " " + quote(t.Name.Is)
	}
	return flow(t)
}

func (t *Target) isShort() bool {
	plainName := t.Name == nil || (t.Name.Is != "" && t.Name.Matches == "" && t.Name.Contains == "")
	return t.Role != "" && plainName && *t == Target{Role: t.Role, Name: t.Name}
}

// quote writes a string that both JSON and YAML read back unchanged.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r <= 0xFFFF && (unicode.IsControl(r) || r == 0x2028 || r == 0x2029 || r == 0xFEFF || r >= 0xFFFE):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
