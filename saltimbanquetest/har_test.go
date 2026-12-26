package saltimbanquetest

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque"
)

func TestRouteFromHARRecords(t *testing.T) {
	needBrowser(t)
	asked := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<title>Recorded</title>"))
	}))
	defer s.Close()
	path := filepath.Join(t.TempDir(), "testdata", "page.har")
	run := func(t testing.TB) {
		p := New(t)
		p.RouteFromHAR(path, saltimbanque.HARMatch("**/page"), saltimbanque.HARFallback())
		p.Goto(s.URL + "/page")
		p.ExpectPage().ToHaveTitle("Recorded")
	}

	if text := failure(t, run); !strings.Contains(text, "SALTIMBANQUE_UPDATE=1") {
		t.Errorf("without the file: %s", text)
	}
	t.Setenv("SALTIMBANQUE_UPDATE", "1")
	if text, failed := pretend(t, run); failed {
		t.Fatal(text)
	}
	t.Setenv("SALTIMBANQUE_UPDATE", "")
	if text, failed := pretend(t, run); failed {
		t.Fatal(text)
	}
	if asked != 1 {
		t.Errorf("the server was asked %d times", asked)
	}

	// The test fails when the file cannot be written.
	t.Setenv("SALTIMBANQUE_UPDATE", "1")
	text := failure(t, func(t testing.TB) {
		p := New(t)
		p.Context().RouteFromHAR(filepath.Join(path, "below-a-file.har"))
		p.Goto(s.URL + "/page")
	})
	if !strings.Contains(text, "close the page") || !strings.Contains(text, "page.har") {
		t.Errorf("a failure of the recording: %s", text)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error(err)
	}
}
