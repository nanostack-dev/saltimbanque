package steps

import (
	"strings"
	"testing"
)

// Each pair is what a tester writes and what the browser shows, taken from
// new URL(...).href in Chromium.
func TestAddressIsComparedAsTheBrowserWritesIt(t *testing.T) {
	const host = "https://a.example"
	for want, shown := range map[string]string{
		`/s?q=blue shoes`:       `/s?q=blue%20shoes`,
		`/s?q=blue+shoes`:       `/s?q=blue%20shoes`,
		`/s?q=blue%20shoes`:     `/s?q=blue+shoes`,
		`/s?q=café`:             `/s?q=caf%C3%A9`,
		`/s?q=it's`:             `/s?q=it%27s`,
		`/s?q=<b>"`:             `/s?q=%3Cb%3E%22`,
		`/s?q=a|b{c}[d]^` + "`": `/s?q=a|b{c}[d]^` + "`",
		`/s?q=50%`:              `/s?q=50%`,
		`/s?q=1.5`:              `/s?q=1.5`,
		`/it's (a b)!`:          `/it's%20(a%20b)!`,
		`/a|b[c]`:               `/a%7Cb[c]`,
		`/a%2Fb`:                `/a%2Fb`,
		`/s#a b|c{d}`:           `/s#a%20b|c{d}`,
		host + `/a/../b/./c`:    `/b/c`,
		host + `/a/..`:          `/`,
	} {
		pattern, err := addressPattern(host, want)
		if err != nil {
			t.Fatalf("%s: %v", want, err)
		}
		if !mustMatch(t, pattern, host+shown) {
			t.Errorf("%s does not match %s: %s", want, shown, pattern)
		}
		// goto must open the address that expect accepts afterwards.
		if opened, err := resolveAddress(host, want); err != nil || !mustMatch(t, pattern, opened) {
			t.Errorf("%s: goto opens %s, expect refuses it (%v)", want, opened, err)
		}
	}
	for want, shown := range map[string]string{
		`/s?q=a b`: `/s?q=ab`, `/s?q=a&b`: `/s?q=a%26b`, `/a+b`: `/a%20b`, `/s?q=1.5`: `/s?q=1x5`,
	} {
		if pattern, _ := addressPattern(host, want); mustMatch(t, pattern, host+shown) {
			t.Errorf("%s matches %s", want, shown)
		}
	}
}

// A part is compared without knowing which part of the address it is from.
func TestPartOfAnAddress(t *testing.T) {
	const signs = "a?b#c^d`e{f}g|h\\i'j k"
	pattern := partPattern(signs)
	for _, shown := range []string{
		"a?b#c^d`e{f}g|h\\i'j%20k", "a%3Fb%23c%5Ed%60e%7Bf%7Dg%7Ch%5Ci%27j+k",
	} {
		if !mustMatch(t, pattern, "https://a.example/"+shown) {
			t.Errorf("%s does not match %s", pattern, shown)
		}
	}
	for _, other := range []string{"axb#c^d`e{f}g|h\\i'j k", "abc"} {
		if mustMatch(t, pattern, other) {
			t.Errorf("%s matches %s", pattern, other)
		}
	}
}

// Chromium shows xn--bcher-kva.example for this host, so no page could match.
func TestHostWithAccentsIsRefusedInExpect(t *testing.T) {
	const why = "the browser writes this host name with xn-- and plain letters: write it in that form, in url and in base_url"
	for source, want := range map[string]string{
		"steps:\n  - expect: page\n    url: https://bücher.example/a\n":             "3:10: " + why,
		"base_url: https://bücher.example\nsteps:\n  - expect: page\n    url: /a\n": "4:10: " + why,
	} {
		if _, err := Parse([]byte(source)); err == nil || err.Error() != want {
			t.Errorf("%s\n got %v\nwant %s", source, err, want)
		}
	}
	mustParse(t, "base_url: https://bücher.example\nsteps:\n  - goto: /a\n")
	if _, err := addressPattern("https://bücher.example", "/a"); err == nil {
		t.Error("a base address that is known only at the run is accepted")
	}
}

// url.Parse quotes a part of the address, which the redactor cannot recognise.
func TestAddressErrorKeepsPartsOfASecretBack(t *testing.T) {
	for _, secret := range []string{"Xk7mQ#Lq9w2", "Xk7mQ/Lq9w2", "Xk7mQ?Lq9w2", "Xk7mQ%Lq9w2", "Xk7mQ Lq9w2", "Xk7mQ[Lq9w2"} {
		options := Options{Resolve: func(string) (string, bool, error) { return secret, true, nil }}
		for _, source := range []string{
			"base_url: \"https://ada:{{pw}}@staging.example\"\nsteps:\n  - goto: /\n",
			"steps:\n  - goto: \"https://ada:{{pw}}@staging.example/\"\n",
			"steps:\n  - expect: page\n    url: \"https://ada:{{pw}}@staging.example/\"\n",
		} {
			_, err := run(t.Context(), newFake(), mustParse(t, source), options)
			if err != nil && strings.Contains(err.Error(), "Xk7mQ") {
				t.Errorf("%s: %v", secret, err)
			}
		}
	}
	options := Options{Resolve: func(string) (string, bool, error) { return "Xk7mQ:Lq9w2", true, nil }}
	_, err := run(t.Context(), newFake(), mustParse(t, "steps:\n  - goto: \"{{pw}}\"\n"), options)
	if err == nil || strings.Contains(strings.ToLower(err.Error()), "xk7mq") {
		t.Errorf("the scheme is the start of the secret: %v", err)
	}
	// An address that stands in the file is explained.
	_, err = Parse([]byte("steps:\n  - goto: https://a.example:80a/\n"))
	if want := `2:11: "https://a.example:80a/" is not an address: invalid port ":80a" after host`; err == nil || err.Error() != want {
		t.Errorf("got %v", err)
	}
}

// An address that starts with / does not have the path of base_url, so a test of
// https://a.example/staging would open the wrong site.
func TestBaseURLHasNoPath(t *testing.T) {
	const why = "base_url ends with the host, as in https://shop.example: write the path in each address"
	const list = "\nsteps:\n  - goto: /login\n"
	for _, base := range []string{"https://a.example/staging", "https://a.example/?a=1", "https://a.example#a"} {
		if _, err := Parse([]byte("base_url: " + base + list)); err == nil || err.Error() != "1:11: "+why {
			t.Errorf("%s: %v", base, err)
		}
		options := Options{Resolve: func(string) (string, bool, error) { return base, false, nil }}
		if _, err := run(t.Context(), newFake(), mustParse(t, `base_url: "{{base}}"`+list), options); err == nil || err.Error() != "base_url: "+why {
			t.Errorf("%s at the run: %v", base, err)
		}
	}
	mustParse(t, "base_url: https://a.example/"+list)
}
