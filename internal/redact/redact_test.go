package redact

import (
	"context"
	"encoding/base64"
	"fmt"
	"html"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func setOf(secrets ...string) *Set {
	s := &Set{}
	for _, one := range secrets {
		s.Add(one)
	}
	return s
}

// A field of one line drops the line breaks of what is pasted, and a page shows its value
// elsewhere.
func TestLineBreaksThatAFieldDropped(t *testing.T) {
	for secret, in := range map[string]string{
		"ab\ncd":             `title "abcd"`,
		"x9\r\n\r\ny8":       "x9y8",
		"a1b2c3d4e5f6\nq7w8": "a1b2c3d4e5f6q7w8",
	} {
		if got := setOf(secret).Text(t.Context(), in); !strings.Contains(got, Mark) || strings.ContainsAny(got, "bcxyw") {
			t.Errorf("%q in %q: got %s", secret, in, got)
		}
	}
}

// An address needs an encoded value, and the page shows what it stands for.
func TestSecretThatIsEncodedAlready(t *testing.T) {
	for secret, in := range map[string]string{
		"p%40ss%2Fw0rd+9":   `title "p@ss/w0rd 9", again p%40ss%2Fw0rd+9`,
		"p%40ss%2Fw0rd%209": `title "p@ss/w0rd 9"`,
		"abc%3D%3D":         `{"t":"abc=="}`,
	} {
		s := setOf(secret)
		if got := s.Text(t.Context(), in); !strings.Contains(got, Mark) || strings.ContainsAny(got, "bcw") {
			t.Errorf("%q in %q: got %s", secret, in, got)
		}
	}
	for secret, in := range map[string]string{"%61": "a banana", "100%": "100 % sure", "a+b": "a b"} {
		if got := setOf(secret).Text(t.Context(), in); got != in {
			t.Errorf("%q in %q: got %s", secret, in, got)
		}
	}
}

func TestForms(t *testing.T) {
	s := setOf(`p&ss "w+rd" 9`, "abcdef", "defghi", "Crème brûlée", "ribbon velvet cactus mother",
		"-----KEY-----\nMIIEvQIBADAN\n-----END-----")
	for in, want := range map[string]string{
		"nothing here":                             "nothing here",
		`x p&ss "w+rd" 9 y`:                        "x *** y",
		`p&ss \"w+rd\" 9`:                          "***",
		"p&ss\n \"w+rd\"\t9":                       "***",
		`P&SS "W+RD" 9`:                            "***",
		"?q=p%26ss+%22w%2Brd%22+9&a=1":             "?q=***&a=1",
		"?q=p%26ss%20%22w%2brd%22%209":             "?q=***",
		"?q=p&ss%20\"w%2brd%22+9":                  "?q=***",
		"<b>p&amp;ss &quot;w+rd&quot; 9":           "<b>***",
		"p&amp;ss&nbsp;&#34;w&#43;rd&#x22; 9":      "***",
		`{"a":"p\u0026ss \"w+rd\" 9"}`:             `{"a":"***"}`,
		`^p&ss "w\+rd" 9$`:                         "^***$",
		"%abcdef":                                  "%***",
		`\\abcdef`:                                 `\\***`,
		"xabcdefghix":                              "x***x",
		"abcdefabcdef":                             "***",
		"/cr%C3%A8me%20BR%C3%9BL%C3%89E/":          "/***/",
		"/cr%E8me+br%FBl%E9e/":                     "/***/",
		"see abcde…":                               "see ***…",
		"see abcde... and":                         "see ***... and",
		"see abc…":                                 "see abc…",
		"see abcde":                                "see ***",
		`"see abcde" and`:                          `"see ***" and`,
		`text="p&ss \"w…"`:                         `text="***…"`,
		"/?q=p%26ss%20…":                           "/?q=***…",
		"/?q=p%26ss%20%2…":                         "/?q=***%2…",
		`button "Ribbon"`:                          `button "Ribbon"`,
		`Name("ribbon velvet cactus")`:             `Name("***")`,
		`Name(\"ribbon velvet cactus\")`:           `Name(\"***\")`,
		"line MIIEvQIBADAN alone":                  "line *** alone",
		"-----KEY----- MIIEvQIBADAN -----END-----": "***",
	} {
		if got := s.Text(t.Context(), in); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
		if got := s.Holds(t.Context(), in); got != (in != want) {
			t.Errorf("%s: Holds says %t", in, got)
		}
	}
}

func TestBase64(t *testing.T) {
	const secret = "sk_live_~~~???9f8e"
	s := setOf(secret)
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding} {
		for _, before := range []string{"", "a", "ab", "ada:"} {
			for _, after := range []string{"", "x", "yz"} {
				in := encoding.EncodeToString([]byte(before + secret + after))
				got := s.Text(t.Context(), "Basic "+in)
				left := strings.Split(strings.TrimPrefix(got, "Basic "), Mark)
				if len(left) != 2 || len(left[0]) > (len(before)*8+5)/6 || len(strings.TrimRight(left[1], "=")) > (len(after)*8+5)/6 {
					t.Errorf("%q in %q leaves %q", secret, in, got)
				}
			}
		}
	}
	if got := setOf("sk_live").Text(t.Context(), base64.StdEncoding.EncodeToString([]byte("sk_live"))); got != "c2tfbGl2ZQ==" {
		t.Errorf("so short a secret would hide ordinary words, got %q", got)
	}
}

// The names are what Chromium proposed for a link with the secret in download="...".
func TestNameOfAFile(t *testing.T) {
	for name, secret := range map[string]string{
		"wJal_K7MD+EXA==":  "wJal/K7MD+EXA==",
		"a_b_c_d_e_f_g_h_": `a\b:c*d"e<f>g|h?`,
		"tab_and_mark":     "tab\tand\u202emark",
		"ends_here":        ".ends/here~",
	} {
		if got := setOf(secret).Text(t.Context(), "x-"+name+".csv"); got != "x-***.csv" {
			t.Errorf("%q in %q leaves %q", secret, name, got)
		}
	}
	for _, secret := range []string{"//", ".", "~.", "?"} {
		if got := setOf(secret).Text(t.Context(), "a__b"); got != "a__b" {
			t.Errorf("%q hides signs of the text: %q", secret, got)
		}
	}
}

func TestPartOfALongSecret(t *testing.T) {
	long := strings.Repeat("0123456789", 20)
	s := setOf(long)
	for in, want := range map[string]string{
		"a " + long[:150] + "… b": "a ***… b",
		"a " + long[:90] + " b":   "a *** b",
		"a " + long[:20] + "… b":  "a ***… b",
		"a " + long[:20] + " b":   "a 01234567890123456789 b",
	} {
		if got := s.Text(t.Context(), in); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestShort(t *testing.T) {
	s := setOf("p&ssword é9")
	const text = "key p%26ssword%20%C3%A99 end"
	for limit := range len(text) {
		got := s.Short(t.Context(), text, limit)
		left, dotted := strings.CutSuffix(got, "…")
		left = strings.TrimRight(left, "%0123456789AC") // a part of an escape
		if want := text[:min(limit, 4)]; !dotted || limit < 23 && left != want && left != want+Mark {
			t.Errorf("cut at %d: %s", limit, got)
		}
	}
	if got := s.Short(t.Context(), "ab", 2); got != "ab" {
		t.Error(got)
	}
	if got := s.Short(t.Context(), "aéb", 2); got != "a…" {
		t.Error(got)
	}
}

func TestEndOfTheContextHidesEverything(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s := setOf("abcdefgh")
	if got := s.Text(ctx, "harmless"); got != Mark || !s.Holds(ctx, "harmless") {
		t.Errorf("got %s", got)
	}
}

// hostile texts make a search look at the same bytes again and again.
var hostile = []struct{ secret, unit string }{
	{"sk_live_" + strings.Repeat("a1b2c3d4", 7), "%...."},
	{"sk_live_" + strings.Repeat("a1b2c3d4", 7), "sk_live_a1b2c3d4..."},
	{strings.Repeat("a", 5000) + "b", "a"},
	{strings.Repeat("a", 5000), "a"},
	{strings.Repeat("ab", 2000) + "c", "%61%62"},
	{"&&&&&&&&", "&amp;"},
	{"&&&&&&&&", "&;"},
	{"%%%%%%%%", "%"},
	{"éééééééé", "%C3%A9"},
	{`\\\\\\\\`, `\`},
	{"        a       b", "+"},
	{"password", "\\u0070\""},
	{strings.Repeat("!-", 100_000), "!-"},
}

// The slowest takes 0.9 s on a free machine. The limit leaves room for a busy one: a
// search that is not linear needs minutes.
func TestTimeIsLinear(t *testing.T) {
	size, limit := 10<<20, 10*time.Second
	if raceEnabled {
		size /= 40
	}
	for _, h := range hostile {
		s, text := setOf(h.secret), strings.Repeat(h.unit, size/len(h.unit))
		start := time.Now()
		s.Text(t.Context(), text)
		if took := time.Since(start); took > limit {
			t.Errorf("%.20q in %.20q took %v", h.secret, h.unit, took)
		} else {
			t.Logf("%.20q in %.20q took %v", h.secret, h.unit, took)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	start := time.Now()
	if got := setOf(hostile[0].secret).Text(ctx, strings.Repeat("%....", size/5)); got != Mark || time.Since(start) > limit {
		t.Errorf("after the end of the context: %v, %d bytes", time.Since(start), len(got))
	}
}

func TestLongSecret(t *testing.T) {
	s := &Set{}
	long := strings.Repeat("2026-12-24T05:17:01Z [info] GET /items?id=42 -> 200 (12ms)\n", 17_000)
	s.Add(long)
	if got := s.Text(t.Context(), "x "+long+" y"); len(got) > len("x *** y") {
		t.Errorf("%d bytes are left", len(got))
	}
}

// disguise writes each character of a secret in one of the forms that a page uses.
func disguise(secret string, forms []byte) (text string, places []int) {
	var b strings.Builder
	for i, r := range []rune(secret) {
		places = append(places, b.Len())
		form := byte(0)
		if len(forms) > 0 {
			form = forms[i%len(forms)]
		}
		switch one := string(r); form % 9 {
		case 1:
			for _, c := range []byte(one) {
				fmt.Fprintf(&b, "%%%02X", c)
			}
		case 2, 3:
			entity := fmt.Sprintf([]string{"&#%d;", "&#x%x;"}[form%9-2], r)
			if html.UnescapeString(entity) != one { // HTML has no number for it
				entity = one
			}
			b.WriteString(entity)
		case 4:
			b.WriteString(html.EscapeString(one))
		case 5:
			if r > 0xFFFF {
				b.WriteString(one)
			} else {
				fmt.Fprintf(&b, `\u%04x`, r)
			}
		case 6:
			if !isLetter(r) {
				b.WriteByte('\\')
			}
			b.WriteString(one)
		case 7:
			if up := strings.ToUpper(one); utf8.RuneCountInString(up) == 1 {
				one = up
			}
			b.WriteString(one)
		case 8:
			if r == ' ' && !strings.Contains(secret, "+") { // or it would be written %2B
				one = "+"
			}
			b.WriteString(one)
		default:
			b.WriteString(one)
		}
	}
	return b.String(), append(places, b.Len())
}

func isLetter(r rune) bool { return r < 0x80 && isAlphanumeric(byte(r)) }

// checkHidden plants a secret in a text. Digits have several readings: \u0030\u0033 also
// holds 0033. Then the match may start later than the secret, and what it leaves is not
// the secret. exact says that this must not happen.
func checkHidden(t *testing.T, secret, before, after string, forms []byte, cut uint, exact bool) {
	t.Helper()
	secret = strings.TrimSpace(secret)
	if len(secret) < 8 || len(secret) > longestEncoded || !utf8.ValidString(secret) || strings.ContainsFunc(secret, invisible) {
		return
	}
	s := setOf(secret)
	form, places := disguise(secret, forms)
	// Backslashes in front can also belong to the text before the secret.
	lead := places[len(secret)-len(strings.TrimLeft(secret, "\\ \n"))]
	before, form = before+form[:lead], form[lead:]
	for i := range places {
		places[i] = max(0, places[i]-lead)
	}
	text := before + form + after
	hidden, _ := s.find(t.Context(), text, false)
	if at := firstShown(form, hidden[len(before):], exact); at >= 0 {
		t.Fatalf("%q in %q: byte %d of %q is not hidden", secret, text, at, form)
	}
	s.Text(t.Context(), text)

	// What is left of the secret in a text that ends inside it.
	end := int(cut % uint(len(form)+1))
	for !utf8.RuneStart((form + "x")[end]) {
		end--
	}
	hidden, _ = s.find(t.Context(), before+form[:end], true)
	whole := places[0]
	for _, place := range places {
		if place <= end {
			whole = place
		}
	}
	if whole > 0 {
		if at := firstShown(form[:whole], hidden[len(before):], exact); at >= 0 {
			t.Fatalf("%q in %q cut at %d: byte %d is not hidden", secret, before+form[:end], end, at)
		}
	}

	raw := base64.StdEncoding.EncodeToString([]byte(before + secret + after))
	hidden, _ = s.find(t.Context(), raw, false)
	first, last := (len(before)*8)/6, ((len(before)+len(secret))*8+5)/6
	if at := slices.Index(hidden[first:last], false); at >= 0 {
		t.Fatalf("%q in base64 %q: character %d is not hidden", secret, raw, at)
	}
}

// firstShown does not count a backslash or a space: next to a secret, they can belong
// to the text around it.
func firstShown(form string, hidden []bool, exact bool) int {
	first := 0
	if !exact {
		first = max(0, slices.Index(hidden[:len(form)], true))
	}
	for i := first; i < len(form); i++ {
		if !hidden[i] && strings.IndexByte("\\ \n", form[i]) < 0 {
			return i
		}
	}
	return -1
}

func FuzzNoFormSurvives(f *testing.F) {
	f.Add(`p&ss "w+rd" 9`, "%", "9", []byte{1, 0, 2, 8}, uint(9))
	f.Add("ab12cd34", "%", "", []byte{0}, uint(3))
	f.Add("u0041bcdef", `\`, `"`, []byte{0, 5}, uint(12))
	f.Add("aabaabaaab", "aabaab", "aab", []byte{0, 1}, uint(5))
	f.Add("%41%41%41b", "%41", "%41", []byte{0, 6}, uint(7))
	f.Add("%41%41%41", "%4%41", "", []byte{6, 1, 0, 1, 0, 1}, uint(3))
	f.Fuzz(func(t *testing.T, secret, before, after string, forms []byte, cut uint) {
		// Spaces and backslashes alone can start a match anywhere.
		secret = strings.Join(strings.Fields(secret), " ")
		if len(strings.Trim(secret, `\ `)) >= 8 {
			checkHidden(t, secret, before, after, forms, cut, false)
		}
	})
}

// The same as the fuzz test, with letters that are likely to confuse the search.
func TestNoFormSurvives(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	word := func(n int) string {
		var b strings.Builder
		for range n {
			b.WriteString([]string{"a", "b", "4", "1", "%", "&", ";", "#", `\`, "u", "0", "n", "+", " ", "\n", "é", "😀", "\"", "A", "amp;", "%41"}[random.IntN(21)])
		}
		return b.String()
	}
	rounds := 100_000
	if raceEnabled {
		rounds /= 10
	}
	for range rounds {
		forms := make([]byte, 1+random.IntN(6))
		for i := range forms {
			forms[i] = byte(random.IntN(9))
		}
		checkHidden(t, word(8+random.IntN(8)), word(random.IntN(5)), word(random.IntN(5)), forms, random.UintN(200), true)
	}
}
