package conformance

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
)

// catalogueEntry is one upstream test that matters for saltimbanque.
type catalogueEntry struct {
	ID       string `json:"id"`
	Priority string `json:"priority"`
	Title    string `json:"title"`
	Upstream string `json:"upstream"`
}

// coverage explains what differs from the catalogue.
type coverage struct {
	// NotPorted has the reason why a catalogue case has no test.
	NotPorted map[string]string `json:"not_ported"`
	// Partial says which part of the upstream test a case leaves out.
	Partial map[string]string `json:"partial"`
	// Differences says where saltimbanque must not do what Playwright does.
	Differences map[string]string `json:"differences"`
}

func readJSON[T any](tb testing.TB, path string) T {
	tb.Helper()
	var v T
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &v)
	}
	if err != nil {
		tb.Fatalf("%s: %v", path, err)
	}
	return v
}

func loadCatalogue(tb testing.TB) []catalogueEntry {
	tb.Helper()
	var all []catalogueEntry
	for _, file := range jsonFiles(tb, "testdata", "catalogue") {
		all = append(all, readJSON[[]catalogueEntry](tb, file)...)
	}
	return all
}

func loadCoverage(tb testing.TB) coverage {
	tb.Helper()
	all := coverage{map[string]string{}, map[string]string{}, map[string]string{}}
	for _, file := range jsonFiles(tb, "coverage") {
		c := readJSON[coverage](tb, file)
		add(all.NotPorted, c.NotPorted)
		add(all.Partial, c.Partial)
		add(all.Differences, c.Differences)
	}
	return all
}

func TestCoverage(t *testing.T) {
	scripts := map[string]script{}
	for _, s := range loadScripts(t) {
		scripts[s.id] = s
	}
	known := map[string]bool{}
	c := loadCoverage(t)
	for _, entry := range loadCatalogue(t) {
		if known[entry.ID] {
			t.Errorf("%s is twice in the catalogue", entry.ID)
		}
		known[entry.ID] = true
		_, scripted := scripts[entry.ID]
		_, native := nativeCases[entry.ID]
		_, excused := c.NotPorted[entry.ID]
		switch {
		case !scripted && !native && !excused:
			t.Errorf("%s has no test and no reason in coverage/", entry.ID)
		case (scripted || native) && excused:
			t.Errorf("%s has a test, so coverage/ must not list it", entry.ID)
		}
	}
	for id := range nativeCases {
		if !known[id] {
			t.Errorf("%s is not in the catalogue", id)
		}
	}
	for id := range c.NotPorted {
		if !known[id] {
			t.Errorf("coverage: %s is not in the catalogue", id)
		}
	}
	for id := range c.Partial {
		if _, ok := scripts[id]; !ok && nativeCases[id] == nil {
			t.Errorf("coverage: partial case %s has no test", id)
		}
	}
	for id, s := range scripts {
		differs := false
		for _, line := range s.lines {
			differs = differs || line.uses("saltimbanque") || line.uses("playwright")
		}
		if _, explained := c.Differences[id]; differs != explained {
			t.Errorf("%s: runs different commands in Playwright: %v, explained in coverage/: %v", id, differs, explained)
		}
	}
	for id := range c.Differences {
		if _, ok := scripts[id]; !ok {
			t.Errorf("coverage: difference %s has no test", id)
		}
	}
}

func TestGaps(t *testing.T) {
	scripts := map[string]bool{}
	for _, s := range loadScripts(t) {
		scripts[s.id] = true
	}
	for _, file := range jsonFiles(t, "gaps") {
		for id, reason := range readJSON[map[string]string](t, file) {
			if !scripts[id] || reason == "" {
				t.Errorf("%s: %s is no case, or has no reason", file, id)
			}
		}
	}

	failure := errors.New("it failed")
	if err := judge("", failure); err != failure { //nolint:errorlint // the same error
		t.Errorf("a case that is not in the list: %v", err)
	}
	if err := judge("cannot do it", failure); err != nil {
		t.Errorf("a gap: %v", err)
	}
	if err := judge("cannot do it", nil); err == nil {
		t.Error("a gap that has closed is not reported")
	}
}
