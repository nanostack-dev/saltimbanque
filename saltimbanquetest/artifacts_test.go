package saltimbanquetest

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

var tracePath = regexp.MustCompile(`trace: (\S+\.zip)`)

func TestKeepTrace(t *testing.T) {
	url := needBrowser(t)
	fine := func(t testing.TB) {
		p := New(t)
		p.Step("open it", func() { p.Goto(url) })
	}
	failing := func(t testing.TB) {
		p := New(t)
		p.Goto(url)
		p.Timeout(50 * time.Millisecond).Locator("nothing").Click()
	}
	closing := func(t testing.TB) {
		p := New(t)
		p.Goto(url)
		p.Close()
	}
	for _, c := range []struct {
		keep   string
		run    func(testing.TB)
		traces int
	}{
		{"on", closing, 1},
		{"", failing, 0}, {"off", failing, 0}, {"failure", fine, 0}, {"failure", failing, 1}, {"on", fine, 1}, {"on", failing, 1},
	} {
		t.Setenv("SALTIMBANQUE_TRACE", c.keep)
		text, _ := pretend(t, c.run)
		paths := tracePath.FindAllStringSubmatch(text, -1)
		if len(paths) != c.traces || c.traces > 0 && !strings.Contains(text, "npx playwright show-trace "+paths[0][1]) {
			t.Errorf("%q: %d traces, want %d: %s", c.keep, len(paths), c.traces, text)
		}
		for _, path := range paths {
			events := eventsOf(t, path[1])
			want := `"title":"goto ` + url
			if !strings.Contains(events, want) || !strings.Contains(events, `"title":"`+t.Name()) {
				t.Errorf("%q is not in %s", want, events)
			}
		}
	}
	t.Setenv("SALTIMBANQUE_TRACE", "yes")
	if text := failure(t, fine); !strings.Contains(text, `SALTIMBANQUE_TRACE is "yes": use off, failure or on`) {
		t.Error(text)
	}
}

func TestKeepVideo(t *testing.T) {
	url := needBrowser(t)
	t.Setenv("SALTIMBANQUE_VIDEO", "failure")
	paths := regexp.MustCompile(`video: (\S+\.mp4)`)
	open := func(t testing.TB) *Page {
		p := New(t)
		p.Goto(url)
		Next(p, p.OnPopup, func() { p.Evaluate(`() => { window.open("") }`, nil) }, nil)
		return p
	}
	if text, _ := pretend(t, func(t testing.TB) { open(t) }); strings.Contains(text, "video") {
		t.Errorf("a test that passed has a video: %s", text)
	}
	text := failure(t, func(t testing.TB) { open(t).Fatalf("no") })
	found := paths.FindAllStringSubmatch(text, -1)
	if len(found) != 2 {
		t.Errorf("want a video of the page and one of its popup: %s", text)
	}
	for _, f := range found {
		if data, err := os.ReadFile(f[1]); err != nil || !strings.Contains(string(data), "av01") {
			t.Errorf("%d bytes, %v", len(data), err)
		}
	}
	text = failure(t, func(t testing.TB) {
		p := New(t)
		p.Context().AddSecrets("hunter2")
		p.Fatalf("no")
	})
	if !strings.Contains(text, "no video: ") || !strings.Contains(text, "VideoWithSecrets") || paths.MatchString(text) {
		t.Error(text)
	}
	t.Setenv("SALTIMBANQUE_VIDEO", "yes")
	if text := failure(t, func(t testing.TB) { New(t) }); !strings.Contains(text, `SALTIMBANQUE_VIDEO is "yes": use off, failure or on`) {
		t.Error(text)
	}
}

// A test that records one itself is not disturbed.
func TestOwnTrace(t *testing.T) {
	url := needBrowser(t)
	t.Setenv("SALTIMBANQUE_TRACE", "on")
	path := filepath.Join(t.TempDir(), "own.zip")
	text, failed := pretend(t, func(t testing.TB) {
		p := New(t)
		p.Context().Tracing().Start(saltimbanque.TraceTitle("mine"))
		p.Step("open it", func() { p.Goto(url) })
		p.Context().Tracing().Stop(path)
	})
	if failed || strings.Contains(text, "trace: ") {
		t.Error(text)
	}
	if events := eventsOf(t, path); !strings.Contains(events, `"title":"mine"`) || !strings.Contains(events, `"title":"open it","class":"Tracing"`) {
		t.Errorf("got %s", events)
	}
}

func eventsOf(t *testing.T, path string) string {
	t.Helper()
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	f, err := z.Open("trace.trace")
	if err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}
