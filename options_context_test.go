package saltimbanque

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHeaders(t *testing.T) {
	t.Parallel()
	sent := make(chan http.Header, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			sent <- r.Header
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Add("X-Two", "one")
		w.Header().Add("X-Two", "two, three")
	}))
	defer server.Close()
	p := openPage(t, Headers(http.Header{"X-Two": {"a", "b"}, "x-small": {"c"}, "Cookie": {"d=1", "e=2"}, "X-None": {}}))
	res := openAt(t, p, server.URL)
	got := <-sent
	for name, want := range map[string]string{"X-Two": "a, b", "X-Small": "c", "Cookie": "d=1; e=2", "X-None": ""} {
		equal(t, "sent "+name, got.Get(name), want)
	}
	equal(t, "type", res.Headers().Get("content-type"), "text/html")
	equal(t, "both values", strings.Join(res.Headers().Values("x-two"), "|"), "one|two, three")
}
