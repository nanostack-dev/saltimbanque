package steps

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// What the YAML parser taught us, with the tests that prove it:
//
//   - The YAML parser cannot read every JSON text: `\/` and a character written as
//     two `\u` escapes fail. `Parse` reads JSON with `encoding/json` into the same
//     nodes. `TestParseReadsAnyJSONText`
//   - A plain text inside `{ }` ends at a `?` for `yaml.v3`, and the error names a
//     line that is often the start of the list. `Marshal` quotes it, and `findTrap`
//     looks for the real place. `TestMarshalKeepsEveryText`
//     `TestMistakeIsFoundBelowValidSteps`
//   - A comment keeps the spaces at the end of its line, and the comments of the next lines are
//     a part of it. `TestCommentsWithSpacesAndLines`

// parseYAML returns the root value of the only document. Aliases are refused:
// in a script a * is always meant as text.
func parseYAML(data []byte) (*yaml.Node, *Problem) {
	if !utf8.Valid(data) {
		return nil, &Problem{Line: 1, Column: 1, Message: "the file is not UTF-8 text"}
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, &Problem{Line: 1, Column: 1, Message: emptyFile}
		}
		return nil, syntaxProblem(data, err)
	}
	var second yaml.Node
	if err := dec.Decode(&second); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, syntaxProblem(data, err)
		}
		return nil, &Problem{Line: second.Line, Column: 1, Message: `the file holds a second document: remove the "---" line`}
	}
	if p := findAlias(&doc); p != nil {
		return nil, p
	}
	return doc.Content[0], nil
}

func findAlias(n *yaml.Node) *Problem {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		mark := "*" + n.Value
		if n.Anchor != "" && n.Kind != yaml.AliasNode {
			mark = "&" + n.Anchor
		}
		return &Problem{Line: n.Line, Column: n.Column, Message: fmt.Sprintf(
			"YAML anchors and aliases are not supported: for a text that starts with %s, quote it: %s", mark[:1], quote(mark))}
	}
	for _, child := range n.Content {
		if p := findAlias(child); p != nil {
			return p
		}
	}
	return nil
}

var (
	errorLine = regexp.MustCompile(`^yaml: line (\d+): `)
	keyLine   = regexp.MustCompile(`^(\s*(?:- +)*)([\w-]+):(?:[ \t]+(\S.*?)?)?\s*$`)
	listLine  = regexp.MustCompile(`^\s*- `)
	block     = regexp.MustCompile(`^[|>][0-9+-]*(?:\s+#.*)?$`)
	pairStart = regexp.MustCompile(`^[\w-]+:\s+`)
	// The last group catches what is not an escape in double quotes.
	escape = regexp.MustCompile(`\\(?:x[0-9A-Fa-f]{2}|u[0-9A-Fa-f]{4}|U[0-9A-Fa-f]{8}|[0abt\tnvfre "/\\N_LP']|(.))`)
)

// syntaxProblem explains a YAML error. The line in the message of yaml.v3 is
// often the start of the block, so known mistakes are searched from there on.
func syntaxProblem(data []byte, err error) *Problem {
	lines := strings.Split(string(data), "\n")
	start := 1
	if m := errorLine.FindStringSubmatch(err.Error()); m != nil {
		start, _ = strconv.Atoi(m[1])
		start = max(1, min(start, len(lines)))
	}
	if p := findTrap(lines, start); p != nil {
		return p
	}
	reason := errorLine.ReplaceAllString(err.Error(), "")
	reason = strings.TrimPrefix(reason, "yaml: ")
	column := 1 + len(lines[start-1]) - len(strings.TrimLeft(lines[start-1], " \t"))
	return &Problem{Line: start, Column: column, Message: "this is not valid YAML, near this line: " + reason +
		`. A text that holds : # ? , [ ] { or } needs quotes`}
}

// findTrap returns the first known mistake at or after the line start, or else
// the last one before it.
func findTrap(lines []string, start int) *Problem {
	var before *Problem
	var s stepLines
	text := -1 // the column of a key with a block of text below it
	for i, line := range lines {
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if indent == len(line) || line[indent] == '#' && text < 0 {
			continue
		}
		if tab := strings.Index(line[:indent], "\t"); tab >= 0 && text < 0 {
			return &Problem{Line: i + 1, Column: tab + 1, Message: "indent with spaces, not with a tab"}
		}
		if text >= 0 && indent > text {
			continue
		}
		text = -1
		m := keyLine.FindStringSubmatchIndex(line)
		if m == nil {
			continue
		}
		key, value, valueAt := line[m[4]:m[5]], "", m[4]
		if m[6] >= 0 {
			value, valueAt = line[m[6]:m[7]], m[6]
		}
		if block.MatchString(value) {
			text = m[4]
		}
		column, message := m[4], s.indentTrap(line[:m[4]], key, value)
		if message == "" {
			var offset int
			offset, message = trap(value, lines[i+1:])
			column = valueAt + offset
		}
		if message == "" {
			continue
		}
		p := &Problem{Line: i + 1, Column: utf8.RuneCountInString(line[:column]) + 1, Message: message}
		if i+1 >= start {
			return p
		}
		before = p
	}
	return before
}

// stepLines follows the steps of a file, to find an option that is not in line
// with the verb.
type stepLines struct {
	verb        string // of the last step
	dash, inner int    // columns of its "- " and of its keys
	open        bool   // the value above may go on in deeper lines
}

func (s *stepLines) indentTrap(lead, key, value string) string {
	column := len(lead)
	open := value == "" || strings.ContainsAny(value[:1], `|>{["'`)
	if dash := strings.LastIndexByte(lead, '-'); dash >= 0 {
		if isVerb(key) {
			*s = stepLines{key, dash, column, open}
		} else {
			s.verb = ""
		}
		return ""
	}
	if s.verb == "" || keyByName[key] == nil {
		return ""
	}
	if column == s.dash && isVerb(key) {
		return fmt.Sprintf(`a step starts with "- ": write "- %s: ..."`, key)
	}
	tooFar := column > s.inner && !s.open
	if column == s.inner {
		s.open = open
	}
	if tooFar || column < s.inner && column >= s.dash && (column > 0 || scriptKeyByName[key] == nil) {
		return fmt.Sprintf("%s is an option of %s: put %d spaces before it, not %d", key, s.verb, s.inner, column)
	}
	return ""
}

// trap finds a value that YAML cannot read and that needs quotes. next holds the
// lines below it.
func trap(value string, next []string) (offset int, message string) {
	if value == "" {
		return 0, ""
	}
	switch first := value[0]; first {
	case '"', '\'':
		return 0, quotedTrap(value, first, next)
	case '{', '[':
		return flowTrap(value, next)
	case '|', '>', '#':
		return 0, ""
	case '@', '`', '%', '*', '&', '!':
		return 0, fmt.Sprintf("a value cannot start with %c: quote it: %s", first, quote(value))
	case '-', '?':
		if len(value) == 1 || value[1] == ' ' {
			return 0, fmt.Sprintf(`a value cannot start with "%c ": quote it: %s`, first, quote(value))
		}
	}
	if strings.Contains(value, ": ") || strings.HasSuffix(value, ":") {
		return 0, `": " inside a value needs quotes: put the whole value in single quotes: ` + single(value)
	}
	return 0, ""
}

func quotedTrap(value string, mark byte, next []string) string {
	end := closingQuote(value, mark)
	if end < 0 {
		if line := nextLine(next); line == "" || listLine.MatchString(line) || keyLine.MatchString(line) {
			return fmt.Sprintf("the text has no closing %c", mark)
		}
		return "" // it may close on a later line
	}
	if mark == '"' {
		for _, m := range escape.FindAllStringSubmatch(value[1:end], -1) {
			if m[1] != "" {
				return fmt.Sprintf(`%s has no meaning in double quotes: use single quotes: %s`, m[0], single(value[1:end]))
			}
		}
	}
	rest := strings.TrimSpace(value[end+1:])
	if rest == "" || rest[0] == '#' {
		return ""
	}
	whole := single(value)
	if last := len(value) - 1; value[last] == mark { // 'it's'
		whole = quote(value[1:last])
		if mark == '"' {
			whole = single(value[1:last])
		}
	}
	return "there is text after the closing quote: write " + whole
}

// nextLine returns the next line that holds something.
func nextLine(lines []string) string {
	for _, line := range lines {
		if line = strings.TrimRight(line, " \t\r"); line != "" {
			return line
		}
	}
	return ""
}

func closingQuote(s string, mark byte) int {
	for i := 1; i < len(s); i++ {
		switch {
		case mark == '"' && s[i] == '\\':
			i++
		case mark == '\'' && s[i] == mark && i+1 < len(s) && s[i+1] == mark:
			i++
		case s[i] == mark:
			return i
		}
	}
	return -1
}

// flowTrap walks through a value in { } or [ ] and finds the text that needs
// quotes.
func flowTrap(value string, next []string) (offset int, message string) {
	if strings.HasPrefix(value, "{{") {
		return 0, "{{ without quotes starts a YAML map: quote it: " + quote(value)
	}
	depth, inKey := 0, true
	for i := 0; i < len(value); {
		switch c := value[i]; {
		case strings.HasPrefix(value[i:], "{{"):
			end := i + textEnd(value[i:])
			if text := strings.TrimSpace(value[i:end]); !strings.HasSuffix(text, "}}") || strings.Count(text, "{{") > 1 {
				return i, needsQuotes(text)
			}
			i = end
		case c == '{' || c == '[' || c == ',':
			if c != ',' {
				depth++
			}
			inKey = true
			i++
		case c == '}' || c == ']':
			i++
			if depth--; depth == 0 {
				if rest := strings.TrimSpace(value[i:]); rest != "" && rest[0] != '#' {
					return 0, fmt.Sprintf("there is text after the closing %c: put the whole value in quotes: %s", c, single(value))
				}
				return 0, ""
			}
		case c == ' ' || c == '\t':
			i++
		case c == '"' || c == '\'':
			end := closingQuote(value[i:], c)
			if end < 0 {
				return 0, ""
			}
			stop := i + end + 1
			if rest := strings.TrimLeft(value[stop:], " \t"); rest != "" && !strings.ContainsAny(rest[:1], ",:}]") {
				return i, "there is text after the closing quote: write " + single(strings.TrimSpace(value[i:i+textEnd(value[i:])]))
			}
			i = stop
		case inKey && pairStart.MatchString(value[i:]):
			i += len(pairStart.FindString(value[i:]))
			inKey = false
		case c == ':':
			i++
		default:
			end := i + textEnd(value[i:])
			if text := strings.TrimSpace(value[i:end]); isFlowTrap(text) {
				return i, needsQuotes(text)
			}
			i = max(end, i+1)
		}
	}
	if line := nextLine(next); line == "" || listLine.MatchString(line) {
		return 0, fmt.Sprintf("the %c has no closing bracket", value[0])
	}
	return 0, ""
}

func needsQuotes(text string) string { return "the text needs quotes: " + quote(text) }

// textEnd returns where a text inside { } or [ ] was meant to end: at a comma or
// a closing bracket that it did not open.
func textEnd(s string) int {
	open := 0
	for i := range len(s) {
		switch s[i] {
		case '{', '[':
			open++
		case '}', ']':
			if open == 0 {
				return i
			}
			open--
		case ',':
			if open == 0 {
				return i
			}
		}
	}
	return len(s)
}

func isFlowTrap(text string) bool {
	return text != "" && (strings.ContainsAny(text, "?[]{}") || strings.ContainsAny(text[:1], "@`%*&!|>") ||
		strings.HasPrefix(text, "- ") || strings.Contains(text, ": ") || strings.Contains(text, " #") || strings.HasSuffix(text, ":"))
}
