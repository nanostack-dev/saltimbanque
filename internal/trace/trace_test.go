package trace

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/redact"
)

func record(t *testing.T) *Recording {
	t.Helper()
	r, err := New(t.TempDir(), Start{})
	if err == nil {
		err = r.Begin("one")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Remove() })
	return r
}

// files writes the part and returns what is in the zip.
func files(t *testing.T, r *Recording, e Extra) map[string]string {
	t.Helper()
	var b bytes.Buffer
	if err := r.WriteZip(t.Context(), &b, e); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range z.File {
		in, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		if _, twice := out[f.Name]; twice {
			t.Errorf("%s is there twice", f.Name)
		}
		out[f.Name] = string(text)
	}
	return out
}

func secrets(texts ...string) *redact.Set {
	s := &redact.Set{}
	for _, text := range texts {
		s.Add(text)
	}
	return s
}

func TestLostEventIsAnError(t *testing.T) {
	r := record(t)
	_ = r.part.file.Close()
	for range 1000 { // until the buffer is full
		r.Before(Before{Title: "click"})
	}
	if err := r.WriteZip(t.Context(), io.Discard, Extra{}); !errors.Is(err, os.ErrClosed) {
		t.Errorf("got %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(r.dir, "part-*")); len(left) > 0 {
		t.Errorf("%v is still there", left)
	}
}

func TestCleanLine(t *testing.T) {
	line := `{"type":"before","callId":"call@1","pageId":"page@1","time":1012.125,"title":"a \"secret\" before 1","params":{"pageId":"page@1","type":"secret","list":["secret",7,null,true]}}`
	got, err := cleanLine(t.Context(), []byte(line), secrets(`"secret"`, "secret", "before", "1"))
	want := `{"callId":"call@1","pageId":"page@1","params":{"list":["***",7,null,true],"pageId":"page@1","type":"***"},"time":1012.125,"title":"a *** *** ***","type":"before"}` + "\n"
	if string(got) != want || err != nil {
		t.Errorf("got %s, %v", got, err)
	}
}

// A part has what came since Begin, and only the ends of what has begun in it.
func TestParts(t *testing.T) {
	r := record(t)
	r.Before(Before{Call: "call@1"})
	if err := r.Begin("two"); err != nil {
		t.Fatal(err)
	}
	r.After(After{Call: "call@1"})
	r.Input(Input{Call: "call@1"})
	r.Before(Before{Call: "call@2"})
	r.After(After{Call: "call@2"})
	r.Log(Log{Call: "call@2", Message: "late"})
	events := files(t, r, Extra{})["trace.trace"]
	if strings.Contains(events, "call@1") || strings.Contains(events, "late") || strings.Count(events, "\n") != 3 || !strings.Contains(events, `"title":"two"`) {
		t.Errorf("got %s", events)
	}
	r.Before(Before{Call: "call@3"})
	r.Film(Frame{Page: "page@1"}, []byte("x"), 0)
	if r.Recording() || r.Has("call@3") {
		t.Error("something is recorded between two parts")
	}
	if err := r.WriteZip(t.Context(), io.Discard, Extra{}); err == nil {
		t.Error("a part is written twice")
	}
	if left, _ := filepath.Glob(filepath.Join(r.dir, "part-*")); len(left) > 0 {
		t.Errorf("%v is still there", left)
	}
}

func TestPicturesGoWithASecret(t *testing.T) {
	r := record(t)
	r.Film(Frame{Page: "page@1"}, []byte("first"), 0)
	r.Picture(Shown{Call: "call@1", Phase: AtEnd}, []byte("second"), 0)
	r.DropPictures()
	r.Film(Frame{Page: "page@1"}, []byte("late"), 0) // it was taken before
	r.Film(Frame{Page: "page@1"}, []byte("covered"), r.Drops())
	got := files(t, r, Extra{Clean: secrets("x")})
	if got["screencast/page@1-2.jpeg"] != "covered" || len(got) != 3 || strings.Count(got["trace.trace"], `"file"`) != 1 {
		t.Errorf("got %q", got)
	}
}

func TestSources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a_test.go")
	if err := os.WriteFile(path, []byte("package a // hunter2"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := files(t, record(t), Extra{Sources: []string{path, path + "gone"}, Clean: secrets("hunter2")})
	if got[SourceName(path)] != "package a // ***" {
		t.Errorf("got %q", got)
	}
}

// shoot adds a snapshot of the main frame.
func shoot(r *Recording, html string, css ...string) {
	s := Snapshot{Frame: "frame@1", HTML: json.RawMessage(html), Viewport: json.RawMessage(`{}`), Overrides: []Override{}}
	for _, text := range css {
		s.Overrides = append(s.Overrides, Override{URL: "https://a.test/a.css", CSS: text})
	}
	r.DOM(s)
}

func TestSnapshotsHoldNoSecret(t *testing.T) {
	r := record(t)
	// A code that is typed into a field for each digit. No snapshot but the last has it, and
	// that one refers to the others.
	shoot(r, `["HTML",{"title":"hunter2"},["INPUT",{"__playwright_value_":"4"}],["INPUT",{"value":"","__playwright_value_":""}]]`)
	shoot(r, `["HTML",{},[[1,0]],["INPUT",{"value":"812","__playwright_value_":"812"}]]`)
	// A text in pieces, of which the first one was there long before.
	shoot(r, `["HTML",{},["P",{},"your pass: hun"],["STYLE",{},"p { color: red }"],"rest"]`)
	shoot(r, `["HTML",{},[[1,1]],["B",{},["WBR"]],["TEMPLATE",{},"te\nr2"],[[1,3]],"and 4 8"]`, ".hunter2 { }")
	files := files(t, r, Extra{Clean: secrets("hunter2", "4812")})
	var html []string
	for line := range strings.Lines(files["trace.trace"]) {
		var e struct {
			Snapshot struct {
				HTML json.RawMessage
			}
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		if e.Snapshot.HTML != nil {
			html = append(html, string(e.Snapshot.HTML))
		}
	}
	want := []string{
		`["HTML",{"title":"***"},["INPUT",{"__playwright_value_":"***"}],["INPUT",{"__playwright_value_":"","value":""}]]`,
		`["HTML",{},[[1,0]],["INPUT",{"__playwright_value_":"***","value":"***"}]]`,
		`["HTML",{},["P",{},"***"],["STYLE",{},"p { color: red }"],"rest"]`,
		`["HTML",{},[[1,1]],["B",{},["WBR"]],["TEMPLATE",{},"***"],[[1,3]],"and 4 8"]`,
	}
	if got := strings.Join(html, "\n"); got != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}
	for name, text := range files {
		if strings.Contains(text, "hunter2") {
			t.Errorf("%s has %s", name, text)
		}
	}
}

// The script of the snapshots runs beside those of the page, which can change its answers.
func TestSnapshotsThatMakeNoSense(t *testing.T) {
	r := record(t)
	bomb := `["HTML",{},"boom","boom"]`
	shoot(r, bomb)
	for range 40 { // each one is twice as large as the one before
		shoot(r, `["HTML",{},[[1,`+"2"+`]],[[1,2]],"a"]`)
	}
	for _, html := range []string{`7`, `[]`, `[["a"]]`, `[[1]]`, `[[90,0]]`, `[[0,5]]`, `[[1.5,0]]`, `["P","text"]`, `["P",{},null]`, `null`} {
		shoot(r, html)
	}
	events := files(t, r, Extra{Clean: secrets("boom")})["trace.trace"]
	if n := strings.Count(events, "\n"); n != 52 || strings.Contains(events, "boom") {
		t.Errorf("%d events", n)
	}
	if !strings.HasSuffix(strings.TrimSpace(events), `}`) || strings.Count(events, `"html":["HTML"]`) < 10 {
		t.Errorf("got %s", events[len(events)-2000:])
	}
}

func TestAriaHoldsNoSecret(t *testing.T) {
	r := record(t)
	r.Aria(Shown{Call: "call@1", Phase: AtEnd}, []byte(`[{"role":"heading","name":"hun"},"ter2",{"role":"link","url":"/?q=hunter2","children":["it is hunter2",{"role":"img","name":"b","box":{"x":1.5}}]}]`))
	got := files(t, r, Extra{Clean: secrets("hunter2")})["aria/call@1-after.json"]
	want := `[{"name":"***","role":"heading"},"***",{"children":["***",{"box":{"x":1.5},"name":"b","role":"img"}],"role":"link","url":"/?q=***"}]` + "\n"
	if got != want {
		t.Errorf("got %s", got)
	}
}

func TestZipWithoutTime(t *testing.T) {
	r := record(t)
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.WriteZip(over, io.Discard, Extra{}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}
