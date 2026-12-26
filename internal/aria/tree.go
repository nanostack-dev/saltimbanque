package aria

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Tree is the accessible content of an element as the injected script gives it: elements are
// maps, and the texts among the children of an element are strings.
type Tree []any

// ReadTree reads the JSON of the page.
func ReadTree(data []byte) (tree Tree, err error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber() // 1000000 stays as it is
	return tree, decoder.Decode(&tree)
}

// Visit calls visit for each element, those around another one first.
func (t Tree) Visit(visit func(element map[string]any)) {
	for _, child := range t {
		if element, ok := child.(map[string]any); ok {
			visit(element)
			children, _ := element["children"].([]any)
			Tree(children).Visit(visit)
		}
	}
}

// YAML writes the tree. Adapted from Playwright, packages/isomorphic/ariaSnapshotRenderer.ts.
func (t Tree) YAML() string { return strings.Join(t.render(nil, 0, false), "\n") }

// render adds the lines of the tree. With hide, what a person can have typed is not shown.
func (t Tree) render(lines []string, depth int, hide bool) []string {
	indent := strings.Repeat("  ", depth) + "- "
	for _, child := range t {
		element, ok := child.(map[string]any)
		if !ok || element["role"] == "text" {
			content, _ := child.(string)
			if ok {
				content, _ = element["text"].(string)
			}
			if content != "" {
				lines = append(lines, indent+"text: "+escapeValue(content))
			}
			continue
		}
		var inner []string
		add := func(name string, value any) {
			if s, ok := value.(string); ok {
				inner = append(inner, indent+name+": "+escapeValue(s))
			}
		}
		add("/children", element["mode"])
		add("/url", element["url"])
		add("/baseURI", element["baseURI"])
		add("/placeholder", element["placeholder"])
		for i := range inner {
			inner[i] = "  " + inner[i]
		}
		children, _ := element["children"].([]any)
		if content, ok := element["text"].(string); ok {
			if hide && slices.Contains(fields, fmt.Sprint(element["role"])) {
				content = hidden
			}
			if len(inner) == 0 {
				lines = append(lines, indent+escapeKey(key(element))+": "+escapeValue(content))
				continue
			}
			children = []any{content}
		}
		inner = Tree(children).render(inner, depth+1, hide)
		head := indent + escapeKey(key(element))
		if len(inner) > 0 {
			head += ":"
		}
		lines = append(append(lines, head), inner...)
	}
	return lines
}

// fields are the roles whose text is their value.
var fields = []string{"textbox", "searchbox", "spinbutton", "slider", "combobox"}

const hidden = "(not shown)"

func key(element map[string]any) string {
	var b strings.Builder
	fmt.Fprint(&b, element["role"])
	// A key of YAML has at most 1024 characters.
	switch name := element["name"].(type) {
	case string:
		if name != "" && len([]rune(name)) <= 900 {
			b.WriteString(" " + jsonString(name))
		}
	case exactName:
		b.WriteString(" " + jsonString(string(name)))
	case Pattern:
		b.WriteString(" /" + name.Source + "/")
	}
	for _, name := range []string{"checked", "disabled", "expanded", "active", "invalid", "level", "pressed", "required", "selected"} {
		switch value := element[name].(type) {
		case nil:
		case bool:
			if value {
				b.WriteString(" [" + name + "]")
			} else {
				b.WriteString(" [" + name + "=false]")
			}
		default:
			fmt.Fprintf(&b, " [%s=%v]", name, value)
		}
	}
	if element["ariaHidden"] != nil {
		b.WriteString(" [aria-hidden]")
	}
	if ref := element["ref"]; ref != nil {
		fmt.Fprintf(&b, " [ref=%v]", ref)
		if element["cursor"] == "pointer" {
			b.WriteString(" [cursor=pointer]")
		}
	}
	if box, ok := element["box"].(map[string]any); ok {
		fmt.Fprintf(&b, " [box=%v,%v,%v,%v]", box["x"], box["y"], box["width"], box["height"])
	}
	return b.String()
}

func jsonString(s string) string {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(s) // a string always works
	return strings.TrimSuffix(b.String(), "\n")
}

func escapeKey(s string) string {
	if !needsQuotes(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func escapeValue(s string) string {
	if !needsQuotes(s) {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	short := map[rune]string{'\\': `\\`, '"': `\"`, '\b': `\b`, '\f': `\f`, '\n': `\n`, '\r': `\r`, '\t': `\t`}
	for _, r := range s {
		switch escaped, ok := short[r]; {
		case ok:
			b.WriteString(escaped)
		case isControl(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func isControl(r rune) bool { return r < 0x20 || r >= 0x7f && r <= 0x9f }

var (
	ambiguous = regexp.MustCompile(`^[-&*\],?!>|@"'#%\[]|[\n\r{}` + "`" + `]|:$`)
	special   = regexp.MustCompile(`(?i)^([-+]?\.(inf|nan)|\+?infinity|\+?(\d+\.?\d*|\.\d+)(e[-+]?\d+)?|0x[0-9a-f]+|0o[0-7]+|0b[01]+|y|n|yes|no|true|false|on|off|null|~)$`)
)

func needsQuotes(s string) bool {
	if s == "" || ambiguous.MatchString(s) || special.MatchString(s) {
		return true
	}
	runes := []rune(s)
	if isSpace(runes[0]) || isSpace(runes[len(runes)-1]) {
		return true
	}
	for i, r := range runes {
		if isControl(r) && r != '\t' || r == ':' && isSpace(runes[i+1]) || r == '#' && i > 0 && isSpace(runes[i-1]) {
			return true
		}
	}
	return false
}

// Difference compares the lines of the template with those of the page: "-" is for those
// that only the template has, "+" for those that only the page has. hide covers secrets.
func (t *Template) Difference(tree Tree, hide func(string) string) string {
	const maxLines, maxShown, maxWidth = 1000, 60, 200
	wanted, real := t.elements.render(nil, 0, false), tree.render(nil, 0, false)
	shownWanted, shown := t.elements.render(nil, 0, true), tree.render(nil, 0, true)
	wanted, real = wanted[:min(len(wanted), maxLines)], real[:min(len(real), maxLines)]
	// common[i][j] is the number of lines that wanted[i:] and real[j:] have in common.
	common := make([][]int, len(wanted)+1)
	for i := range common {
		common[i] = make([]int, len(real)+1)
	}
	for i := len(wanted) - 1; i >= 0; i-- {
		for j := len(real) - 1; j >= 0; j-- {
			if sameLine(wanted[i], real[j]) {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	var out []string
	for i, j := 0, 0; i < len(wanted) || j < len(real); {
		switch {
		case i < len(wanted) && j < len(real) && sameLine(wanted[i], real[j]):
			out = append(out, "  "+shown[j])
			i, j = i+1, j+1
		case j == len(real) || i < len(wanted) && common[i+1][j] >= common[i][j+1]:
			out = append(out, "- "+shownWanted[i])
			i++
		default:
			out = append(out, "+ "+shown[j])
			j++
		}
	}
	more := len(out) - maxShown
	if more > 0 {
		out = out[:maxShown]
	}
	for i, line := range out {
		out[i] = hide(line)
		// YAML writes a quote twice, and then hide does not know the secret.
		if single := strings.ReplaceAll(line, "''", "'"); single != line && hide(single) != single {
			out[i] = hide(single)
		}
		if runes := []rune(out[i]); len(runes) > maxWidth {
			out[i] = string(runes[:maxWidth]) + "..."
		}
	}
	if more > 0 {
		out = append(out, fmt.Sprintf("... and %d more lines", more))
	}
	return strings.Join(out, "\n")
}

// sameLine compares without the depth, because a template can start anywhere. A line of the
// template can leave out attributes and what is inside. The quotes of a line depend on them.
func sameLine(wanted, got string) bool {
	plain := func(line string) string { return strings.ReplaceAll(strings.TrimSpace(line), "'", "") }
	wanted, got = plain(wanted), plain(got)
	if wanted == got {
		return true
	}
	rest, ok := strings.CutPrefix(got, strings.TrimSuffix(wanted, ":"))
	return ok && (strings.HasPrefix(rest, " [") || rest == ":")
}
