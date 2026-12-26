package redact

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestAcross(t *testing.T) {
	var s Set
	if found, err := s.Across(t.Context(), []string{"a", ""}); err != nil || slices.Contains(found, true) || s.Reach() != 0 || s.Piece("1") {
		t.Errorf("without a secret: %v, %v", found, err)
	}
	if !s.Add("4812 77") || s.Add("4812 77") || s.Add(" ") {
		t.Error("Add does not tell what is new")
	}
	for _, c := range []struct {
		texts []string
		want  []bool
	}{
		{[]string{"4", "8", "1", "2", "7", "7"}, []bool{true, true, true, true, true, true}},
		{[]string{"code", " 48\n", "", "127", "7 and more", "x"}, []bool{false, true, false, true, true, false}},
		{[]string{"your code is 4812 77", "or not"}, []bool{true, false}},
		{[]string{"4", "8", "1", "3", "7", "7"}, []bool{false, false, false, false, false, false}},
		{[]string{"%34%38", "%31%32", "&#55;7"}, []bool{true, true, true}},
	} {
		found, err := s.Across(t.Context(), c.texts)
		if err != nil || !slices.Equal(found, c.want) {
			t.Errorf("%q: %v, %v", c.texts, found, err)
		}
	}
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Across(over, []string{"4"}); !errors.Is(err, context.Canceled) {
		t.Errorf("without time: %v", err)
	}
	if !s.Piece("4") || s.Piece("48") || s.Piece("3") || s.Reach() != 6*longestEscape {
		t.Error("the pieces, or how far they are apart")
	}
}

func TestFragment(t *testing.T) {
	var s Set
	s.Add("Correct horse")
	for text, want := range map[string]bool{"hor": true, "RRECT HO": true, "horses": false, "": false, " ": false} {
		if got := s.Fragment(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}
