package saltimbanque

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// readTrace returns the events of a file of the zip, and all its bytes.
func readTrace(t *testing.T, path, name string) (events []map[string]any, raw string) {
	t.Helper()
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	f, err := z.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	text, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	for line := range bytes.Lines(text) {
		var e map[string]any
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatalf("%s: %v in %s", name, err, line)
		}
		events = append(events, e)
	}
	return events, string(text)
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func TestTrace(t *testing.T) {
	s := startServer(t)
	s.Handle("/api", testserver.Route{Body: `{"ok":true}`, Header: map[string]string{"Set-Cookie": "session=abc; Path=/; HttpOnly", "Content-Type": "application/json"}})
	s.Handle("/open", testserver.Route{Stall: true})
	p := openPage(t, BaseURL(s.Prefix))
	ctx, tracing := testContext(t), p.Context().Tracing()
	if err := tracing.Start(ctx, TraceTitle("checkout")); err != nil {
		t.Fatal(err)
	}
	errorHas(t, tracing.Start(ctx), "start the trace: ", "stop it first")
	openAt(t, p, "/empty.html")
	content(t, p, `<button style="position: absolute; left: 10px; top: 20px; width: 40px; height: 30px" onclick="fetch('/api', { method: 'POST', body: 'a=1&b=2',
		headers: { 'content-type': 'application/x-www-form-urlencoded' } }).then(r => r.text()).then(() => done.textContent = 1)">Pay</button><p id=done></p>`)
	if err := errors.Join(
		p.GetByRole("button").Click(ctx), Expect(p.Locator("#done")).ToHaveText(ctx, "1"),
		second(p.Popup(ctx, func(ctx context.Context) error { return p.Evaluate(ctx, "void open('/title.html')", nil) })),
		p.Evaluate(ctx, "void fetch('/open')", nil), s.WaitRequest(ctx, "/open"),
	); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	failed := p.GetByText("missing").Click(short)
	path := filepath.Join(t.TempDir(), "made", "trace.zip")
	if err := tracing.Stop(ctx, path); err != nil {
		t.Fatal(err)
	}

	events, _ := readTrace(t, path, "trace.trace")
	start := events[0]
	if start["type"] != "context-options" || start["version"] != 10.0 || start["title"] != "checkout" || start["browserName"] != string(p.Context().browser.name) {
		t.Errorf("the recording starts with %v", start)
	}
	titles, ends := map[any]string{}, 0
	var got []string
	for _, e := range events[1:] {
		switch e["type"] {
		case "before":
			title := e["title"].(string)
			if around := titles[e["parentId"]]; around != "" {
				title = around + " > " + title
			}
			titles[e["callId"]] = title
			got = append(got, title+" "+e["class"].(string)+"."+e["method"].(string))
			at := e["startTime"].(float64)
			if at < start["monotonicTime"].(float64) || e["pageId"] != "page@1" {
				t.Errorf("%s starts at %v on %v", title, at, e["pageId"])
			}
		case "input":
			same(t, "point", e["point"].(map[string]any), map[string]any{"x": 30.0, "y": 35.0})
		case "after":
			ends++
			if err, _ := e["error"].(map[string]any); titles[e["callId"]] == `click getByText("missing")` && (failed == nil || err["message"] != failed.Error()) {
				t.Errorf("the failure is %v and not %v", err, failed)
			} else if len(err) > 0 && failed == nil {
				t.Errorf("%s failed with %v", titles[e["callId"]], err)
			}
		}
	}
	want := []string{
		"goto /empty.html Frame.goto", "set content Frame.setContent", `click getByRole("button") Frame.click`,
		`expect to have text locator("#done") Frame.expectToHaveText`, "popup Page.popup", "popup > evaluate Frame.evaluate",
		"evaluate Frame.evaluate", `click getByText("missing") Frame.click`,
	}
	if !slices.Equal(got, want) || ends != len(want) {
		t.Errorf("%d ends of\n%s\nwant\n%s", ends, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	requests, _ := readTrace(t, path, "trace.network")
	found := map[string]map[string]any{}
	for _, e := range requests {
		entry := e["snapshot"].(map[string]any)
		found[strings.TrimPrefix(entry["request"].(map[string]any)["url"].(string), s.Prefix)] = entry
	}
	if len(found) != 4 || len(requests) != 4 {
		t.Fatalf("%d requests, %d addresses", len(requests), len(found))
	}
	equal(t, "page of the popup's document", found["/title.html"]["pageref"], any("page@2"))
	equal(t, "status of a request that runs", found["/open"]["response"].(map[string]any)["status"], any(-1.0))
	api := found["/api"]
	request, response := api["request"].(map[string]any), api["response"].(map[string]any)
	same(t, "request", []any{request["method"], request["bodySize"], request["postData"]}, []any{"POST", 7.0, map[string]any{
		"mimeType": "application/x-www-form-urlencoded", "text": "", "_file": "resources/d53cf64e768f4ef09c806bbe12258c78211b2690.dat", "params": []any{map[string]any{"name": "a", "value": "1"}, map[string]any{"name": "b", "value": "2"}},
	}})
	same(t, "answer", []any{response["status"], response["statusText"], response["bodySize"], response["cookies"]}, []any{200.0, "OK", 11.0, []any{
		map[string]any{"name": "session", "value": "abc", "path": "/", "httpOnly": true},
	}})
	if api["_resourceType"] != "fetch" || api["time"].(float64) <= 0 || api["serverIPAddress"] == nil || api["_monotonicTime"].(float64) < 1000 {
		t.Errorf("entry %v", api)
	}
	errorHas(t, tracing.Stop(ctx, path), "stop the trace", "call Start first")
}

func TestTraceHidesSecrets(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	ctx, tracing := testContext(t), p.Context().Tracing()
	if err := tracing.Start(ctx, TraceTitle("before")); err != nil {
		t.Fatal(err)
	}
	// It is in the files before anybody knows that it is a secret.
	const secret = `pass"wo rd`
	openAt(t, p, s.Prefix+`/empty.html?q=pass%22wo%20rd`)
	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if err := p.GetByText(secret).Click(short); err == nil {
		t.Fatal("the text is there")
	}
	p.Context().AddSecrets(secret, "before")
	path := filepath.Join(t.TempDir(), "trace.zip")
	if err := tracing.Stop(ctx, path); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"trace.trace", "trace.network"} {
		events, raw := readTrace(t, path, name)
		if strings.Contains(raw, "wo") && strings.Contains(raw, "pass") || !strings.Contains(raw, "***") {
			t.Errorf("%s has %s", name, raw)
		}
		if name == "trace.trace" && events[1]["type"] == nil {
			t.Error("the kind of an event is covered")
		}
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0o077 != 0 && filepath.Separator == '/' {
		t.Errorf("others can read the file: %v %v", info.Mode(), err)
	}
}

func TestTraceEnds(t *testing.T) {
	p := openPage(t)
	c, ctx := p.Context(), testContext(t)
	files := func() int {
		list, err := filepath.Glob(filepath.Join(processOf(c.browser).downloads, "trace-*"))
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	path := filepath.Join(t.TempDir(), "trace.zip")
	start := func() {
		t.Helper()
		if err := c.Tracing().Start(ctx); err != nil {
			t.Fatal(err)
		}
		equal(t, "directories while it records", files(), 1)
	}

	start()
	if err := c.Tracing().Stop(ctx, ""); err != nil {
		t.Error(err)
	}
	// A file that cannot be written leaves the old one alone, and nothing behind.
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	start()
	over, cancel := context.WithCancel(ctx)
	cancel()
	if err := c.Tracing().Stop(over, path); !errors.Is(err, context.Canceled) {
		t.Errorf("without time: %v", err)
	}
	if text, err := os.ReadFile(path); string(text) != "old" {
		t.Errorf("the old file has %q, %v", text, err)
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
		t.Errorf("%d files", len(left))
	}
	equal(t, "directories at the end", files(), 0)

	start()
	c.browser.mu.Lock()
	watched := p.wanted().Requests && len(c.recorders) == 1
	c.browser.mu.Unlock()
	if err := c.Close(); err != nil {
		t.Error(err)
	}
	c.browser.mu.Lock()
	still := len(c.recorders)
	c.browser.mu.Unlock()
	if !watched || still != 0 || c.observers.Load() != nil {
		t.Error("the recorder is there without a recording, or the other way round")
	}
	equal(t, "directories after the context", files(), 0)
	err := c.Tracing().Stop(ctx, path)
	errorHas(t, err, "stop it before you close")
	if !errors.Is(err, ErrClosed) || !errors.Is(c.Tracing().Start(ctx), ErrClosed) {
		t.Errorf("not ErrClosed: %v", err)
	}
}

// Nobody has to stop a recording before the browser ends, also while it starts.
func TestTraceEndsWithItsBrowser(t *testing.T) {
	b := launchBrowser(t)
	p := pageOf(t, b)
	tracing := p.Context().Tracing()
	do(t, tracing.Start(testContext(t)))
	do(t, b.Close())
	tracing.mu.Lock()
	still := tracing.now != nil
	tracing.mu.Unlock()
	equal(t, "the files are open", still, false)
	if err := tracing.Stop(testContext(t), "trace.zip"); !errors.Is(err, ErrClosed) {
		t.Errorf("stop: %v", err)
	}
}
