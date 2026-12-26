package steps_test

import (
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/steps"
)

func TestAria(t *testing.T) {
	browser := launch(t)
	base := servePages(t, map[string]string{"/": `<title>it's: "a"</title><h1>it's: "a"</h1><ul><li>it's: "a"</li><li>b</li></ul><input aria-label=Code value=1234>`})
	const start = "\n  - goto: /\n  - read: {role: listitem, nth: 0}\n    save_as: first\n"
	for name, tt := range map[string][2]string{
		"the page":   {"  - expect: page\n    aria: |\n      - heading \"{{steps.first}}\"\n      - list:\n          - listitem: \"{{steps.first}}\"\n          - listitem: /^b$/\n", ""},
		"an element": {"  - expect: list\n    aria: |\n      - /children: equal\n      - listitem: /^{{steps.first}}$/\n      - listitem: b\n", ""},
		"a failure": {
			"  - expect: list\n    timeout_ms: 300\n    aria: |\n      - listitem: b\n      - listitem: \"{{steps.first}}\"\n",
			"+ - list:\n    - listitem: \"it's: \\\"a\\\"\"\n+   - listitem: b",
		},
		"a field": {"  - expect: page\n    timeout_ms: 300\n    aria: |\n      - textbox: 123\n", "+ - textbox \"Code\": (not shown)"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := runScript(t, browser, base, start+tt[0])
			if (err != nil) != (tt[1] != "") || err != nil && (!strings.Contains(err.Error(), tt[1]) || strings.Contains(err.Error(), "1234")) {
				t.Error(err)
			}
		})
	}
}

func TestAriaMistakes(t *testing.T) {
	for list, want := range map[string]string{
		"- buton":                "in the list: line 1: there is no element with the role \"buton\"",
		"- heading: a":           "write heading \"a\"",
		"- text: /[a/":           "a [ has no ]",
		"- text: \"{{\"":         "{{ has no closing }}",
		"- text: {{password}}":   "quotes around one that starts with {",
		"- text: '{{steps.id}}'": "no earlier step saves \"id\"",
	} {
		_, err := steps.Parse([]byte("steps:\n  - goto: https://shop.example\n  - expect: page\n    aria: |\n      " + list + "\n"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s", list, err, want)
		}
	}
}

// A value that is empty would match any name.
func TestAriaWithoutValue(t *testing.T) {
	browser := launch(t)
	base := servePages(t, map[string]string{"/": `<button>Save</button>`})
	script, err := steps.Parse([]byte("base_url: " + base + "\ninputs: [name]\nsteps:\n  - goto: /\n  - expect: page\n    timeout_ms: 500\n    aria: |\n      - button \"{{name}}\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	page, err := browser.NewPage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for value, want := range map[string]string{"": "is empty once the names have values", "Save": "", "Sav": "the accessible content is different"} {
		_, err = steps.Run(t.Context(), page, script, steps.Options{Resolve: func(string) (string, bool, error) { return value, false, nil }})
		if (err != nil) != (want != "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", value, err)
		}
	}
}
