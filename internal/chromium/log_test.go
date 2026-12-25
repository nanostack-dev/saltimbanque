package chromium

import "testing"

func TestPlainAddress(t *testing.T) {
	for in, want := range map[string]string{
		"http://a.b:80/c%2Fd?e=f#g": "http://a.b:80", "https://me:pw@a.b/": "https://a.b", "about:blank#x": "about:",
		"data:text/html,secret": "data:", "javascript:alert('secret')": "javascript:", "secret": ":", "http://%zz/secret": "(not an address)",
	} {
		if got := plainAddress(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}
