package aria

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestParse(t *testing.T) {
	for source, want := range map[string]string{
		"- button":                               `{"kind":"role","role":"button"}`,
		"\n\t\t- button \"a\"\n\t\t":             `{"kind":"role","name":"a","role":"button"}`,
		"- button \"a\"\r\n- link\r\n":           `{"children":[{"kind":"role","name":"a","role":"button"},{"kind":"role","role":"link"}],"kind":"role","role":"fragment"}`,
		"\t\t- list:\n\t\t\t- listitem":          `{"children":[{"kind":"role","role":"listitem"}],"kind":"role","role":"list"}`,
		"- text: 1.10":                           `{"kind":"text","text":{"raw":"1.10","normalized":"1.10"}}`,
		"- code: a \u00ad  b\u200b":              `{"children":[{"kind":"text","text":{"raw":"a \u00ad  b\u200b","normalized":"a b"}}],"kind":"role","role":"code"}`,
		"- 'button \"a: \\\"b\\\" \\\\ ''c''\"'": `{"kind":"role","name":"a: \"b\" \\ 'c'","role":"button"}`,
		`- checkbox /a\/b[/\]]c/ [ checked = mixed ][disabled] [expanded=false] [invalid=grammar]`: `{"checked":"mixed","expanded":false,"invalid":"grammar","kind":"role","name":{"pattern":"a\\/b[/\\]]c"},"disabled":true,"role":"checkbox"}`,
		"- link:\n  - /url: /docs/i\n- textbox:\n  - /placeholder: x":                              `{"children":[{"kind":"role","props":{"url":{"raw":"/docs/i","normalized":"/docs/i"}},"role":"link"},{"kind":"role","props":{"placeholder":{"raw":"x","normalized":"x"}},"role":"textbox"}],"kind":"role","role":"fragment"}`,
		"- /children: equal\n- button":                                                             `{"children":[{"kind":"role","role":"button"}],"containerMode":"equal","kind":"role","role":"fragment"}`,
		"- /children: contain\n- button":                                                           `{"kind":"role","role":"button"}`,
		"- list:\n  - /children: deep-equal\n":                                                     `{"containerMode":"deep-equal","kind":"role","role":"list"}`,
		"- |\n  heading    \"a\" [\n     level  =   1   ]\n":                                       `{"kind":"role","level":1,"name":"a","role":"heading"}`,
		"- listitem: a\n  link \"c\": b\n- iframe # not in the template":                           `{"children":[{"children":[{"kind":"text","text":{"raw":"a","normalized":"a"}}],"kind":"role","role":"listitem"},{"children":[{"kind":"text","text":{"raw":"b","normalized":"b"}}],"kind":"role","name":"c","role":"link"},{"kind":"role","role":"iframe"}],"kind":"role","role":"fragment"}`,
	} {
		got, err := Parse(source)
		if err != nil {
			t.Errorf("%q: %v", source, err)
			continue
		}
		data, _ := json.Marshal(got.Root)
		var a, b any
		_ = json.Unmarshal(data, &a)
		if err := json.Unmarshal([]byte(want), &b); err != nil {
			t.Fatal(err)
		}
		if x, y := jsonOf(a), jsonOf(b); x != y {
			t.Errorf("%q: got %s, want %s", source, x, y)
		}
		if again, err := Parse(got.String()); err != nil || raw.ReplaceAllString(jsonOf(again.Root), "") != raw.ReplaceAllString(jsonOf(got.Root), "") {
			t.Errorf("%q is written as %q: %v", source, got, err)
		}
	}
}

var raw = regexp.MustCompile(`"raw":"[^/][^"]*"`)

func jsonOf(v any) string { data, _ := json.Marshal(v); return string(data) }

// Each of these would compare nothing, or never match.
func TestParseRefuses(t *testing.T) {
	for source, want := range map[string]string{
		"":                                  "the template is empty",
		" \n\t\n":                           "the template is empty",
		"# only a comment":                  "the template is empty",
		"button":                            `start each element with "- "`,
		"button: a":                         `start each element with "- "`,
		"- /children: equal":                "the template names no element",
		"[]":                                "the template names no element",
		"- /url: /a":                        "/url belongs below a link",
		"- /url: /a\n- link":                "/url belongs below a link",
		"- heading: a":                      `the text of this element is its name: write heading "a"`,
		"- button: /a/":                     "write button /a/",
		"- heading: a:":                     "mapping values are not allowed",
		"- list:\n\t- list:\n\t  - code":    "indent with tabs or with spaces, not with both",
		"- button\n---\n- link":             "goes on after its list",
		"    - button\n- link":              "goes on after its list",
		"  - button\n  - link\n - link":     "goes on after its list",
		"- button\n...\n]":                  "goes on after its list",
		"- a: &x b\n- *x":                   "the role \"a\"",
		"- code: &x b\n- *x":                "line 2: write an element",
		"- button: {a: b}":                  "line 1: write a text or a list",
		"- [button]":                        "line 1: write an element",
		"- ? [a]\n  : b":                    "write an element before the colon",
		"- buton":                           `line 1: there is no element with the role "buton"`,
		"- none":                            `there is no element with the role "none"`,
		"- fragment":                        `there is no element with the role "fragment"`,
		"- Button":                          `there is no element with the role "Button"`,
		"- \"Save\"":                        `there is no element with the role "Save"`,
		"- 'text'":                          "write the text after a colon",
		"- text \"a\"":                      "write the text after a colon",
		"- text: [a]":                       "text takes a text",
		"- text:":                           "there is nothing after the colon",
		"- text: \" \"":                     "there is nothing after the colon",
		"- text: //":                        "the pattern is empty",
		"- text: /save/i":                   "a pattern takes no flags here",
		"- list:":                           "there is nothing after the colon",
		"- button \"\"":                     "an empty name would match any",
		"- button \" \u200b\"":              "an empty name would match any",
		"- button //":                       "the pattern is empty",
		"- button \"a":                      "the name has no closing quote",
		"- button /a":                       "the pattern has no closing /",
		"- button /a/i":                     `do not know what to do with "i"`,
		"- button Save":                     `do not know what to do with "Save"`,
		"- heading [level=1] \"a\"":         `do not know what to do with "\"a\""`,
		"- heading \"a\"\n  button":         "line 1: do not know what to do with",
		"- button [checked":                 "the attribute checked has no closing ]",
		"- heading [level=a]":               "the value of level is a number",
		"- heading [level=]":                "the value of level is a number",
		"- heading [level]":                 "the value of level is a number",
		"- button [expanded=FALSE]":         `the value of expanded is true, false, not "FALSE"`,
		"- radio [checked=foo]":             `the value of checked is true, false, mixed, not "foo"`,
		"- button [disabled=]":              `not ""`,
		"- radio [checked] [checked=false]": "[checked] is there twice",
		"- heading [bogus]":                 "[bogus] is not compared",
		"- button [ref=e2]":                 "[ref] is not compared: remove it",
		"- button [aria-hidden]":            "[aria-hidden] is not compared: remove it",
		"- iframe:\n  - button":             "what is in an iframe is not compared",
		"- link [checked=false]":            "the role link has no [checked]",
		"- button:\n  - /url: /a":           "/url belongs below a link",
		"- button [active]":                 "use ToBeFocused",
		"- code:\n  - /baseURI: a":          "/baseURI is not compared",
		"- link:\n  - /url:":                "there is nothing after the colon",
		"- link:\n  - /url":                 `the role ""`,
		"- link:\n  - /url: a\n  - /url: b": "line 3: /url is there twice",
		"- link:\n  - /url:\n      - a":     "line 2: /url takes a text",
		"- list:\n  - /children: all":       "/children is contain, equal or deep-equal",
		"- list:\n  - /children: equal\n  - /children: contain": "/children is there twice",
	} {
		_, err := Parse(source)
		if err == nil {
			t.Errorf("%q is accepted", source)
		} else if !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %q, want %q", source, err, want)
		}
	}
}

func TestPatterns(t *testing.T) {
	got, err := Parse("- link /a/:\n  - /url: /b/\n  - text: /c\n- text: /d/")
	if err != nil || strings.Join(got.Patterns, " ") != "a d" {
		t.Error(got.Patterns, err)
	}
}

const page = `[
	{"role": "heading", "name": "A \"b\": c", "level": 1, "text": "x"},
	{"role": "text", "text": "- 1"},
	{"role": "link", "name": "/a/", "ref": "e2", "cursor": "pointer", "url": "/x", "text": "10", "box": {"x": 1, "y": 2, "width": 3000000, "height": 4}},
	{"role": "textbox", "name": "Name", "placeholder": "p", "invalid": "grammar", "text": "typed"},
	{"role": "searchbox", "active": true, "text": "typed"},
	{"role": "list", "ariaHidden": true, "children": ["a # b", {"role": "listitem", "checked": "mixed", "pressed": true}]},
	{"role": "iframe", "baseURI": "about:blank"}
]`

func TestYAML(t *testing.T) {
	tree, err := ReadTree([]byte(page))
	if err != nil {
		t.Fatal(err)
	}
	const want = `- 'heading "A \"b\": c" [level=1]': x
- text: "- 1"
- link "/a/" [ref=e2] [cursor=pointer] [box=1,2,3000000,4]:
  - /url: /x
  - text: "10"
- textbox "Name" [invalid=grammar]:
  - /placeholder: p
  - text: typed
- searchbox [active]: typed
- list [aria-hidden]:
  - text: "a # b"
  - listitem [checked=mixed] [pressed]
- iframe:
  - /baseURI: about:blank`
	if got := tree.YAML(); got != want {
		t.Error(got)
	}
	roles := ""
	tree.Visit(func(element map[string]any) { roles += element["role"].(string) + " " })
	if roles != "heading text link textbox searchbox list listitem iframe " {
		t.Error(roles)
	}
}

// What the renderer writes is the same text for a reader of YAML.
func TestEscape(t *testing.T) {
	for _, s := range []string{
		"", " a", "a ", "a\nb", "-", "- a", "a:", "a: b", "a:b", "a #b", "a#b", "&a", "*a", "]", "?", ",", "!", ">", "|", "@", `"`, "'", "#", "%", "{a}", "[a]", "`",
		"1", "-1", "+1", "1.0", ".5", "1e3", "0x1f", "0o7", "0b1", "y", "NO", "true", "off", "null", "~", ".inf", "-.INF", ".nan", "Infinity", "2026-12-25", "a\tb", "a\x01b", "a\u0085b", "é", `a\b`, "a: 'b'", "=", "<<", "...", "---",
	} {
		var value, key yaml.Node
		if err := yaml.Unmarshal([]byte("- "+escapeValue(s)), &value); err != nil || value.Content[0].Content[0].Value != s {
			t.Errorf("value %q is written as %s: %v", s, escapeValue(s), err)
		}
		if strings.ContainsAny(s, "\n\t\x01\u0085") {
			continue // a key has its texts as JSON
		}
		if err := yaml.Unmarshal([]byte("- "+escapeKey(s)+": a"), &key); err != nil || key.Content[0].Content[0].Content[0].Value != s {
			t.Errorf("key %q is written as %s: %v", s, escapeKey(s), err)
		}
	}
}

func TestDifference(t *testing.T) {
	tree, err := ReadTree([]byte(page))
	if err != nil {
		t.Fatal(err)
	}
	template, err := Parse("- 'heading \"A \\\"b\\\": c\"'\n- textbox [disabled=false]: my own\n- list:\n  - listitem /x/\n")
	if err != nil {
		t.Fatal(err)
	}
	got := template.Difference(tree, func(s string) string { return strings.ReplaceAll(s, "about", "***") })
	const want = `  - 'heading "A \"b\": c" [level=1]': x
- - textbox [disabled=false]: (not shown)
+ - text: "- 1"
+ - link "/a/" [ref=e2] [cursor=pointer] [box=1,2,3000000,4]:
+   - /url: /x
+   - text: "10"
+ - textbox "Name" [invalid=grammar]:
+   - /placeholder: p
+   - text: (not shown)
+ - searchbox [active]: (not shown)
  - list [aria-hidden]:
-   - listitem /x/
+   - text: "a # b"
+   - listitem [checked=mixed] [pressed]
+ - iframe:
+   - /baseURI: ***:blank`
	if got != want {
		t.Error(got)
	}

	tree = Tree{map[string]any{"role": "button", "name": "it's: mine"}}
	got = template.Difference(tree, func(s string) string { return strings.ReplaceAll(s, "it's: mine", "***") })
	if !strings.Contains(got, `+ - 'button "***"'`) {
		t.Error(got)
	}

	long := Tree{strings.Repeat("a", 1000)}
	for range 5000 {
		long = append(long, map[string]any{"role": "button"})
	}
	got = template.Difference(long, func(s string) string { return s })
	if lines := strings.Split(got, "\n"); len(lines) != 61 || len(got) > 2000 || !strings.HasPrefix(lines[60], "... and ") {
		t.Error(len(lines), len(got), lines[len(lines)-1])
	}
}

func TestExpand(t *testing.T) {
	template, err := Parse(`- /children: equal
- button "{{a}}"
- 'button /{{a}} [/] \\\//'
- link "x":
  - /url: "{{a}}"
  - text: "/^{{a}}/"
  - text: "{{path}}"
- code: "{{a}}"
`)
	if err != nil {
		t.Fatal(err)
	}
	value := `a "b" 'c': \ /`
	expanded, err := template.Expand(func(text string, isPattern bool) (string, error) {
		text = strings.ReplaceAll(text, "{{path}}", "/a.b/")
		if isPattern {
			return strings.ReplaceAll(text, "{{a}}", regexp.QuoteMeta(value)), nil
		}
		return strings.ReplaceAll(text, "{{a}}", value), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(expanded)
	if err != nil {
		t.Fatal(expanded, err)
	}
	children := again.Root["children"].([]Node)
	if again.Root["containerMode"] != "equal" || children[0]["name"] != value || children[1]["name"] != (Pattern{`a "b" 'c': \\ \/ [/] \\\/`}) {
		t.Error(expanded)
	}
	inside := children[2]["children"].([]Node)
	if children[2]["props"].(map[string]text)["url"].Raw != value || inside[0]["text"].(text).Raw != `/^a "b" 'c': \\ //` || inside[1]["text"].(text).Raw != `/^/a\.b/$/` {
		t.Error(expanded)
	}

	if _, err := template.Expand(func(string, bool) (string, error) { return "", errors.New("no such name") }); err == nil {
		t.Error("the error is lost")
	}
	// A long name of the page is left out. One of the template would then match any.
	template, err = Parse("- button " + jsonOf(strings.Repeat("a", 1100)))
	if err != nil || len(template.String()) < 1100 {
		t.Error(err, template)
	}
}
