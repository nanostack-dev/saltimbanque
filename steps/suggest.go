package steps

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/typo"
)

// unknownError says that a word is not known and what to write instead. words
// holds the names that other tools use.
func unknownError(what, got string, known []string, words map[string]string) error {
	msg := fmt.Sprintf("unknown %s %s", what, quote(got))
	if advice := translate(got, known, words); advice != "" {
		return errors.New(msg + advice)
	}
	if best := closest(got, known); best != "" {
		return errors.New(msg + ", did you mean " + best + "?")
	}
	if len(known) > 0 && len(known) <= 20 {
		return errors.New(msg + ", use one of " + strings.Join(known, ", "))
	}
	return errors.New(msg)
}

// translate looks a word up in one of the tables of words.go.
func translate(got string, known []string, words map[string]string) string {
	for advice := range strings.SplitSeq(words[bare(got)], "|") {
		if strings.HasPrefix(advice, "there is no ") {
			return ": " + advice
		}
		if end := strings.IndexAny(advice+" ", " :,"); slices.Contains(known, advice[:end]) {
			return ", did you mean " + advice + "?"
		}
	}
	return ""
}

var separators = strings.NewReplacer("_", "", "-", "", " ", "")

// bare removes what differs between double_click, double-click and doubleClick.
func bare(word string) string {
	word = separators.Replace(strings.ToLower(word))
	for _, prefix := range []string{"getallby", "findby", "findallby", "queryby", "queryallby"} {
		if rest, ok := strings.CutPrefix(word, prefix); ok {
			return "getby" + rest
		}
	}
	return word
}

func closest(got string, known []string) string { return typo.Nearest(got, known, bare) }
