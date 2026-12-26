package steps

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Limits of a script. They keep the work of Parse and Validate small, whoever
// wrote the file.
const (
	maxFileBytes = 1 << 20
	maxItems     = 1000 // steps, inputs and entries of any other list
	maxProblems  = 100
)

const (
	emptyFile    = `the file is empty: write "steps:" and a list of steps`
	fileTooLarge = "the file is larger than 1 MiB"
)

// Parse reads a script, in YAML or JSON, and checks everything that can be
// checked without a browser. The error is of type Problems. It holds at most 100
// mistakes. A file has at most 1 MiB, 1000 steps, 1000 inputs and 1000 different names
// in {{ }}.
func Parse(data []byte) (*Script, error) {
	script, _, err := parseFile(data)
	return script, err
}

// parseFile also returns the decoder, which knows where each value was.
func parseFile(data []byte) (*Script, *decoder, error) {
	if len(data) > maxFileBytes {
		return nil, nil, Problems{{Line: 1, Column: 1, Message: fileTooLarge}}
	}
	root, problem := parseJSON(data), (*Problem)(nil)
	if root == nil {
		root, problem = parseYAML(data)
	}
	if problem != nil {
		problem.Message = cutLong(problem.Message)
		return nil, nil, Problems{*problem}
	}
	if len(root.Content) == 0 && isEmpty(root) {
		return nil, nil, Problems{{Line: 1, Column: 1, Message: emptyFile}}
	}
	return parseRoot(root, data)
}

// ParseNode reads a script that is one value of a larger YAML file. source is that
// whole file, and the lines and columns of Problems are its lines and columns. With a
// nil source a comment after a text without quotes is refused, because only the file
// tells how many spaces are in front of it. The caller limits the size of the file.
func ParseNode(source []byte, n *yaml.Node) (*Script, error) {
	if n.Kind == yaml.DocumentNode && len(n.Content) == 1 {
		n = n.Content[0]
	}
	if problem := findAlias(n); problem != nil {
		return nil, Problems{*problem}
	}
	script, _, err := parseRoot(n, source)
	return script, err
}

func parseRoot(root *yaml.Node, data []byte) (*Script, *decoder, error) {
	d := newDecoder()
	d.source = data
	script := d.script(root)
	v := &validator{decoder: d}
	v.script(script)
	if len(d.problems) > 0 {
		return nil, nil, d.problems.sorted()
	}
	return script, d, nil
}

type position struct{ line, column int }

// decoder turns YAML nodes into steps and remembers where each value was.
type decoder struct {
	values, keys map[string]position
	failed       map[string]bool // paths whose value could not be read
	partial      map[string]bool // paths of maps with an unknown key
	problems     Problems
	source       []byte   // the file, when there is one
	lines        []string // of source, split when needed
}

func newDecoder() *decoder {
	return &decoder{
		values: map[string]position{}, keys: map[string]position{},
		failed: map[string]bool{}, partial: map[string]bool{},
	}
}

func (d *decoder) at(n *yaml.Node, path string) { d.values[path] = position{n.Line, n.Column} }

// fail reports a value that could not be read. The validator then stays silent
// about it.
func (d *decoder) fail(n *yaml.Node, path, format string, args ...any) {
	d.at(n, path)
	d.failed[path] = true
	d.add(position{n.Line, n.Column}, path, fmt.Sprintf(format, args...))
}

func (d *decoder) add(p position, path, message string) {
	if d.full() {
		return
	}
	d.problems = append(d.problems, Problem{Path: cutLong(path), Line: max(p.line, 1), Column: max(p.column, 1), Message: cutLong(message)})
}

// cutLong cuts a text that repeats a very long key or value of the file.
func cutLong(s string) string {
	const limit = 1000
	if len(s) <= limit {
		return s
	}
	return strings.ToValidUTF8(s[:limit], "") + "…"
}

// full reports that enough mistakes were found. Every loop over the file stops
// then.
func (d *decoder) full() bool { return len(d.problems) >= maxProblems }

func tooMany(n int) string {
	return fmt.Sprintf("the list has %d entries, the limit is %d", n, maxItems)
}

func (d *decoder) script(n *yaml.Node) *Script {
	s := &Script{}
	if n.Kind == yaml.SequenceNode {
		d.fail(n, "steps", `write "steps:" above the list`)
		return s
	}
	known := append(names(scriptFields), "steps")
	d.mapping(n, "", vocabulary{what: "key", known: known, words: scriptWords}, func(key string, value *yaml.Node, path string) {
		if key == "steps" {
			s.Steps = d.steps(value, path)
			return
		}
		scriptKeyByName[key].set(d, value, path, s)
	})
	return s
}

func (d *decoder) steps(n *yaml.Node, path string) []Step {
	d.at(n, path)
	if n.Kind != yaml.SequenceNode {
		d.fail(n, path, `steps is a list: start each step with "- "`)
		return nil
	}
	if len(n.Content) > maxItems {
		d.fail(n, path, "%s", tooMany(len(n.Content)))
		return nil
	}
	out := make([]Step, len(n.Content))
	for i, item := range n.Content {
		if d.full() {
			break
		}
		d.step(item, fmt.Sprintf("%s[%d]", path, i), &out[i])
	}
	return out
}

func (d *decoder) step(n *yaml.Node, path string, s *Step) {
	d.at(n, path)
	if n.Kind == yaml.ScalarNode && n.Value != "" {
		d.fail(n, path, "%s", bareWord(n.Value))
		return
	}
	voc := vocabulary{what: "key", known: names(stepFields), suggest: verbNames(), words: verbWords, one: true}
	for i := 0; i+1 < len(n.Content) && n.Kind == yaml.MappingNode; i += 2 {
		if verb := n.Content[i].Value; isVerb(verb) {
			voc.suggest, voc.words, voc.one = optionsOf(verb, n.Content[i+1].Value), optionWords, false
			break
		}
	}
	d.mapping(n, path, voc, func(key string, value *yaml.Node, child string) {
		f := keyByName[key]
		if f.ident && (isEmpty(value) || value.Tag == "!!bool") {
			d.fail(value, child, "write a name after %s, such as %s: %s", key, key, f.example)
			d.partial[path] = true // the key is there
			return
		}
		f.set(d, value, child, s)
	})
}

// bareWord explains a step that is only a text.
func bareWord(s string) string {
	word, _, _ := strings.Cut(s, " ")
	word, _, _ = strings.Cut(word, ":") // click:button
	if isVerb(word) {
		return fmt.Sprintf(`put a colon and a space after the verb: "- %s: ..."`, word)
	}
	return unknownError("step", s, verbNames(), verbWords).Error()
}

func optionsOf(verb, value string) []string {
	return specOf(Verb(verb), value).options
}

// vocabulary says which keys a map may have, and how to help with another one.
type vocabulary struct {
	what    string
	known   []string
	suggest []string          // the keys to propose; known when empty
	words   map[string]string // names from other tools
	one     bool              // report only the first unknown key: the others depend on it
}

// mapping calls visit for each known key.
func (d *decoder) mapping(n *yaml.Node, path string, voc vocabulary, visit func(key string, value *yaml.Node, path string)) {
	if len(voc.suggest) == 0 {
		voc.suggest = voc.known
	}
	if n.Kind != yaml.MappingNode {
		d.fail(n, path, "want keys and values, such as %s: ..., not %s", voc.known[0], describe(n))
		return
	}
	seen := map[string]int{}
	for i := 0; i+1 < len(n.Content) && !d.full(); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if key.Kind != yaml.ScalarNode {
			d.fail(n, path, "%s", notText(n))
			return
		}
		child := key.Value
		if path != "" {
			child = path + "." + key.Value
		}
		switch line, twice := seen[key.Value]; {
		case twice:
			message := quote(key.Value) + " is written twice"
			if d.source != nil {
				message += fmt.Sprintf(", first on line %d", line)
			}
			d.add(position{key.Line, key.Column}, child, message)
			continue
		case !slices.Contains(voc.known, key.Value):
			if !voc.one || !d.partial[path] {
				d.add(position{key.Line, key.Column}, child, voc.unknown(n, i))
			}
			d.partial[path] = true
			continue
		}
		seen[key.Value] = key.Line
		d.keys[child] = position{key.Line, key.Column}
		if isEmpty(value) && value.LineComment == "" {
			value.LineComment = key.LineComment // yaml.v3 leaves it on the key
		}
		d.at(value, child)
		visit(key.Value, value, child)
	}
}

// unknown explains the key at n.Content[i].
func (voc vocabulary) unknown(n *yaml.Node, i int) string {
	key, value := n.Content[i].Value, n.Content[i+1]
	if isEmpty(value) {
		if name, rest, ok := strings.Cut(key, ":"); ok && slices.Contains(voc.known, name) {
			return fmt.Sprintf("put a space after the colon: %s: %s", name, rest)
		}
		if n.Style&yaml.FlowStyle != 0 && i > 0 && n.Content[i-1].Kind == yaml.ScalarNode {
			return "a comma ends the text inside { }: put the text in quotes: " + quote(n.Content[i-1].Value+", "+key)
		}
	}
	if voc.what == targetKey && value.Kind == yaml.ScalarNode && slices.Contains(roles, key) {
		return fmt.Sprintf("%s is a role: write %s %s", quote(key), key, quote(value.Value))
	}
	return unknownError(voc.what, key, voc.suggest, voc.words).Error()
}

const targetKey = "target key"

// scalar returns the text of a value as it is written, so that 007 stays 007.
func (d *decoder) scalar(n *yaml.Node, path string) (string, bool) {
	comment := n.LineComment
	switch {
	case n.Kind != yaml.ScalarNode:
		d.fail(n, path, "%s", notText(n))
	case isEmpty(n) && glued(comment):
		d.fail(n, path, `%s is a comment here: quote it: %s`, comment, quote(comment))
	case isEmpty(n):
		d.fail(n, path, `the value is missing: write "" for an empty text`)
	case n.Tag == "!!null":
		d.fail(n, path, `%s means no value: remove the key, or quote it: "%s"`, n.Value, n.Value)
	case n.Style&yaml.TaggedStyle != 0:
		d.fail(n, path, "%s", tagError(n))
	case n.Style == 0 && glued(comment):
		d.fail(n, path, "%s", commentError(n))
	default:
		return n.Value, true
	}
	return "", false
}

// glued finds a # that was probably part of the text: people write a space after
// the # of a comment.
func glued(comment string) bool {
	return len(comment) > 1 && comment[0] == '#' && comment[1] != ' ' && !strings.Contains(comment, "\n")
}

// neverHash are the keys whose value cannot hold " #", so that a comment after
// it is clear.
var neverHash = []string{
	"goto", "base_url", "url", "press", "locale", "timezone", "role", "button", "state",
	"screenshot", "opens", "downloads", "save_as", "page",
}

// text reads a value in which a # may be meant as text. A comment then needs two
// spaces in front of it, because "value: Order # 12" would type "Order".
func (d *decoder) text(n *yaml.Node, path string) (string, bool) {
	s, ok := d.scalar(n, path)
	key := path[strings.LastIndexByte(path, '.')+1:]
	if ok && n.Style == 0 && !slices.Contains(neverHash, key) && d.oneSpaceBefore(n) {
		d.fail(n, path, "%s, or only the text before a comment: %s %s", commentError(n), single(n.Value), firstLine(n.LineComment))
		return "", false
	}
	return s, ok
}

func (d *decoder) oneSpaceBefore(n *yaml.Node) bool {
	if n.LineComment == "" || d.source == nil {
		return n.LineComment != "" // without the file nobody can tell
	}
	if d.lines == nil {
		d.lines = strings.Split(string(d.source), "\n")
	}
	// The comment stands on the last line of the value. It can go on below, and keeps the spaces
	// at the end of the line.
	comment := firstLine(n.LineComment)
	for i := max(n.Line-1, 0); i < min(len(d.lines), n.Line+len(n.Value)); i++ {
		if before, found := strings.CutSuffix(firstLine(d.lines[i]), comment); found {
			return strings.HasSuffix(before, " ") && !strings.HasSuffix(before, "  ")
		}
	}
	return true // nobody can tell
}

// firstLine leaves out the spaces at its end.
func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return strings.TrimRight(s, " \t\r")
}

func commentError(n *yaml.Node) string {
	whole := n.Value + " " + firstLine(n.LineComment)
	return fmt.Sprintf(`" #" starts a comment, so the value ends at %s: put the whole value in single quotes: %s`,
		quote(n.Value), single(whole))
}

func tagError(n *yaml.Node) string {
	return fmt.Sprintf(`%s is a YAML tag: quote the text: %s`, n.Tag, quote(strings.TrimSpace(n.Tag+" "+n.Value)))
}

func isEmpty(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag == "!!null" && n.Value == ""
}

func (d *decoder) nonEmpty(n *yaml.Node, path string) string {
	if isEmpty(n) && !glued(n.LineComment) {
		d.fail(n, path, "the value is missing: write it after the colon")
		return "?" // keeps the key set, so that the validator does not call it missing
	}
	s, ok := d.text(n, path)
	if ok && s == "" {
		d.fail(n, path, "the text is empty")
	}
	if s == "" {
		return "?"
	}
	return s
}

func (d *decoder) integer(n *yaml.Node, path string) int {
	s, ok := d.scalar(n, path)
	if !ok {
		return 1
	}
	i, err := strconv.Atoi(s)
	isLimit := strings.HasSuffix(path, "timeout_ms")
	if limit, unit := time.ParseDuration(s); err != nil && isLimit && unit == nil {
		d.fail(n, path, "%s is not a number of milliseconds: write %d", quote(s), limit.Milliseconds())
		return 1
	}
	if err != nil {
		d.fail(n, path, "%s is not a whole number", quote(s))
		return 1
	}
	if i == 0 && isLimit {
		d.fail(n, path, "the limit is 0: remove the key to use the default limit")
		return 1
	}
	return i
}

func (d *decoder) boolean(n *yaml.Node, path string) bool {
	s, ok := d.scalar(n, path)
	if ok && s != "true" && s != "false" {
		d.fail(n, path, "write true or false, not %s", quote(s))
	}
	return s != "false"
}

func (d *decoder) strings(n *yaml.Node, path string) []string {
	switch {
	case n.Kind == yaml.ScalarNode && n.Tag != "!!null":
		d.fail(n, path, "write a list: [%s]", n.Value)
	case n.Kind != yaml.SequenceNode:
		d.fail(n, path, "want a list, such as [a, b]")
	case len(n.Content) == 0:
		d.fail(n, path, "the list is empty")
	case len(n.Content) > maxItems:
		d.fail(n, path, "%s", tooMany(len(n.Content)))
	}
	if d.failed[path] {
		return []string{"?"}
	}
	var out []string
	for i, item := range n.Content {
		child := fmt.Sprintf("%s[%d]", path, i)
		d.at(item, child)
		out = append(out, d.nonEmpty(item, child))
	}
	return out
}

func (d *decoder) target(n *yaml.Node, path string) *Target {
	if n.Kind == yaml.MappingNode && !isTemplate(n) {
		t := &Target{}
		voc := vocabulary{what: targetKey, known: names(targetFields), words: targetWords}
		d.mapping(n, path, voc, func(key string, value *yaml.Node, path string) {
			targetKeyByName[key].set(d, value, path, t)
		})
		return t
	}
	broken := &Target{Role: "?"}
	if isEmpty(n) && !glued(n.LineComment) {
		d.fail(n, path, `the element is missing: write it after the colon, such as button "Sign in" or {label: Password}`)
		return broken
	}
	if n.Kind == yaml.ScalarNode && n.Style == 0 && n.LineComment != "" && strings.Count(n.Value, `"`) == 1 {
		d.fail(n, path, "%s", commentError(n))
		return broken
	}
	s, ok := d.scalar(n, path)
	if !ok {
		return broken
	}
	t, err := ParseTarget(s)
	if err != nil {
		d.fail(n, path, "%s", err)
		return broken
	}
	return t
}

func (d *decoder) subject(n *yaml.Node, path string) *Subject {
	if n.Kind != yaml.ScalarNode {
		return &Subject{Target: d.target(n, path)}
	}
	var advice string
	switch word := strings.ToLower(n.Value); {
	case n.Value == "page":
		return &Subject{Page: true}
	case word == "page":
		advice = `write "expect: page" in lower case`
	case slices.Contains(pageChecks, word):
		advice = fmt.Sprintf(`to check the %s write "expect: page", and "%s: ..." on the next line`, word, word)
	case strings.HasPrefix(word, "http://") || strings.HasPrefix(word, "https://"):
		advice = fmt.Sprintf(`to check the address write "expect: page", and "url: %s" on the next line`, n.Value)
	default:
		return &Subject{Target: d.target(n, path)}
	}
	d.fail(n, path, "%s", advice)
	d.failed[parentPath(path)] = true // the options of the step fit the page, not an element
	return &Subject{Page: true}
}

func (d *decoder) comparison(n *yaml.Node, path string) *Text {
	if n.Kind != yaml.MappingNode || isTemplate(n) {
		return &Text{Is: d.nonEmpty(n, path)}
	}
	t := &Text{}
	voc := vocabulary{what: "key", known: []string{"matches", "contains"}, words: optionWords}
	d.mapping(n, path, voc, func(key string, value *yaml.Node, path string) {
		s := d.nonEmpty(value, path)
		if key == "matches" {
			t.Matches = s
		} else {
			t.Contains = s
		}
	})
	if len(n.Content) != 2 && !d.partial[path] {
		d.fail(n, path, `write one of {matches: "..."} and {contains: "..."}`)
	}
	return t
}

func (d *decoder) frames(n *yaml.Node, path string) Frames {
	if n.Kind != yaml.SequenceNode {
		return Frames{*d.target(n, path)}
	}
	if len(n.Content) == 0 {
		d.fail(n, path, "the list is empty")
	}
	if len(n.Content) > maxItems {
		d.fail(n, path, "%s", tooMany(len(n.Content)))
		return nil
	}
	var out Frames
	for i, item := range n.Content {
		child := fmt.Sprintf("%s[%d]", path, i)
		d.at(item, child)
		out = append(out, *d.target(item, child))
	}
	return out
}

func (d *decoder) answer(n *yaml.Node, path string) *Answer {
	const usage = `write accept, dismiss or {accept: "text for the prompt"}`
	if n.Kind != yaml.MappingNode {
		s, ok := d.scalar(n, path)
		if ok && s != "accept" && s != "dismiss" {
			d.fail(n, path, usage)
		}
		return &Answer{Accept: s == "accept"}
	}
	a := &Answer{Accept: true}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if key, value := n.Content[i].Value, n.Content[i+1]; key != "accept" || value.Tag == "!!bool" {
			d.fail(n, path, usage) // {accept: true} would type "true" into the prompt
			return a
		}
	}
	d.mapping(n, path, vocabulary{what: "key", known: []string{"accept"}}, func(_ string, value *yaml.Node, path string) {
		s, _ := d.text(value, path)
		a.Text = &s
	})
	if a.Text == nil && !d.failed[path] {
		d.fail(n, path, usage)
	}
	return a
}

func (d *decoder) position(n *yaml.Node, path string) *Position {
	x, y := d.pair(n, path, "x", "y", "write both x and y: {x: 10, y: 5}", "a number of pixels", isPixels)
	return &Position{x, y}
}

// pair reads two numbers that belong together.
func (d *decoder) pair(n *yaml.Node, path, first, second, usage, kind string, valid func(float64) bool) (a, b float64) {
	seen := 0
	if n.Kind != yaml.MappingNode {
		d.fail(n, path, "%s", usage)
		return 0, 0
	}
	d.mapping(n, path, vocabulary{what: "key", known: []string{first, second}}, func(key string, value *yaml.Node, path string) {
		seen++
		s, ok := d.scalar(value, path)
		f, err := strconv.ParseFloat(s, 64)
		if ok && (err != nil || !valid(f)) {
			d.fail(value, path, "%s is not %s", quote(s), kind)
			return
		}
		if key == first {
			a = f
		} else {
			b = f
		}
	})
	if seen != 2 && !d.failed[path] && !d.partial[path] {
		d.fail(n, path, "%s", usage)
	}
	return a, b
}

func isPixels(f float64) bool { return f >= -maxPixels && f <= maxPixels } // false for NaN

func (d *decoder) viewport(n *yaml.Node, path string) *Viewport {
	s, ok := n.Value, true
	if n.Kind != yaml.MappingNode {
		s, ok = d.scalar(n, path)
	}
	v, err := parseViewport(s)
	if ok && err != nil {
		d.fail(n, path, "%s", err)
	}
	if err != nil {
		return &Viewport{1280, 720}
	}
	return &v
}

// isTemplate recognises {{name}} without quotes, which YAML reads as a mapping
// whose key is a mapping.
func isTemplate(n *yaml.Node) bool {
	return n.Kind == yaml.MappingNode && len(n.Content) > 0 && n.Content[0].Kind == yaml.MappingNode
}

func notText(n *yaml.Node) string {
	if isTemplate(n) {
		if inner := n.Content[0].Content; len(inner) > 0 && inner[0].Kind == yaml.ScalarNode && inner[0].Value != "" {
			return fmt.Sprintf(`{{%s}} without quotes is a YAML map: quote it: "{{%s}}"`, inner[0].Value, inner[0].Value)
		}
		return `{{ without quotes starts a YAML map: quote it: "{{name}}"`
	}
	return "want a text, not " + describe(n)
}

func describe(n *yaml.Node) string {
	switch {
	case n.Kind == yaml.MappingNode:
		return "a map"
	case n.Kind == yaml.SequenceNode:
		return "a list"
	case isEmpty(n):
		return "an empty value"
	}
	return "the text " + quote(n.Value)
}

func single(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
