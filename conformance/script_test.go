package conformance

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// script is one case of testdata/cases.
type script struct {
	id    string
	title string
	file  string
	lines []statement
}

// statement is one command with its block, if it has one.
type statement struct {
	number int
	text   string
	block  string
	// hasBlock tells an empty block from no block.
	hasBlock bool
}

func (s statement) uses(word string) bool {
	return strings.HasPrefix(strings.TrimSpace(s.text), word+" ") || strings.Contains("\n"+squeeze(s.block), "\n"+word+" ")
}

// squeeze removes the indentation of every line.
func squeeze(block string) string {
	lines := strings.Split(block, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return strings.Join(lines, "\n")
}

func loadScripts(tb testing.TB) []script {
	tb.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "cases", "*.txt"))
	if err != nil || len(files) == 0 {
		tb.Fatalf("no case files: %v", err)
	}
	var all []script
	seen := map[string]string{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			tb.Fatal(err)
		}
		cases, err := parseFile(string(data))
		if err != nil {
			tb.Fatalf("%s: %v", file, err)
		}
		for _, c := range cases {
			c.file = file
			if other, ok := seen[c.id]; ok {
				tb.Fatalf("%s is in %s and in %s", c.id, other, file)
			}
			seen[c.id] = file
			all = append(all, c)
		}
	}
	return all
}

var headLine = regexp.MustCompile(`^=== ([A-Z]+-\d+) P\d (.+)$`)

func parseFile(text string) ([]script, error) {
	var cases []script
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	start := -1
	flush := func(end int) error {
		if start < 0 {
			return nil
		}
		head := headLine.FindStringSubmatch(lines[start])
		if head == nil {
			return fmt.Errorf("line %d: want === ID P0 title", start+1)
		}
		statements, err := parseLines(lines[start+1:end], start+2)
		if err != nil {
			return err
		}
		cases = append(cases, script{id: head[1], title: head[2], lines: statements})
		return nil
	}
	for i, line := range lines {
		if !strings.HasPrefix(line, "=== ") {
			continue
		}
		if err := flush(i); err != nil {
			return nil, err
		}
		start = i
	}
	return cases, flush(len(lines))
}

var blockStart = regexp.MustCompile(` (<<+)$`)

func parseLines(lines []string, first int) ([]statement, error) {
	var out []statement
	for i := 0; i < len(lines); i++ {
		text := strings.TrimSpace(lines[i])
		if text == "" || strings.HasPrefix(text, "#") && !strings.HasPrefix(text, "#!") {
			continue
		}
		s := statement{number: first + i, text: text}
		if m := blockStart.FindStringSubmatch(text); m != nil {
			end := strings.Repeat(">", len(m[1]))
			n := slices.IndexFunc(lines[i+1:], func(l string) bool { return strings.TrimSpace(l) == end })
			if n < 0 {
				return nil, fmt.Errorf("line %d: no %s for this block", s.number, end)
			}
			s.text = strings.TrimSpace(strings.TrimSuffix(text, m[1]))
			s.block = strings.Join(lines[i+1:i+1+n], "\n")
			s.hasBlock = true
			i += n + 1
		}
		out = append(out, s)
	}
	return out, nil
}

// args reads the words of one command from left to right.
type args struct {
	text     string
	block    string
	hasBlock bool
}

func (a *args) empty() bool { return a.text == "" && !a.hasBlock }

// next cuts one word: it ends at a space outside quotes and brackets.
func (a *args) next() string {
	depth, quote := 0, byte(0)
	for i := 0; i < len(a.text); i++ {
		c := a.text[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		case c == ' ' && depth <= 0:
			word := a.text[:i]
			a.text = strings.TrimSpace(a.text[i:])
			return word
		}
	}
	word := a.text
	a.text = ""
	return word
}

// rest takes everything that is left as one text, the block included.
func (a *args) rest() string {
	text := a.text
	if a.hasBlock {
		text = strings.TrimSpace(text + "\n" + a.block)
	}
	*a = args{}
	return text
}

// option takes the value of an option that comes before a script, or nil.
func (a *args) option(name string) any {
	if !strings.HasPrefix(a.text, name+"=") {
		return nil
	}
	return parseJSON(strings.TrimPrefix(a.next(), name+"="))
}

var optionWord = regexp.MustCompile(`^([a-z]+)=(?s:(.*))$`)

// options takes the key=value and plain words that are left.
func (a *args) options() options {
	o := options{}
	for a.text != "" {
		word := a.next()
		if m := optionWord.FindStringSubmatch(word); m != nil {
			o = append(o, option{m[1], unquote(m[2])})
			continue
		}
		o = append(o, option{unquote(word), ""})
	}
	return o
}

type option struct{ key, value string }

type options []option

func (o options) has(key string) bool {
	return slices.ContainsFunc(o, func(p option) bool { return p.key == key })
}

func (o options) get(key string) string {
	for _, p := range o {
		if p.key == key {
			return p.value
		}
	}
	return ""
}

func (o options) duration(key string) time.Duration {
	if !o.has(key) {
		return 0
	}
	d, err := time.ParseDuration(o.get(key))
	check(err)
	return d
}

// only rejects keys that the command does not know, so a typo cannot turn a
// test into nothing.
func (o options) only(keys ...string) options {
	for _, p := range o {
		if !slices.Contains(keys, p.key) {
			failf("unknown option %q, want one of %q", p.key, keys)
		}
	}
	return o
}

// unquote reads "..." as JSON and '...' or `...` as they are.
func unquote(word string) string {
	if len(word) < 2 || word[0] != word[len(word)-1] {
		return word
	}
	switch word[0] {
	case '"':
		var s string
		check(json.Unmarshal([]byte(word), &s))
		return s
	case '\'', '`':
		return word[1 : len(word)-1]
	}
	return word
}

func parseJSON(word string) any {
	var v any
	if err := json.Unmarshal([]byte(word), &v); err != nil {
		failf("%s is not JSON: %v", word, err)
	}
	return v
}

// expand replaces {name} for the names in vars and leaves other braces alone.
func expand(text string, vars map[string]string) string {
	for name, value := range vars {
		text = strings.ReplaceAll(text, "{"+name+"}", value)
	}
	return text
}

// scriptError stops a script. The commands panic with it, because every one of
// them ends the case at the first failure.
type scriptError struct{ err error }

func check(err error) {
	if err != nil {
		panic(scriptError{err})
	}
}

func failf(format string, a ...any) { panic(scriptError{fmt.Errorf(format, a...)}) }

func TestScriptWords(t *testing.T) {
	a := args{text: `getByRole("button", {name: "a b"}) 'x y' [1, 2] text="a \" b" rest of it`}
	want := []string{`getByRole("button", {name: "a b"})`, `'x y'`, `[1, 2]`, `text="a \" b"`}
	for _, w := range want {
		if got := a.next(); got != w {
			t.Errorf("got %s, want %s", got, w)
		}
	}
	if got := a.rest(); got != "rest of it" {
		t.Errorf("rest %q", got)
	}
}

func TestScriptBlocks(t *testing.T) {
	cases, err := parseFile("=== ABC-01 P0 A title\n# note\nrepeat 2 <<\n  eval <<<\n    1\n  >>>\n>>\nwant 1 1\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 1 || cases[0].id != "ABC-01" || len(cases[0].lines) != 2 {
		t.Fatalf("got %+v", cases)
	}
	inner, err := parseLines(strings.Split(cases[0].lines[0].block, "\n"), 1)
	if err != nil || len(inner) != 1 || strings.TrimSpace(inner[0].block) != "1" {
		t.Errorf("inner block: %+v, %v", inner, err)
	}
	if _, err := parseFile("=== ABC-01 P0 T\neval <<\n1\n"); err == nil {
		t.Error("an open block must be an error")
	}
}
