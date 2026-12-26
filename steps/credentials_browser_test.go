package steps_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
	"github.com/nanostack-dev/saltimbanque/steps"
)

func TestCredentialsInAPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, _ := r.BasicAuth(); user != "ada" || password != "sword-fish" {
			w.Header().Set("WWW-Authenticate", `Basic realm="shop"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<h1>Welcome</h1>")
	}))
	defer server.Close()
	browser, err := testserver.Launch(func() (*saltimbanque.Browser, error) { return saltimbanque.Launch(t.Context()) })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = browser.Close() }()
	page, err := browser.NewPage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	script, err := steps.Parse([]byte("base_url: " + server.URL + "\n" + `http_credentials: {username: ada, password: "{{password}}"}
steps:
  - goto: /
  - expect: heading "Welcome"
`))
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(string) (string, bool, error) { return "sword-fish", true, nil }
	if _, err := steps.Run(t.Context(), page, script, steps.Options{Resolve: resolve}); err != nil {
		t.Error(err)
	}
}
