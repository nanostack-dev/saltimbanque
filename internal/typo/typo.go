// Package typo finds the known word that somebody meant to write.
package typo

import "strings"

// Longer words get no suggestion, so that a file cannot make the search slow.
const maxWord = 60

// Nearest returns the known word that is a few typing errors away from got, or nothing. bare
// removes from a word what does not count, such as case and spaces.
func Nearest(got string, known []string, bare func(string) string) string {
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
