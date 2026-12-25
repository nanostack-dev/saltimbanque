package saltimbanque

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestLessonsAreTested keeps AGENTS.md honest: each lesson names a test or a
// conformance case that exists.
func TestLessonsAreTested(t *testing.T) {
	guide, err := os.ReadFile("AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	_, lessons, _ := strings.Cut(string(guide), "\n## Lessons\n")
	lessons, _, _ = strings.Cut(lessons, "\n## ")

	var sources strings.Builder
	err = filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.HasSuffix(path, "_test.go") || strings.HasPrefix(filepath.ToSlash(path), "conformance/testdata/cases/") {
			text, err := os.ReadFile(path)
			sources.Write(text)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	proof := regexp.MustCompile("`(Test\\w+|[A-Z]{3}-\\d\\d)`")
	count := 0
	for line := range strings.Lines(lessons) {
		if !strings.HasPrefix(line, "- ") {
			continue
		}
		count++
		names := proof.FindAllStringSubmatch(line, -1)
		if len(names) == 0 {
			t.Errorf("no test is named in: %s", line)
		}
		for _, name := range names {
			// Some cases are written in Go, where their id is a string.
			defined := regexp.MustCompile(`(?m)^(func |=== )` + name[1] + `\b|"` + name[1] + `"`)
			if !defined.MatchString(sources.String()) {
				t.Errorf("%s does not exist, named in: %s", name[1], line)
			}
		}
	}
	if count == 0 || count > 40 {
		t.Errorf("AGENTS.md has %d lessons, want 1 to 40", count)
	}
}
