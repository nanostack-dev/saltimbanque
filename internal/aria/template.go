package aria

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Node is a part of a template, in the form that Playwright's injected script compares with
// the page.
type Node map[string]any

// Pattern is a regular expression as the name of an element.
type Pattern struct {
	Source string `json:"pattern"`
}

// text holds both forms, because /a+/ can be a pattern or the text itself.
type text struct {
	Raw        string `json:"raw"`
	Normalized string `json:"normalized"`
}

// Template is what the accessible content of an element has to be.
type Template struct {
	Root Node
	// Patterns are the regular expressions in it, except those of addresses.
	Patterns []string
	elements Tree // the same for people
}

// Parse reads a template. Adapted from Playwright, packages/isomorphic/ariaSnapshot.ts. It
// also refuses what could never match and what would match anything, because then a check, or
// the opposite of it, would hold whatever the page shows.
func Parse(source string) (*Template, error) {
	lines := outdent(source)
	if len(lines) == 0 {
		return nil, errors.New("the template is empty")
	}
	t := &Template{}
	var document yaml.Node
	decoder := yaml.NewDecoder(strings.NewReader(strings.Join(lines, "\n")))
	if err := decoder.Decode(&document); errors.Is(err, io.EOF) { // comments only
		return nil, errors.New("the template is empty")
	} else if err != nil {
		message := strings.TrimPrefix(err.Error(), "yaml: ")
		if strings.ContainsRune(source, '\t') {
			message += ": indent with tabs or with spaces, not with both"
		}
		return nil, errors.New(message)
	}
	if document.Kind != yaml.DocumentNode || document.Content[0].Kind != yaml.SequenceNode {
		return nil, errors.New(`the template is a list: start each element with "- "`)
	}
	if err := decoder.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, errors.New("the template goes on after its list: start all elements of a list at the same column, without a line of ---")
	}
	root := Node{"kind": "role", "role": "fragment"}
	if err := t.addAll(root, document.Content[0]); err != nil {
		return nil, err
	}
	children, _ := root["children"].([]Node)
	if len(children) == 0 {
		return nil, errors.New("the template names no element")
	}
	t.Root = root
	// "- button" is about the button, not about what is around it.
	if mode := root["containerMode"]; len(children) == 1 && (mode == nil || mode == "contain") {
		t.Root = children[0]
	}
	if mode := root["containerMode"]; mode != nil {
		t.elements = Tree{map[string]any{"role": "/children", "text": mode}}
	}
	for _, child := range children {
		t.elements = append(t.elements, child.element())
	}
	return t, nil
}

// outdent removes the empty lines around a template, and the space that all lines start
// with. It makes spaces of tabs, which a Go file has and YAML does not take.
func outdent(source string) []string {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	isEmpty := func(line string) bool { return strings.TrimSpace(line) == "" }
	for len(lines) > 0 && isEmpty(lines[0]) {
		lines = lines[1:]
	}
	for len(lines) > 0 && isEmpty(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return nil
	}
	common := lines[0][:len(lines[0])-len(strings.TrimLeft(lines[0], " \t"))]
	for _, line := range lines {
		for !isEmpty(line) && !strings.HasPrefix(line, common) {
			common = common[:len(common)-1]
		}
	}
	hasTabs, hasSpaces := false, false
	for i, line := range lines {
		lines[i] = strings.TrimRight(strings.TrimPrefix(line, common), " \t")
		indent := lines[i][:len(lines[i])-len(strings.TrimLeft(lines[i], " \t"))]
		hasTabs, hasSpaces = hasTabs || strings.Contains(indent, "\t"), hasSpaces || strings.Contains(indent, " ")
	}
	if !hasTabs || hasSpaces { // with both, nobody knows how deep a line is
		return lines
	}
	for i, line := range lines {
		text := strings.TrimLeft(line, "\t")
		lines[i] = strings.Repeat("  ", len(line)-len(text)) + text
	}
	return lines
}

// namedByText are the roles that have their name from the text inside.
var namedByText = []string{
	"button", "cell", "checkbox", "columnheader", "gridcell", "heading", "link", "menuitem", "menuitemcheckbox", "menuitemradio",
	"option", "radio", "row", "rowheader", "switch", "tab", "tooltip", "treeitem",
}

func inName(content string) string {
	if isPattern(content) {
		return content
	}
	return jsonString(content)
}

// String writes the template as YAML, so that Parse reads the same again.
func (t *Template) String() string { return t.elements.YAML() }

// Expand returns the source of the template with other texts in it. replace gets each name,
// text and address, or what is between the slashes of a pattern.
func (t *Template) Expand(replace func(text string, isPattern bool) (string, error)) (string, error) {
	var failure error
	expand := func(s string, isPattern bool) string {
		if failure == nil {
			s, failure = replace(s, isPattern)
		}
		return s
	}
	content := func(s string) string {
		if isPattern(s) {
			return "/" + expand(s[1:len(s)-1], true) + "/"
		}
		if s = expand(s, false); isPattern(s) {
			return "/^" + regexp.QuoteMeta(s) + "$/" // a text with slashes is not a pattern
		}
		return s
	}
	var visit func(list []any) []any
	visit = func(list []any) []any {
		out := make([]any, len(list))
		for i, child := range list {
			if s, ok := child.(string); ok {
				out[i] = content(s)
				continue
			}
			element := maps.Clone(child.(map[string]any))
			switch name := element["name"].(type) {
			case exactName:
				element["name"] = exactName(expand(string(name), false))
			case Pattern:
				element["name"] = Pattern{escapeSlash(expand(name.Source, true))}
			}
			for _, key := range []string{"text", "url", "placeholder"} {
				if s, ok := element[key].(string); ok && element["role"] != "/children" {
					element[key] = content(s)
				}
			}
			if children, ok := element["children"].([]any); ok {
				element["children"] = visit(children)
			}
			out[i] = element
		}
		return out
	}
	expanded := Tree(visit(t.elements)).YAML()
	return expanded, failure
}

// escapeSlash writes / as \/, outside a class, as a name that is a pattern needs it.
func escapeSlash(source string) string {
	var b strings.Builder
	inClass := false
	for i := 0; i < len(source); i++ {
		switch c := source[i]; {
		case c == '\\' && i+1 < len(source):
			b.WriteByte(c)
			i++
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case c == '/' && !inClass:
			b.WriteByte('\\')
		}
		b.WriteByte(source[i])
	}
	return b.String()
}

func isPattern(s string) bool { return len(s) > 2 && s[0] == '/' && s[len(s)-1] == '/' }

func failed(at *yaml.Node, format string, args ...any) error {
	return fmt.Errorf("line %d: %s", at.Line, fmt.Sprintf(format, args...))
}

func (t *Template) addAll(to Node, list *yaml.Node) error {
	for _, item := range list.Content {
		switch item.Kind {
		case yaml.ScalarNode:
			child, err := t.parseKey(item)
			if err != nil {
				return err
			}
			to.add(child)
		case yaml.MappingNode:
			if err := t.addMap(to, item); err != nil {
				return err
			}
		default:
			return failed(item, "write an element, such as button \"Save\", not a list or a reference")
		}
	}
	return nil
}

func (n Node) add(child Node) {
	children, _ := n["children"].([]Node)
	n["children"] = append(children, child)
}

func (t *Template) addMap(to Node, m *yaml.Node) error {
	for i := 0; i+1 < len(m.Content); i += 2 {
		key, value := m.Content[i], m.Content[i+1]
		if key.Kind != yaml.ScalarNode {
			return failed(key, "write an element before the colon, such as button \"Save\"")
		}
		if err := t.addPair(to, key, value); err != nil {
			return err
		}
	}
	return nil
}

func (t *Template) addPair(to Node, key, value *yaml.Node) error {
	isProperty := strings.HasPrefix(key.Value, "/")
	if (isProperty || key.Value == "text") && value.Kind != yaml.ScalarNode {
		return failed(key, "%s takes a text, with quotes around one that starts with { or [", key.Value)
	}
	var content text
	if value.Kind == yaml.ScalarNode {
		var err error
		if content, err = t.text(value, key.Value == "/url"); err != nil {
			return failed(key, "%s: %s", quote(key.Value), err)
		}
	}
	switch {
	case key.Value == "text":
		to.add(Node{"kind": "text", "text": content})
		return nil
	case key.Value == "/children":
		if to["containerMode"] != nil {
			return failed(key, "/children is there twice")
		}
		if !slices.Contains([]string{"contain", "equal", "deep-equal"}, value.Value) {
			return failed(key, "/children is contain, equal or deep-equal, not %s", quote(value.Value))
		}
		to["containerMode"] = value.Value
		return nil
	case key.Value == "/url" || key.Value == "/placeholder":
		if owner := map[string]string{"/url": "link", "/placeholder": "textbox"}[key.Value]; to["role"] != owner {
			return failed(key, "%s belongs below a %s", key.Value, owner)
		}
		props, _ := to["props"].(map[string]text)
		if props == nil {
			props = map[string]text{}
			to["props"] = props
		}
		if _, ok := props[key.Value[1:]]; ok {
			return failed(key, "%s is there twice", key.Value)
		}
		props[key.Value[1:]] = content
		return nil
	case isProperty:
		return failed(key, "%s is not compared: use /url, /placeholder or /children", key.Value)
	}
	child, err := t.parseKey(key)
	if err != nil {
		return err
	}
	to.add(child)
	if child["role"] == "iframe" {
		return failed(key, "what is in an iframe is not compared: check it by itself, with a FrameLocator, or frame in YAML")
	}
	switch value.Kind {
	case yaml.ScalarNode:
		// The page has the text once, as the name. So this would never match.
		if role := child["role"].(string); child["name"] == nil && slices.Contains(namedByText, role) {
			return failed(key, "the text of this element is its name: write %s %s", role, inName(content.Raw))
		}
		child.add(Node{"kind": "text", "text": content})
		return nil
	case yaml.SequenceNode:
		return t.addAll(child, value)
	}
	return failed(value, "write a text or a list of elements after %s, with quotes around one that starts with { or [", quote(key.Value))
}

var withFlags = regexp.MustCompile(`^/.+/[dgimsuvy]+$`)

func (t *Template) text(value *yaml.Node, isURL bool) (text, error) {
	raw := value.Value
	content := text{raw, normalize(raw)}
	switch {
	case content.Normalized == "":
		return content, errors.New("there is nothing after the colon: write a value, or remove the colon")
	case raw == "//":
		return content, errors.New("the pattern is empty")
	case !isURL && withFlags.MatchString(raw): // /docs/v is an address
		return content, errors.New("a pattern takes no flags here: write [Ss]ave for both")
	case isPattern(raw) && !isURL: // many addresses begin and end with a slash
		t.Patterns = append(t.Patterns, raw[1:len(raw)-1])
	}
	return content, nil
}

// An exactName is written however long it is.
type exactName string

// element is the node in the form of a Tree.
func (n Node) element() any {
	if content, ok := n["text"].(text); ok {
		return content.shown()
	}
	element := map[string]any{}
	for key, value := range n {
		switch key {
		case "children", "kind":
		case "name":
			if name, ok := value.(string); ok {
				value = exactName(name)
			}
			element[key] = value
		case "containerMode":
			element["mode"] = value
		case "props":
			for name, content := range value.(map[string]text) {
				element[name] = content.shown()
			}
		default:
			element[key] = value
		}
	}
	children, _ := n["children"].([]Node)
	var list []any
	for _, child := range children {
		list = append(list, child.element())
	}
	if len(list) == 1 {
		if content, ok := list[0].(string); ok {
			element["text"] = content
			return element
		}
	}
	element["children"] = list
	return element
}

// shown is the form that is compared.
func (t text) shown() string {
	if isPattern(t.Raw) {
		return t.Raw
	}
	return t.Normalized
}

// normalize is that of Playwright, with the white space of JavaScript.
func normalize(s string) string {
	s = strings.NewReplacer("\u200b", "", "\u00ad", "").Replace(s)
	return strings.Join(strings.FieldsFunc(s, isSpace), " ")
}

func isSpace(r rune) bool {
	return unicode.Is(unicode.Zs, r) || strings.ContainsRune("\t\n\v\f\r\u2028\u2029\ufeff", r)
}

func quote(s string) string { return strconv.Quote(s) }

// keyReader reads role "name" [attribute=value].
type keyReader struct {
	in  []rune
	pos int
}

func (t *Template) parseKey(at *yaml.Node) (Node, error) {
	r := &keyReader{in: []rune(at.Value)}
	node, err := r.key()
	if err != nil {
		return nil, failed(at, "%s: %s", err, quote(at.Value))
	}
	if name, ok := node["name"].(Pattern); ok {
		t.Patterns = append(t.Patterns, name.Source)
	}
	return node, nil
}

func (r *keyReader) key() (Node, error) {
	r.space()
	role := r.while(isLetter)
	switch {
	case role == "text":
		return nil, errors.New("write the text after a colon, such as text: Hello")
	case role == "none" || role == "presentation" || role != "iframe" && !slices.Contains(Roles, role):
		return nil, fmt.Errorf("there is no element with the role %s", quote(role))
	}
	node := Node{"kind": "role", "role": role}
	r.space()
	switch r.peek() {
	case '"':
		name, ok := r.quoted()
		if !ok {
			return nil, errors.New("the name has no closing quote")
		}
		if name = normalize(name); name == "" {
			return nil, errors.New("an empty name would match any: leave it out")
		}
		node["name"] = name
	case '/':
		source, ok := r.pattern()
		if !ok {
			return nil, errors.New("the pattern has no closing /")
		}
		if source == "" {
			return nil, errors.New("the pattern is empty")
		}
		node["name"] = Pattern{source}
	}
	for r.space(); r.peek() == '['; r.space() {
		if err := r.attribute(node); err != nil {
			return nil, err
		}
	}
	if r.pos < len(r.in) {
		return nil, fmt.Errorf(`do not know what to do with %s: write role "name" or role /pattern/, then [attributes]`, quote(string(r.in[r.pos:])))
	}
	return node, nil
}

func isLetter(r rune) bool { return 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' }

func (r *keyReader) peek() rune {
	if r.pos < len(r.in) {
		return r.in[r.pos]
	}
	return 0
}

func (r *keyReader) while(ok func(rune) bool) string {
	start := r.pos
	for r.pos < len(r.in) && ok(r.in[r.pos]) {
		r.pos++
	}
	return string(r.in[start:r.pos])
}

func (r *keyReader) space() { r.while(isSpace) }

func (r *keyReader) quoted() (string, bool) {
	var b strings.Builder
	for i := r.pos + 1; i < len(r.in); i++ {
		switch c := r.in[i]; {
		case c == '"':
			r.pos = i + 1
			return b.String(), true
		case c == '\\' && i+1 < len(r.in):
			i++
			b.WriteRune(r.in[i])
		default:
			b.WriteRune(c)
		}
	}
	return "", false
}

func (r *keyReader) pattern() (string, bool) {
	inClass := false
	for i := r.pos + 1; i < len(r.in); i++ {
		switch c := r.in[i]; {
		case c == '\\':
			i++
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case c == '/' && !inClass:
			source := string(r.in[r.pos+1 : i])
			r.pos = i + 1
			return source, true
		}
	}
	return "", false
}

var (
	boolean = []string{"true", "false"}
	mixed   = []string{"true", "false", "mixed"}

	// attributes has the values of each, and the roles that can have it, as in Playwright's
	// packages/injected/src/roleUtils.ts. For another role, the page would never match.
	attributes = map[string]struct {
		values []string
		roles  string
	}{
		"checked": {mixed, "checkbox menuitemcheckbox option radio switch menuitemradio treeitem"},
		"disabled": {boolean, "application button gridcell group link menuitem scrollbar separator tab checkbox columnheader combobox grid listbox menu menubar " +
			"menuitemcheckbox menuitemradio option radio radiogroup row rowheader searchbox slider spinbutton switch tablist textbox toolbar tree treegrid treeitem"},
		"expanded": {boolean, "application button checkbox combobox gridcell link listbox menuitem row rowheader tab treeitem columnheader menuitemcheckbox menuitemradio switch"},
		"invalid":  {[]string{"true", "false", "grammar", "spelling"}, "application checkbox columnheader combobox gridcell listbox radiogroup rowheader searchbox slider spinbutton switch textbox tree"},
		"level":    {nil, "heading listitem row treeitem"},
		"pressed":  {mixed, "button"},
		"required": {boolean, "checkbox combobox gridcell listbox radiogroup spinbutton textbox tree columnheader rowheader searchbox switch treegrid"},
		"selected": {boolean, "gridcell option row tab rowheader columnheader treeitem"},
	}
)

func (r *keyReader) attribute(node Node) error {
	r.pos++
	r.space()
	name := r.while(func(c rune) bool { return c != ']' && c != '=' && !isSpace(c) })
	r.space()
	value := "true"
	if r.peek() == '=' {
		r.pos++
		r.space()
		value = r.while(func(c rune) bool { return c != ']' && !isSpace(c) })
		r.space()
	}
	if r.peek() != ']' {
		return fmt.Errorf("the attribute %s has no closing ]", name)
	}
	r.pos++
	attribute, known := attributes[name]
	role := node["role"].(string)
	switch {
	case name == "active":
		return errors.New("[active] is not compared: use ToBeFocused")
	case !known:
		return fmt.Errorf("[%s] is not compared: remove it", name)
	case !slices.Contains(strings.Fields(attribute.roles), role):
		return fmt.Errorf("the role %s has no [%s]: remove it", role, name)
	case node[name] != nil:
		return fmt.Errorf("[%s] is there twice", name)
	case name == "level":
		level, err := strconv.Atoi(value)
		if err != nil {
			return errors.New("the value of level is a number, such as [level=2]")
		}
		node[name] = level
		return nil
	case !slices.Contains(attribute.values, value):
		return fmt.Errorf("the value of %s is %s, not %s", name, strings.Join(attribute.values, ", "), quote(value))
	}
	node[name] = value
	if value == "true" || value == "false" {
		node[name] = value == "true"
	}
	return nil
}
