package injected

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The exact JSON of the zero value and of a full value of every argument type.
var goldens = []struct {
	name string
	args any
}{
	{"resolve-zero", ResolveArgs{}},
	{"resolve", ResolveArgs{Query: Query{"#a", 3, true, true, Inert(`{"reason":"inert"}`), 1000, 300, true}, IFrame: true}},
	{"target-zero", TargetArgs{}},
	{"target", TargetArgs{States: []string{StateVisible}, Aim: &Aim{Position: &Point{0, 2.5}, Scroll: ScrollAuto, Guard: GuardMouse, Trial: true}, Found: 3}},
	{"target-zero-aim", TargetArgs{Aim: &Aim{}}},
	{"scripts-zero", ScriptsArgs{}},
	{"focus-zero", FocusArgs{}},
	{"id-zero", IDArgs{}},
	{"fill-zero", FillArgs{}},
	{"fill", FillArgs{Value: "<&>\u2028é", Force: true}},
	{"focused-zero", FocusedArgs{}},
	{"filled-zero", FilledArgs{}},
	{"select-zero", SelectArgs{}},
	{"select", SelectArgs{Choices: []Choice{{}, {Label: new("")}, {Value: new("")}, {Index: new(0)}}}},
	{"upload-zero", UploadArgs{}},
	{"files-zero", SetFilesArgs{}},
	{"files", SetFilesArgs{ID: 1, Files: []File{{}, {Name: "a.txt", MIMEType: "text/plain", Base64: []byte("hé"), LastModifiedMS: 5}}}},
	{"hit-test-zero", HitTestArgs{}},
	{"stop-zero", StopArgs{}},
	{"expect-zero", ExpectArgs{}},
	{"expect", ExpectArgs{Expression: "to.have.text", IsNot: true, ExpectedText: []ExpectedText{{}, {String: new("")}, {RegexSource: new("a+"), RegexFlags: "i", MatchSubstring: true, IgnoreCase: true, NormalizeWhiteSpace: true}}, ExpectedNumber: 2, UseInnerText: true, Snapshot: true}},
	{"read-zero", ReadArgs{}},
	{"explain-zero", ExplainArgs{}},
}

func TestArgumentGoldens(t *testing.T) {
	const path = "testdata/arguments.golden"
	var b strings.Builder
	for _, g := range goldens {
		raw, err := json.Marshal(g.args)
		check(t, err)
		b.WriteString(g.name + " " + string(raw) + "\n")
	}
	if os.Getenv("UPDATE_GOLDEN") != "" {
		check(t, os.WriteFile(path, []byte(b.String()), 0o644))
	}
	want, err := os.ReadFile(path)
	check(t, err)
	if b.String() != string(want) {
		t.Errorf("arguments changed. If that is right, run with UPDATE_GOLDEN=1.\ngot:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestNoFieldIsEverOmitted(t *testing.T) {
	var walk func(reflect.Type)
	walk = func(typ reflect.Type) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice:
			walk(typ.Elem())
		case reflect.Struct:
			for f := range typ.Fields() {
				tag := f.Tag.Get("json")
				if !f.Anonymous && (tag == "" || strings.Contains(tag, "omit")) {
					t.Errorf("%s.%s has the tag %q", typ.Name(), f.Name, tag)
				}
				walk(f.Type)
			}
		}
	}
	for _, g := range goldens {
		walk(reflect.TypeOf(g.args))
	}
}

func TestVendoredScriptIsTheRecordedOne(t *testing.T) {
	fields := map[string]string{}
	for line := range strings.Lines(Version()) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		fields[key] = value
	}
	sum := sha256.Sum256([]byte(playwright))
	if got := hex.EncodeToString(sum[:]); got != fields["sha256"] {
		t.Errorf("injected.min.js has sha256 %s, VERSION says %s", got, fields["sha256"])
	}
	if fields["playwright"] != "1.66.1" || len(fields["sha256-original"]) != 64 {
		t.Errorf("VERSION: %v", fields)
	}
	for _, want := range []string{"Copyright (c) Microsoft Corporation", "MODIFIED", "Apache License"} {
		if !strings.Contains(playwright[:600], want) {
			t.Errorf("the notice does not say %q", want)
		}
	}
}

func TestPassesWhenMissing(t *testing.T) {
	text := []ExpectedText{{String: new("a")}}
	for _, c := range []struct {
		args ExpectArgs
		want bool
	}{
		{ExpectArgs{Expression: "to.be.hidden"}, true},
		{ExpectArgs{Expression: "to.be.hidden", IsNot: true}, false},
		{ExpectArgs{Expression: "to.be.visible"}, false},
		{ExpectArgs{Expression: "to.be.visible", IsNot: true}, true},
		{ExpectArgs{Expression: "to.have.text", ExpectedText: text}, false},
		{ExpectArgs{Expression: "to.have.text", ExpectedText: text, IsNot: true}, false},
		{ExpectArgs{Expression: "to.have.count"}, true},
		{ExpectArgs{Expression: "to.have.count", ExpectedNumber: 1}, false},
		{ExpectArgs{Expression: "to.have.count", ExpectedNumber: 1, IsNot: true}, true},
		{ExpectArgs{Expression: "to.have.text.array"}, true},
		{ExpectArgs{Expression: "to.have.text.array", ExpectedText: text}, false},
	} {
		if got := c.args.PassesWhenMissing(); got != c.want {
			t.Errorf("%s not=%v: %v, want %v", c.args.Expression, c.args.IsNot, got, c.want)
		}
	}
}

// One character that is not ASCII makes the browser keep all of the script in two bytes
// for each character: that took 2 ms more for each document.
func TestSourceIsASCII(t *testing.T) {
	for i, r := range Source("chromium", "data-testid") {
		if r > 127 {
			t.Fatalf("%q at %d: write it as an escape", r, i)
		}
	}
}
