package redact

import (
	"encoding/base64"
	"encoding/json"
	"html"
	"math/rand/v2"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// squeeze does what the script of a picture does with the texts of a page.
func squeeze(s string) string {
	return strings.ToLower(regexp.MustCompile(`[\s\p{Z}\p{Cf}]+`).ReplaceAllString(s, ""))
}

func TestExpression(t *testing.T) {
	const secret = `S3cr&t/p@ss word"9'+<é😀\`
	const key = "-----KEY-----\r\nMIIEvQIBADAN/+=\r\n-----END-----"
	find := regexp.MustCompile(strings.ToLower(Expression([]string{
		secret, key, "abc", "abcdef", "defghi", "a\u00adb c", "sk_live_~~~???9f8e", "  ", "", "\u200b",
	})))
	quoted := func(v string) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Trim(string(b), `"`)
	}
	for in, want := range map[string]string{ // empty: the same text
		secret:                  secret,
		strings.ToUpper(secret): strings.ToUpper(secret),
		"S3cr&t/p@ss \n\t word\u00ad\"9'+<é😀\\":                 "",
		url.QueryEscape(secret):                                 "",
		url.PathEscape(secret):                                  "",
		strings.ToLower(url.QueryEscape(secret)):                "",
		(&url.URL{Path: secret}).EscapedPath():                  "",
		`S3cr&t/p@ss%20word%229'+%3C%C3%A9%F0%9F%98%80\`:        "",
		`S3cr%26t%2Fp%40ss+word%229%27%2B%3C%E9%F0%9F%98%80%5C`: "",
		quoted(secret): "",
		`S3cr&t\/p@ss word\"9'+<\u00e9\ud83d\ude00\\`:                               "",
		`S3cr\u0026t\u002Fp@ss word\u00229\u0027\u002B\u003Cé😀\\`:                   "",
		html.EscapeString(secret):                                                   "",
		`S3cr&amp;t/p@ss&nbsp;word&quot;9&apos;+&lt;é😀\`:                            "",
		`S3cr&#38;t&#x2F;p@ss&#32;word&#x22;9&#039;&#43;&#x3c;&#xE9;&#128512;&#92;`: "",
		"MIIEvQIBADAN/+=":       "",
		"MIIEvQIBADAN%2F%2B%3D": "",
		url.QueryEscape(key):    "",
		quoted(key):             "",
		"xabcdefghi":            "abcdef",
		"xdefghi":               "defghi",
		"abcd":                  "abc",
		"ab C":                  "",
		"nothing at all":        "none",
		"S3cr&t/p@ss":           "none",
	} {
		switch want {
		case "":
			want = in
		case "none":
			want = ""
		}
		if got := find.FindString(squeeze(in)); got != squeeze(want) {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
	}
	for _, one := range []string{secret, "sk_live_~~~???9f8e"} {
		for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding} {
			for _, before := range []string{"", "a", "ab", "ada:"} {
				in := encoding.EncodeToString([]byte(before + one + "x"))
				for _, in := range []string{in, url.QueryEscape(in)} {
					if got := find.FindString(squeeze(in)); len(got) < len(one) {
						t.Errorf("%s in %s: found %q", one, in, got)
					}
				}
			}
		}
	}
	if got := Expression([]string{" ", ""}); got != "" {
		t.Errorf("no secret gives %q", got)
	}
}

// What Set hides in the texts of a result, a picture hides too.
func TestExpressionKnowsWhatSetKnows(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for range 3000 {
		var secret, text strings.Builder
		for range 8 {
			one := []string{"a", "7", "%", "&", ";", "#", `\`, "+", "/", " ", "\n", "é", "😀", `"`, "'", "<"}[random.IntN(16)]
			form := one
			if !isLetter([]rune(one)[0]) {
				form, _ = disguise(one, []byte{byte(random.IntN(9))})
			}
			secret.WriteString(one)
			text.WriteString(form)
		}
		find := regexp.MustCompile(strings.ToLower(Expression([]string{secret.String()})))
		if in := squeeze(text.String()); strings.TrimSpace(secret.String()) != "" && !find.MatchString(in) {
			t.Fatalf("%q is not found in %q", secret.String(), in)
		}
	}
}
