package glob

import "testing"

func TestGlob(t *testing.T) {
	for _, c := range []struct {
		base, glob, address string
		want                bool
	}{
		{"", "**/a.html", "http://x/y/a.html", true},
		{"", "http://x/*", "http://x/a", true},
		{"", "http://x/*", "http://x/a/b", false},
		{"", "http://x/**", "http://x/a/b", true},
		{"", "http://x/**/b", "http://x/b", true},
		{"", "http://x", "http://x/", true},
		{"", "**/{a,b}.html", "http://x/b.html", true},
		{"", "**/{a,b}.html", "http://x/c.html", false},
		{"", "**/a?b=1", "http://x/a?b=1", true},
		{"", "**/a?b=1", "http://x/axb=1", false},
		{"", `**/\*`, "http://x/*", true},
		{"", `**/\*`, "http://x/a", false},
		{"", "**/a b/é", "http://x/a%20b/%C3%A9", true},
		{"http://x/app/", "/login", "http://x/login", true},
		{"http://x/app/", "login?next=*", "http://x/app/login?next=1", true},
		{"http://x/app/", "./{a,b}/*", "http://x/app/b/c", true},
		{"http://x/app/", "http://y/", "http://y/", true},
		{"http://x", "about:blank", "about:blank", true},
		{"", "http*://x/", "https://x/", true},
		{"", "**/a.html", "http://x/aXhtml", false},
	} {
		re, err := Compile(c.base, c.glob)
		if err != nil {
			t.Fatal(err)
		}
		if got := re.MatchString(c.address); got != c.want {
			t.Errorf("%q with base %q on %s: %t (%s)", c.glob, c.base, c.address, got, re)
		}
	}
	for _, bad := range []string{"{a", "a}", "{a{b}}"} {
		if _, err := Compile("", bad); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
}

func TestQuotedTextMatchesItself(t *testing.T) {
	const text = `http://x/a*b{c,d}\e`
	re, err := Compile("", Quote(text))
	if err != nil {
		t.Fatal(err)
	}
	if !re.MatchString(text) || re.MatchString(`http://x/aXb{c,d}\e`) {
		t.Errorf("got %s", re)
	}
}
