package steps

import (
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const guideFile = "../docs/steps.md"

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// guideSection returns the text below a heading, up to the next one.
func guideSection(t *testing.T, heading string) string {
	t.Helper()
	_, rest, found := strings.Cut(readFile(t, guideFile), "\n## "+heading+"\n")
	if !found {
		t.Fatalf("%s has no section %s", guideFile, heading)
	}
	section, _, _ := strings.Cut(rest, "\n## ")
	return section
}

func TestGuideNamesEveryVerbAndOption(t *testing.T) {
	guide := readFile(t, guideFile)
	for _, name := range slices.Concat(names(scriptFields), names(stepFields), names(targetFields), names(overlayFields), names(pageErrorKeys), states, modifiers) {
		if !strings.Contains(guide, "`"+name) {
			t.Errorf("the guide does not name %s", name)
		}
	}
}

func TestGuideExamplesAreValid(t *testing.T) {
	guide := readFile(t, guideFile)
	blocks := regexp.MustCompile("(?s)```(?:yaml|json)\n(.*?)```").FindAllStringSubmatch(guide, -1)
	if len(blocks) < 10 {
		t.Fatalf("found %d examples", len(blocks))
	}
	for _, block := range blocks {
		if _, err := Parse([]byte(block[1])); err != nil {
			t.Errorf("%v\n%s", err, block[1])
		}
	}
	// Elements and steps inside a sentence or a table.
	guide, _, _ = strings.Cut(guide, "\n## When a text needs quotes\n")
	guide = regexp.MustCompile("(?s)```.*?```").ReplaceAllString(guide, "")
	elements := 0
	for _, m := range regexp.MustCompile("`([^`\n]+)`").FindAllStringSubmatch(guide, -1) {
		code := m[1]
		key, _, isPair := strings.Cut(code, ": ")
		source := ""
		switch {
		case strings.Contains(code, "..."):
		case strings.HasPrefix(code, "{accept"):
			source = "click: button\n    dialog: " + code
		case strings.HasPrefix(code, "{x"):
			source = "click: button\n    position: " + code
		case strings.HasPrefix(code, "{") && isPair, shortForm.MatchString(code):
			source = "click: " + code
		case isVerb(key) && isPair && code != "expect: page":
			source = code
		}
		if source == "" {
			continue
		}
		elements++
		if _, err := Parse([]byte("steps:\n  - " + source + "\n")); err != nil {
			t.Errorf("`%s`: %v", code, err)
		}
	}
	if elements < 25 {
		t.Errorf("found %d elements and steps", elements)
	}
}

func TestGuideShowsTheRealMessages(t *testing.T) {
	rows := regexp.MustCompile("(?m)^\\| `(.*?)` \\| `(.*)` \\|$").FindAllStringSubmatch(guideSection(t, "When a text needs quotes"), -1)
	if len(rows) < 10 {
		t.Fatalf("found %d mistakes", len(rows))
	}
	for _, row := range rows {
		source := "steps:\n  - " + row[1] + "\n"
		if strings.HasPrefix(row[1], "value:") {
			source = "steps:\n  - fill: textbox\n    " + row[1] + "\n"
		}
		_, err := Parse([]byte(source))
		if problems, ok := errors.AsType[Problems](err); !ok || len(problems) != 1 || problems[0].Message != row[2] {
			t.Errorf("%s\n got %v\nwant %s", row[1], err, row[2])
		}
	}
}

// The guide and the messages must agree on what does not exist.
func TestGuideKnowsWhatDoesNotExist(t *testing.T) {
	section := guideSection(t, "What does not exist")
	for _, word := range []string{"wait", "sleep", "scroll", "evaluate", "if", "loop", "reload", "focus"} {
		if !strings.Contains(section, "`"+word+"`") {
			t.Errorf("the guide does not name %s", word)
		}
	}
	for _, row := range regexp.MustCompile("(?m)^\\| (`.*?) \\|").FindAllStringSubmatch(section, -1) {
		for word := range strings.SplitSeq(strings.ReplaceAll(row[1], "`", ""), ", ") {
			_, err := Parse([]byte("steps:\n  - " + word + ": a\n"))
			if err == nil || !strings.Contains(err.Error(), "there is no ") {
				t.Errorf("%s: %v", word, err)
			}
		}
	}
}

// The compiler checks example_test.go, so the documents must show its lines.
func TestGoExamplesCompile(t *testing.T) {
	example := readFile(t, "example_test.go")
	_, block, _ := strings.Cut(readFile(t, guideFile), "```go\n")
	block, _, _ = strings.Cut(block, "```")
	comment := regexp.MustCompile(`(?m)^//\t(\w+, err := .*?)(?:[ \t]*//.*)?$`).FindAllStringSubmatch(readFile(t, "doc.go"), -1)
	lines := strings.Split(strings.TrimSpace(block), "\n")
	for _, m := range comment {
		lines = append(lines, m[1])
	}
	if len(lines) != 8 {
		t.Errorf("found %q", lines)
	}
	for _, line := range lines {
		if !strings.Contains(example, "\t"+line+"\n") {
			t.Errorf("example_test.go does not hold %s", line)
		}
	}
}

// The search for a mistake starts before the line that the YAML parser names. It
// must not stop at correct steps.
func TestMistakeIsFoundBelowValidSteps(t *testing.T) {
	blocks := regexp.MustCompile("(?s)```yaml\n(.*?)```").FindAllStringSubmatch(readFile(t, guideFile), -1)
	sources := []string{shop(t), "steps:\n- click:\n    role: button\n    name: Save\n  within:\n    css: |\n      a: b: 'c'd\n- fill: textbox\n  value: >-\n    x: y: z\n  name: 'a\n    b' # c\n"}
	for _, block := range blocks {
		sources = append(sources, block[1])
	}
	for _, source := range sources {
		mustParse(t, source)
		dash := source[strings.LastIndex(source, "\n- ")+1:]
		lead := "  "
		if strings.HasPrefix(dash, "- ") {
			lead = ""
		}
		_, err := Parse([]byte(source + lead + "- click: {text: Ready?}\n"))
		problems, _ := errors.AsType[Problems](err)
		if len(problems) != 1 || problems[0].Line != strings.Count(source, "\n")+1 || problems[0].Message != `the text needs quotes: "Ready?"` {
			t.Errorf("got %v\n%s", err, source)
		}
	}
}
