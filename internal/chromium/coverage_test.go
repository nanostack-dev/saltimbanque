package chromium

import (
	"slices"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

func TestUsedParts(t *testing.T) {
	for name, c := range map[string]struct {
		text  string
		rules []usage
		want  []driver.Range
	}{
		"nothing":            {"abcdef", []usage{{Start: 0, End: 6}}, nil},
		"side by side":       {"abcdef", []usage{{Start: 3, End: 6, Used: true}, {Start: 0, End: 3, Used: true}}, []driver.Range{{Start: 0, End: 6}}},
		"one in another":     {"abcdefghij", []usage{{Start: 0, End: 10, Used: true}, {Start: 3, End: 6}}, []driver.Range{{Start: 0, End: 3}, {Start: 6, End: 10}}},
		"both start at once": {"abcdefghij", []usage{{Start: 0, End: 4}, {Start: 0, End: 10, Used: true}}, []driver.Range{{Start: 4, End: 10}}},
		"a bracket":          {"abcdef", []usage{{Start: 0, End: 1, Used: true}}, nil},
		"not ASCII":          {"é😀ab€c", []usage{{Start: 1, End: 4, Used: true}, {Start: 5, End: 7, Used: true}}, []driver.Range{{Start: 2, End: 7}, {Start: 8, End: 12}}},
		"beyond the text":    {"", []usage{{Start: 1, End: 4, Used: true}}, nil},
	} {
		if got := usedParts(c.text, c.rules); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
