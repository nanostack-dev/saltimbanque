package steps_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// goto, a link and a form write the same address in different ways.
func TestAddressAfterGotoLinkAndForm(t *testing.T) {
	browser := launch(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<form action=/search><input name=q aria-label=Query><button>Search</button></form>
<a href="/it's (new) café?q=blue shoes#a b|c">Link</a>`)
	}))
	t.Cleanup(server.Close)
	list := "\n"
	for _, address := range []string{
		"/search?q=blue shoes", "/search?q=café", "/search?q=it's", "/search?q=<b>", "/search?q=a|b", "/search?q=blue+shoes",
		"/search#a b|c", "/it's (new)/a|b", "/search?q=50%", server.URL + "/a/../b",
	} {
		list += fmt.Sprintf("  - goto: %q\n  - expect: page\n    url: %q\n    timeout_ms: 2000\n", address, address)
	}
	list += `  - goto: /
  - click: link "Link"
  - expect: page
    url: "/it's (new) café?q=blue shoes#a b|c"
  - fill: textbox "Query"
    value: blue shoes, café
  - click: button "Search"
  - expect: page
    url: /search?q=blue shoes%2C café
  - expect: page
    url: {contains: "q=blue shoes"}
  - expect: page
    url: {contains: "shoes%2C café"}
  - goto: "/a{b}|c^d"
  - expect: page
    url: {contains: "a{b}|c^d"}
  - goto: "/it's?q=it's a+b#part two"
  - expect: page
    url: {contains: "/it's?q=it's a+b#part"}
  - expect: page
    url: {contains: "#part two"}
`
	if _, err := runScript(t, browser, server.URL, list); err != nil {
		t.Fatal(err)
	}
}
