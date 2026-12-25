package steps

import (
	"errors"
	"fmt"
	"slices"
	"strings"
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

// Longer words get no suggestion, so that a file cannot make the search slow.
const maxWord = 60

// closest finds the known word that is a few typing errors away from got.
func closest(got string, known []string) string {
	if len(got) > maxWord {
		return ""
	}
	norm := bare(got)
	for _, k := range known {
		if len(k) <= maxWord && bare(k) == norm {
			return k
		}
	}
	best, bestDistance := "", max(1, min(3, (len(norm)+1)/3))+1
	for _, k := range known {
		if len(k)-len(norm) >= bestDistance || len(norm)-len(k) >= bestDistance {
			continue
		}
		if d := distance(norm, strings.ToLower(k)); d < bestDistance {
			best, bestDistance = k, d
		}
	}
	return best
}

// distance counts the single character edits between two words.
func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			cost := 1
			if a[i] == b[j] {
				cost = 0
			}
			next := min(row[j]+1, row[j+1]+1, diagonal+cost)
			diagonal, row[j+1] = row[j+1], next
		}
	}
	return row[len(b)]
}
