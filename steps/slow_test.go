package steps

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// slowFiles are files of about size bytes that make one part of the check work
// hard.
func slowFiles(size int) map[string]string {
	const step = "steps:\n  - fill: textbox\n    value: "
	many := func(n int, format string) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, format, i)
		}
		return b.String()
	}
	fill := func(before, unit, after string) string {
		return before + strings.Repeat(unit, (size-len(before)-len(after))/len(unit)) + after
	}
	inputs := "inputs: [" + many(1000, "averyverylongname%05d,") + "]\n"
	saved := many(499, "  - read: status\n    save_as: saved%05d\n")
	// Each frame asks for a name near one of 1000 long ones.
	names := "inputs: [" + many(1000, strings.Repeat("a", 50)+"%05d,") + "]\nsteps:\n"
	frames := strings.Repeat("{label: \"{{"+strings.Repeat("zq", 27)+"}}\"},", min(maxItems, size/100))
	files := map[string]string{
		"names in frames":        names + "  - click: button\n    frame: [" + frames + "]\n",
		"frames of a bad step":   fill(names, "  - expect: Page\n    frame: ["+frames+"]\n", ""),
		"different names":        step + "\"" + many(size/12, "{{n%d}}") + "\"\n",
		"names in steps":         names + strings.Repeat("  - goto: \"{{"+strings.Repeat("zq", 27)+"}}\"\n", 1000),
		"too many inputs":        "inputs: [" + many(size/14, "inp%05d,") + "]\nsteps:\n  - goto: https://a.example\n",
		"unknown inputs":         inputs + "steps:\n" + many(1000, "  - goto: \"{{zq%dzqzqzqzqzqzqzqzq}}\"\n"),
		"inputs in one value":    fill(inputs+step+"\"", "{{averyverylongname00999}}", "\"\n"),
		"long inputs":            "inputs: [" + strings.Repeat("a"+strings.Repeat("b", size/1100)+",", 1000) + "]\nsteps:\n" + many(100, "  - goto: \"{{zq%d}}\"\n"),
		"saved values":           fill("steps:\n"+saved+"  - fill: textbox\n    value: \"", "{{steps.saved00498}}", "\"\n"),
		"too many steps":         fill("steps:\n", "  - tap: a\n", ""),
		"unknown keys":           "steps:\n  - click: button\n" + many(size/18, "    k%05d: a\n"),
		"unknown keys at top":    many(size/14, "k%05d: a\n"),
		"bad list":               fill("steps:\n  - upload: button\n    files: [", "/,", "]\n"),
		"bad frames":             fill("steps:\n  - click: button\n    frame: [", "a,", "]\n"),
		"comments after a value": fill("steps:\n  - fill: textbox\n    value: a", "\n      b", " # c\n"),
		"lines without an end":   fill(step+"\"a\n", "\n", "  - a: 'it's'\n"),
		"open quotes":            fill("steps:\n", "  - fill: \"x\n", ""),
		"open braces":            fill("steps:\n", "  - fill: {text: a\n", ""),
		"braces":                 fill(step, "{text: ", ""),
		"escapes":                fill(step+"\"", `\x41`, "\" b\n"),
		"pattern":                fill("steps:\n  - expect: status\n    matches: '", "(a[b]*)+", "'\n"),
		"patterns of read":       fill("steps:\n", "  - read: status\n    save_as: x\n    matches: '("+strings.Repeat("a{1000}", 100)+")'\n", ""),
		"long words":             "steps:\n  - " + strings.Repeat("a", size/2) + ": " + strings.Repeat("b", size/3) + "\n",
		"JSON steps":             `{"steps":[` + strings.Repeat(`{"tap":1},`, size/11) + `{}]}`,
		"JSON keys":              `{"steps":[{"click":"button"` + many(size/15, `,"k%05d":""`) + `}]}`,
		"JSON lists":             fill(`{"steps":`, "[", ""),
	}
	for _, unit := range []string{
		"[", "{", "{{", "- ", "a: ", "a:\n", "- a: b\n", "  - click: button\n", "'", "\"", "? ", "#", "\t", "a", "{a,",
		"[a,", "&a ", "!a ", "|\n", "\r", "-\n", "a: [b?\n", "a: b?, ", "[a]: ", " #",
	} {
		files["repeated "+unit] = fill("steps:\n", unit, "")
		files["in a value "+unit] = fill(step, unit, "")
	}
	return files
}

// A file comes from a customer, and nothing can stop Parse. The race detector
// makes the YAML parser about 50 times slower, so it gets smaller files, and a
// limit that finds only work that grows with the square of the size.
func TestParseTimeIsBounded(t *testing.T) {
	size, limit := maxFileBytes, time.Second
	if raceDetector {
		size, limit = size/16, 10*limit
	}
	for name, source := range slowFiles(size) {
		if len(source) > maxFileBytes {
			t.Fatalf("%s has %d bytes", name, len(source))
		}
		start := cpuTime()
		_, err := Parse([]byte(source))
		if d := cpuTime() - start; d > limit {
			t.Errorf("%s: %v", name, d)
		}
		if err != nil && len(err.Error()) > 1100*maxProblems {
			t.Errorf("%s: the error has %d bytes", name, len(err.Error()))
		}
		if problems, ok := errors.AsType[Problems](err); ok && len(problems) > maxProblems {
			t.Errorf("%s: %d problems", name, len(problems))
		}
	}
}

// 128,000 different names took 18 seconds, in Run too, which looked at its context only
// afterwards.
func TestManyNames(t *testing.T) {
	list := func(n int) *Script {
		s := &Script{}
		for i := 0; i < n; i += 200 {
			value := ""
			for j := range 200 {
				value += fmt.Sprintf("{{n%d}}", i+j)
			}
			s.Steps = append(s.Steps, Step{Fill: &Target{Role: "textbox"}, Value: &value})
		}
		return s
	}
	start := cpuTime()
	names := list(128_000).References()
	if d := cpuTime() - start; len(names) != 128_000 || d > time.Second {
		t.Errorf("%d names after %v", len(names), d)
	}
	const why = "steps[5].value: the file has more than 1000 different names in {{ }}"
	if err := list(1200).Validate(); err == nil || err.Error() != why {
		t.Errorf("got %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	_, err := run(ctx, newFake(), list(maxItems), Options{Resolve: func(string) (string, bool, error) {
		calls++
		cancel()
		return "a", true, nil
	}})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Errorf("%v after %d names", err, calls)
	}
}

func TestListsHaveALimit(t *testing.T) {
	click := func(n int) string { return "steps:\n" + strings.Repeat("  - click: button\n", n) }
	inputs := func(n int) string {
		return "inputs: [a" + strings.Repeat(", a", n-1) + "]\nsteps:\n  - click: button\n"
	}
	mustParse(t, click(maxItems))
	_, stepsErr := Parse([]byte(click(maxItems + 1)))
	_, inputsErr := Parse([]byte(inputs(maxItems + 1)))
	if stepsErr == nil || stepsErr.Error() != "2:3: the list has 1001 entries, the limit is 1000" {
		t.Errorf("steps: %v", stepsErr)
	}
	if inputsErr == nil || inputsErr.Error() != "1:9: the list has 1001 entries, the limit is 1000" {
		t.Errorf("inputs: %v", inputsErr)
	}
	step := Step{Click: &Target{Role: "button"}}
	for _, s := range []*Script{
		{Steps: slices.Repeat([]Step{step}, maxItems+1)},
		{Steps: []Step{step}, Inputs: slices.Repeat([]string{"a"}, maxItems+1)},
		{Steps: []Step{{Click: step.Click, Frame: slices.Repeat(Frames{{Role: "button"}}, maxItems+1)}}},
	} {
		if err := s.Validate(); err == nil || !strings.HasSuffix(err.Error(), "the list has 1001 entries, the limit is 1000") || strings.Contains(err.Error(), "\n") {
			t.Errorf("Validate: %v", err)
		}
	}
}
