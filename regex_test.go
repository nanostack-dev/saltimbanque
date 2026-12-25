package saltimbanque

import (
	"strings"
	"testing"
)

func TestRegexValidation(t *testing.T) {
	for _, c := range []struct{ source, flags, want string }{
		{`^a[/\]()]+(?:b|(?<n>c))(?=d)(?!e)(?<=f)(?<!g)\d{2,}$`, "", ""},
		{`(?i:a)(?-i:b)`, "", ""},
		{`\p{L}\u{1F600}`, "u", ""},
		{``, "gimsy", ""},
		{`\\A \\z`, "", ""},
		{`\Aa`, "", `no \A: use ^`},
		{`a\z`, "", `no \z: use $`},
		{`\Qa.b\E`, "", `no \Q`},
		{`(?i)a`, "", `no (?i): give the flags to RE`},
		{`a(?s-m)b`, "", `no (?s-m)`},
		{`(?P<n>a)`, "", `(?<name>...)`},
		{`(?U:a)`, "", "does not know this group"},
		{`(?>a)`, "", "does not know this group"},
		{`[[:alpha:]]`, "", "[:alpha:]"},
		{`\pL`, "", `\p needs the flag u`},
		{`\pL`, "u", "needs a name in braces"},
		{`\x{41}`, "", `\u{...}`},
		{`(a`, "", "missing )"},
		{`a)`, "", "unmatched )"},
		{`[a`, "", "missing ]"},
		{`a\`, "", "ends with"},
		{`a`, "x", "no flag"},
		{`a`, "ii", "given twice"},
		{`a`, "uv", "exclude each other"},
	} {
		err := Regex{c.source, c.flags}.validate()
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s with %q: %v, want %q", c.source, c.flags, err, c.want)
		}
	}
}

func TestREPanicsOnGoSyntax(t *testing.T) {
	defer func() {
		if message, _ := recover().(string); !strings.Contains(message, `\A`) {
			t.Errorf("recovered %q", message)
		}
	}()
	RE(`\Aa`)
}

func TestRegexLiteral(t *testing.T) {
	for _, c := range []struct{ source, flags, literal, body string }{
		{`a/b[/]\/c`, "", `/a\/b[/]\/c/`, `/a\/b[/]\/c/`},
		{``, "mi", `/(?:)/im`, `/(?:)/im`},
		{"a\nb", "", `/a\nb/`, `/a\nb/`},
		{`a""b`, "", `/a""b/`, `/a\"\"b/`}, // Playwright 1.66.1 escapes only the first quote
		{`x\\"y`, "", `/x\\"y/`, `/x\\\"y/`},
		{`x\"y>>>z`, "", `/x\"y>>>z/`, `/x\"y\>\>>z/`},
		{`"a" >> 'b'`, "u", `/"a" >> 'b'/u`, `/\x22a\x22 \x3e\x3e \x27b\x27/u`},
	} {
		r := Regex{c.source, c.flags}
		if r.literal() != c.literal || r.selectorBody() != c.body {
			t.Errorf("%s: %s and %s", c.source, r.literal(), r.selectorBody())
		}
	}
}
