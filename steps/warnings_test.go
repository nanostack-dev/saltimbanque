package steps

import (
	"fmt"
	"strings"
	"testing"
)

// The lines are those of the file, from 1, where "steps:" is the first.
func TestWarnings(t *testing.T) {
	const open = "  - goto: https://shop.example\n"
	for name, tt := range map[string]struct {
		steps string
		want  string
	}{
		"count right after goto":        {open + "  - expect: {text: Not found}\n    count: 0\n", "4:12 steps[1].count"},
		"hidden right after goto":       {open + "  - expect: alert\n    state: hidden\n", "4:12 steps[1].state"},
		"only the first":                {open + "  - expect: alert\n    state: hidden\n  - expect: link\n    count: 0\n", "4:12 steps[1].state"},
		"address and picture in front":  {open + "  - expect: page\n    url: https://shop.example\n  - screenshot: a\n  - expect: alert\n    count: 0\n", "7:12 steps[3].count"},
		"a click that may not happen":   {open + "  - click: button\n    optional: true\n    timeout_ms: 100\n  - expect: alert\n    count: 0\n", "7:12 steps[2].count"},
		"again after the next goto":     {open + "  - expect: heading\n" + open + "  - expect: alert\n    count: 0\n", "6:12 steps[3].count"},
		"after a step back":             {open + "  - expect: heading\n  - go: back\n  - expect: alert\n    count: 0\n", "6:12 steps[3].count"},
		"something is there first":      {open + "  - expect: heading\n  - expect: alert\n    count: 0\n", ""},
		"after a click":                 {open + "  - click: button\n  - expect: alert\n    count: 0\n", ""},
		"without goto":                  {"  - expect: alert\n    count: 0\n", ""},
		"a count of more":               {open + "  - expect: listitem\n    count: 2\n", ""},
		"another page":                  {open + "  - click: link\n    opens: receipt\n" + open + "  - expect: alert\n    page: receipt\n    count: 0\n", ""},
		"the accessible content before": {open + "  - expect: page\n    aria: '- heading'\n  - expect: alert\n    count: 0\n", ""},
	} {
		file := []byte("steps:\n" + tt.steps)
		var got []string
		for _, w := range Warnings(file) {
			got = append(got, fmt.Sprintf("%d:%d %s", w.Line, w.Column, w.Path))
			if !strings.Contains(w.Message, "still empty") {
				t.Errorf("%s: %q", name, w.Message)
			}
		}
		if strings.Join(got, "\n") != tt.want {
			t.Errorf("%s: got %q, want %q", name, got, tt.want)
		}
		script, err := Parse(file)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if built := script.Warnings(); len(built) != len(got) || len(built) > 0 && built[0].Line != 0 {
			t.Errorf("%s: a script without a file gives %v", name, built)
		}
	}
	if got := Warnings([]byte("steps:\n  - tap: x\n")); got != nil {
		t.Errorf("a file with a mistake: %v", got)
	}
}
