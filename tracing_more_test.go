package saltimbanque

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"image"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
	"github.com/nanostack-dev/saltimbanque/internal/trace"
)

// stopTrace writes the trace and returns its files.
func stopTrace(t *testing.T, p *Page) map[string]string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "trace.zip")
	do(t, p.Context().Tracing().Stop(testContext(t), path))
	return traceFiles(t, path)
}

func traceFiles(t *testing.T, path string) map[string]string {
	t.Helper()
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	files := map[string]string{}
	for _, f := range z.File {
		in, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(text)
	}
	return files
}

// eventsOf returns the events of one type.
func eventsOf(t *testing.T, files map[string]string, kind string) (list []map[string]any) {
	t.Helper()
	for line := range strings.Lines(files["trace.trace"]) {
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		if e["type"] == kind {
			list = append(list, e)
		}
	}
	return list
}

// No file of a trace has a secret, whatever way it took: typed into a field for each digit, cut
// by an element, shown before anybody knew that it is one, sent, answered, logged or thrown.
func TestTraceHoldsNoSecret(t *testing.T) {
	t.Parallel()
	const code, pass = "481516", "correct horse"
	s := startServer(t)
	s.Handle("/api", testserver.Route{Body: `{"token":"correct horse"}`, Header: map[string]string{"Content-Type": "application/json", "Set-Cookie": "k=correct%20horse"}})
	s.Handle("/look.css", testserver.Route{Body: `b::after { content: "correct horse" }`, Header: map[string]string{"Content-Type": "text/css"}})
	for _, early := range []bool{true, false} {
		t.Run(map[bool]string{true: "known before", false: "known later"}[early], func(t *testing.T) {
			p := openPage(t)
			ctx, c := testContext(t), p.Context()
			if early {
				c.AddSecrets(pass)
			}
			do(t, c.Tracing().Start(ctx, TraceTitle("a correct horse"), TraceSnapshots("dom", "aria", "screen"), TraceSources()))
			end := c.Tracing().Group("log in with correct horse")
			openAt(t, p, s.Prefix+"/empty.html?q=correct%20horse")
			content(t, p, `<link rel=stylesheet href="/look.css"><p title="correct horse">cor<wbr>rect <b>hor</b>se</p><div id=host></div>
				<input maxlength=1><input maxlength=1><input maxlength=1><input maxlength=1><input maxlength=1><input maxlength=1><textarea></textarea><iframe srcdoc="<i>correct horse</i>"></iframe>
				<script>
					const fields = [...document.querySelectorAll('input')];
					fields.forEach((f, i) => f.addEventListener('input', () => fields[i + 1]?.focus()));
					host.attachShadow({ mode: 'open' }).innerHTML = '<u>correct horse</u>';
				</script>`)
			do(t, p.Locator("input").First().PressSequentially(ctx, code, Secret()))
			do(t, p.Locator("textarea").Fill(ctx, pass, Secret()))
			do(t, p.Evaluate(ctx, `async () => {
				console.log('it is correct horse');
				setTimeout(() => { throw new Error('no correct horse') });
				document.styleSheets[0].insertRule('i::after { content: "correct horse" }');
				await (await fetch('/api', { method: 'POST', body: 'correct horse' })).text();
			}`, nil))
			_, err := p.Dialog(ctx, func(ctx context.Context) error { return p.Evaluate(ctx, `confirm('correct horse')`, nil) }, func(d *Dialog) error { return d.Accept() })
			do(t, err)
			short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
			defer cancel()
			_ = p.GetByText(pass + "!").Click(short)
			end()
			files := stopTrace(t, p)
			for name, text := range files {
				if ext := filepath.Ext(name); ext == ".jpeg" || ext == ".png" {
					continue
				}
				if strings.HasPrefix(name, "src/") {
					if strings.Contains(text, pass) {
						t.Errorf("%s has the password", name)
					}
					continue
				}
				for _, secret := range []string{pass, "correct%20horse", code, "hor", "4", "81"} {
					if name == "trace.network" && len(secret) < 4 || len(secret) < 3 && !strings.Contains(text, `value_":"`+secret) {
						continue // times and sizes have them too
					}
					if i := strings.Index(text, secret); i >= 0 {
						t.Errorf("%s has %q: %s", name, secret, text[max(0, i-200):min(len(text), i+100)])
					}
				}
			}
			if n := len(eventsOf(t, files, "frame-snapshot")); n < 10 {
				t.Errorf("%d snapshots", n)
			}
			// The film goes on with covered pictures.
			drawn := eventsOf(t, files, "screencast-frame")
			if len(drawn) == 0 || len(eventsOf(t, files, "screenshot")) == 0 {
				t.Error("no pictures")
			}
			for _, e := range drawn {
				if files[e["file"].(string)] == "" {
					t.Errorf("%v is not there", e["file"])
				}
			}
		})
	}
}

// A picture that was taken before the context knew the secret does not stay.
func TestTraceDropsPicturesWithASecret(t *testing.T) {
	p := openPage(t)
	ctx, c := testContext(t), p.Context()
	do(t, c.Tracing().Start(ctx, TraceSnapshots("screen")))
	content(t, p, `<h1>hunter2</h1>`)
	eventually(t, "the film has a picture beside the two of the action", func() bool {
		list, _ := filepath.Glob(filepath.Join(processOf(c.browser).downloads, "trace-*", "part-*", "*"))
		return len(list) > 3 // the events are a file too
	})
	c.AddSecrets("hunter2")
	do(t, p.Locator("h1").Hover(ctx))
	files := stopTrace(t, p)
	for _, e := range slices.Concat(eventsOf(t, files, "screenshot"), eventsOf(t, files, "screencast-frame")) {
		if call := e["callId"]; e["type"] == "screenshot" && call != "call@2" {
			t.Errorf("a picture of %v is there", call)
		}
		img, _, err := image.Decode(strings.NewReader(files[e["file"].(string)]))
		if err != nil {
			t.Fatal(err)
		}
		if got := pixel(img, 60, 40); !near(got, magenta) {
			t.Errorf("%v shows the secret: %v", e["file"], got)
		}
	}
	if n := len(eventsOf(t, files, "screencast-frame")); n != 1 {
		t.Errorf("%d pictures of the film, want that after the action", n)
	}
	known := 0
	for name := range files {
		if strings.HasSuffix(name, ".png") || strings.HasSuffix(name, ".jpeg") {
			known++
		}
	}
	if known != 4 {
		t.Errorf("%d pictures in %v", known, slices.Sorted(maps.Keys(files)))
	}
}

// The action and the call of another goroutine cross the border between two parts.
func TestTraceParts(t *testing.T) {
	p := openPage(t)
	ctx, tracing, dir := testContext(t), p.Context().Tracing(), t.TempDir()
	file := func(name string) string { return filepath.Join(dir, name) }
	do(t, tracing.Start(ctx, TraceSnapshots()))
	errorHas(t, tracing.StartChunk(ctx, TraceSources()), "start a chunk of the trace: ", "give the others to Start")
	over := make(chan error, 1)
	started := make(chan struct{})
	p.Context().observe(&observer{before: func(_ context.Context, a *action) {
		if a.op == "click" {
			close(started)
		}
	}})
	go func() { over <- p.Locator("button").Click(ctx) }()
	<-started
	do(t, tracing.StopChunk(ctx, file("one.zip")))
	do(t, tracing.StartChunk(ctx, TraceTitle("second")))
	end := tracing.Group("open")
	content(t, p, `<button>Pay</button>`)
	do(t, <-over)
	do(t, tracing.StopChunk(ctx, file("two.zip")))
	end() // it is over already
	do(t, p.Evaluate(ctx, "1", nil))
	errorHas(t, tracing.StopChunk(ctx, file("three.zip")), "StartChunk first")
	errorHas(t, tracing.Stop(ctx, file("three.zip")), "with an empty path")
	do(t, tracing.Stop(ctx, ""))
	errorHas(t, tracing.StopChunk(ctx, file("three.zip")), "call Start first")
	errorHas(t, tracing.StartChunk(ctx), "call Start first")

	counts := func(name string) [2]int {
		files := traceFiles(t, file(name))
		return [2]int{len(eventsOf(t, files, "before")), len(eventsOf(t, files, "after"))}
	}
	equal(t, "starts and ends of the first part", counts("one.zip"), [2]int{1, 0})
	equal(t, "those of the second", counts("two.zip"), [2]int{2, 2})
	if _, err := os.Stat(file("three.zip")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a third file: %v", err)
	}
	p.browser.mu.Lock()
	defer p.browser.mu.Unlock()
	if c := p.Context(); c.traced.Load() != nil || len(c.hars) > 0 || len(c.scripts.list) > 0 {
		t.Error("something of the recorder is left")
	}
}

func TestTraceSources(t *testing.T) {
	if _, own, _, _ := runtime.Caller(0); !filepath.IsAbs(own) || !exists(own) {
		t.Skip("the files of the test are not on this machine")
	}
	p := openPage(t)
	do(t, p.Context().Tracing().Start(testContext(t), TraceSources()))
	content(t, p, "a") // in a helper of the tests
	do(t, Expect(p.Locator("body")).ToHaveText(testContext(t), "a"))
	files := stopTrace(t, p)
	var last trace.Place
	for _, e := range eventsOf(t, files, "before") {
		raw, _ := json.Marshal(e["stack"])
		var stack []trace.Place
		do(t, json.Unmarshal(raw, &stack))
		if len(stack) == 0 {
			t.Fatalf("%v has no line", e["title"])
		}
		for _, at := range stack {
			if !strings.HasSuffix(at.File, "_test.go") || at.Line == 0 {
				t.Errorf("%v comes from %v", e["title"], at)
			}
			if files[trace.SourceName(at.File)] == "" {
				t.Errorf("%s is not there", at.File)
			}
		}
		last = stack[0]
	}
	if last.Function != "saltimbanque.TestTraceSources" {
		t.Errorf("the check is in %v", last)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Iframes have a process of their own here.
func TestTraceOfIframes(t *testing.T) {
	s := startServer(t)
	p := isolatedPage(t)
	do(t, p.Context().Tracing().Start(testContext(t)))
	openAt(t, p, s.Prefix+"/empty.html")
	content(t, p, `<iframe src="`+s.Cross+`/input/button.html"></iframe>`)
	button := p.FrameLocator("iframe").Locator("button")
	do(t, button.Click(testContext(t)))
	files := stopTrace(t, p)
	name, inside := "", 0
	for _, e := range eventsOf(t, files, "frame-snapshot") {
		of := e["snapshot"].(map[string]any)
		raw, _ := json.Marshal(of["html"])
		if of["isMainFrame"] == true {
			if _, after, found := strings.Cut(string(raw), `"src":"/snapshot/`); found {
				name, _, _ = strings.Cut(after, `"`)
			}
			continue
		}
		if of["frameId"] == name && strings.Contains(string(raw), "__playwright_target__") {
			inside++
		}
	}
	if name == "" || inside == 0 {
		t.Errorf("the page shows the frame as %q, and %d snapshots of it have the button", name, inside)
	}
}

// A page that never answers costs an action some time, and no more.
func TestTraceOfABusyPage(t *testing.T) {
	p := openPage(t)
	ctx := testContext(t)
	do(t, p.Context().Tracing().Start(ctx))
	content(t, p, `<p>x</p>`)
	do(t, p.Evaluate(ctx, `void setTimeout(() => { for (const end = performance.now() + 20000; performance.now() < end;); })`, nil))
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	if err := p.Locator("p").Click(short); err == nil {
		t.Error("the page has answered")
	}
	if took := time.Since(began); took > 2*snapshotLimit+5*time.Second {
		t.Errorf("it took %v", took)
	}
	if files := stopTrace(t, p); len(eventsOf(t, files, "after")) != 3 {
		t.Errorf("got %s", files["trace.trace"])
	}
}
