package saltimbanque

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func TestCoverage(t *testing.T) {
	p, srv := openPage(t), startServer(t)
	ctx := testContext(t)
	if err := p.Chromium().StartCoverage(ctx, CoverageOptions{AnonymousScripts: true}); err != nil {
		t.Fatal(err)
	}
	if err := p.Chromium().StartCoverage(ctx, CoverageOptions{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a second one: %v", err)
	}
	srv.Handle("/page", testserver.Route{Header: map[string]string{"Content-Type": "text/html; charset=utf-8"}, Body: "<style>/* é😀 */ p { color: red } b { color: blue }</style><p>x</p><script>function f() {} f(); f()</script>"})
	if _, err := p.Goto(ctx, srv.Prefix+"/page"); err != nil {
		t.Fatal(err)
	}
	c, err := p.Chromium().StopCoverage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.JS) != 1 || len(c.CSS) != 1 {
		t.Fatalf("%+v", c) // our own scripts are not there
	}
	if css := c.CSS[0]; len(css.Used) != 1 || css.Text[css.Used[0].Start:css.Used[0].End] != "p { color: red }" {
		t.Errorf("%+v", css)
	}
	// The format of V8, as other tools read it.
	text, err := json.Marshal(c.JS)
	if err != nil {
		t.Fatal(err)
	}
	var js []struct {
		URL       string
		ScriptID  string
		Source    string
		Functions []struct {
			FunctionName string
			Ranges       []struct{ StartOffset, EndOffset, Count int }
		}
	}
	if err := json.Unmarshal(text, &js); err != nil {
		t.Fatal(err)
	}
	if s := js[0]; s.URL != srv.Prefix+"/page" || s.ScriptID == "" || len(s.Functions) != 2 || s.Functions[1].FunctionName != "f" || s.Functions[1].Ranges[0].Count != 2 {
		t.Errorf("%s", text)
	}
	if _, err := p.Chromium().StopCoverage(ctx); !errors.Is(err, ErrInvalid) {
		t.Errorf("a second end: %v", err)
	}
	if err := p.Chromium().StartCoverage(ctx, CoverageOptions{SkipJS: true, SkipCSS: true}); !errors.Is(err, ErrInvalid) {
		t.Errorf("nothing to count: %v", err)
	}
}

func TestPerformanceTraceTellsNoSecret(t *testing.T) {
	const secret = "correct horse battery"
	b := launchBrowser(t)
	ctx, tracing := testContext(t), b.Chromium()
	record := func(secrets ...string) string {
		t.Helper()
		p := pageOf(t, b)
		if err := tracing.StartTracing(ctx, ChromiumTrace{Page: p, Screenshots: true}); err != nil {
			t.Fatal(err)
		}
		p.Context().AddSecrets(secrets...)
		content(t, p, "<h1>Hello</h1>")
		script[any](t, p, `text => new Promise(ok => { performance.mark(text); requestAnimationFrame(() => requestAnimationFrame(ok)); })`, secret)
		var file bytes.Buffer
		if err := tracing.StopTracing(ctx, &file); err != nil {
			t.Fatal(err)
		}
		var trace struct{ TraceEvents []struct{ Name, Cat string } }
		if err := json.Unmarshal(file.Bytes(), &trace); err != nil || len(trace.TraceEvents) < 100 {
			t.Fatalf("%d events, %v", len(trace.TraceEvents), err)
		}
		return file.String()
	}
	if got := record(); !strings.Contains(got, secret) || !strings.Contains(got, "devtools.screenshot") {
		t.Error("without a secret, all is there")
	}
	if got := record(secret); strings.Contains(got, secret) || !strings.Contains(got, `"***"`) || strings.Contains(got, "devtools.screenshot") {
		t.Error("with a secret")
	}
	if err := tracing.StopTracing(ctx, &bytes.Buffer{}); !errors.Is(err, ErrInvalid) {
		t.Error(err)
	}
	if err := tracing.StartTracing(ctx, ChromiumTrace{Screenshots: true}); !errors.Is(err, ErrInvalid) {
		t.Error(err)
	}
	other := pageOf(t, launchBrowser(t))
	if err := tracing.StartTracing(ctx, ChromiumTrace{Page: other}); !errors.Is(err, ErrInvalid) {
		t.Error(err)
	}
}

// A context that was closed takes its secrets along, and the recording can have them.
func TestPerformanceTraceOfTheBrowser(t *testing.T) {
	b := launchBrowser(t)
	ctx, tracing := testContext(t), b.Chromium()
	if err := tracing.StartTracing(ctx, ChromiumTrace{}); err != nil {
		t.Fatal(err)
	}
	p := pageOf(t, b)
	p.Context().AddSecrets("correct horse battery")
	script[any](t, p, `() => { performance.mark("correct horse battery"); }`)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	var file bytes.Buffer
	if err := tracing.StopTracing(ctx, &file); err != nil {
		t.Fatal(err)
	}
	if got := file.String(); strings.Contains(got, "correct horse") || !strings.Contains(got, `"***"`) {
		t.Error("a secret of a context that is gone")
	}
}

// The page takes its recording along, and the next one works.
func TestPerformanceTraceOfAPageThatCloses(t *testing.T) {
	b := launchBrowser(t)
	ctx, tracing, p := testContext(t), b.Chromium(), pageOf(t, b)
	if err := tracing.StartTracing(ctx, ChromiumTrace{Page: p}); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tracing.StopTracing(ctx, &bytes.Buffer{}); !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
	if err := errors.Join(tracing.StartTracing(ctx, ChromiumTrace{}), tracing.StopTracing(ctx, &bytes.Buffer{})); err != nil {
		t.Error(err)
	}
}
