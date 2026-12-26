package saltimbanque

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeHAR(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "made.har")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReplayFailures(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	p.Context().AddSecrets("hunter2")
	openAt(t, p, s.Prefix+"/empty.html")
	ctx := testContext(t)
	_, err := p.RouteFromHAR(ctx, filepath.Join(t.TempDir(), "none.har"))
	errorHas(t, err, "route from HAR", "record it with Tracing.StartHAR first")
	if !errors.Is(err, ErrInvalid) || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file is %v", err)
	}
	_, err = p.RouteFromHAR(ctx, writeHAR(t, "{}"), HARMatch(7))
	errorHas(t, err, "not int")
	if p.routes.wanted() {
		t.Error("a recording that failed to load has a route")
	}

	path := writeHAR(t, `{"log": {"entries": [
		{"request": {"method": "GET", "url": "`+s.Prefix+`/refused"}, "response": {"status": -1, "_failureText": "net::ERR_CONNECTION_REFUSED"}},
		{"request": {"method": "GET", "url": "`+s.Prefix+`/odd"}, "response": {"status": -1, "_failureText": "net::ERR_SOMETHING"}},
		{"request": {"method": "GET", "url": "`+s.Prefix+`/open"}, "response": {"status": -1}},
		{"request": {"method": "GET", "url": "`+s.Prefix+`/api?key=***"}, "response": {"status": 200, "content": {"text": "known"}}},
		{"request": {"method": "GET", "url": "`+s.Prefix+`/size"}, "response": {"status": 200, "content": {"size": 3}}}
	]}}`)
	l, err := p.RouteFromHAR(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	reasons := make(chan string, 10)
	p.OnRequestFailed(func(r *Request) { reasons <- r.Failure() })
	ask := "async a => { try { return await (await fetch(a)).text() } catch { return 'failed' } }"
	for address, want := range map[string]string{"/refused": "failed", "/odd": "failed", "/api?key=hunter2": "known", "/size": "failed", "/other": "failed"} {
		equal(t, address, script[string](t, p, ask, address), want)
	}
	for reason := ""; !strings.Contains(reason, "ERR_CONNECTION_REFUSED"); {
		select {
		case reason = <-reasons:
		case <-ctx.Done():
			t.Fatal("the reason of the recording did not come")
		}
	}

	// A request without an answer does not hold up the end of anything.
	if _, err := p.WaitForRequest(ctx, s.Prefix+"/open", func(ctx context.Context) error { return p.Evaluate(ctx, "void fetch('/open')", nil) }); err != nil {
		t.Fatal(err)
	}
	l.Stop()
	if err := p.UnrouteAll(ctx); err != nil {
		t.Error(err)
	}
	equal(t, "after the end", script[string](t, p, ask, "/title.html") != "failed", true)
	openAt(t, p, s.Prefix+"/title.html")
	eventually(t, "nothing waits any more", func() bool {
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		return !p.routes.wanted()
	})
}
