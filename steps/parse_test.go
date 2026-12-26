package steps

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

func shop(t testing.TB) string {
	t.Helper()
	data, err := os.ReadFile("testdata/shop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func mustParse(t testing.TB, source string) *Script {
	t.Helper()
	s, err := Parse([]byte(source))
	if err != nil {
		t.Fatalf("Parse:\n%v\n%s", err, source)
	}
	return s
}

func TestParseReadsEveryKey(t *testing.T) {
	s := mustParse(t, shop(t))
	if len(s.Steps) != 28 {
		t.Fatalf("got %d steps", len(s.Steps))
	}
	used := map[string]bool{}
	for i := range s.Steps {
		for _, f := range setFields(stepFields, &s.Steps[i]) {
			used[f.name] = true
		}
	}
	for _, name := range names(stepFields) {
		if !used[name] && name != "state" && name != "text" && name != "index" && name != "attribute" && name != "secret" && name != "mock" && name != "responds" {
			t.Errorf("the example never uses %s", name)
		}
	}
	cvc := s.Steps[9]
	if *cvc.Value != "007" || len(cvc.Frame) != 2 || cvc.Frame[1].CSS != "iframe[name=cvc]" {
		t.Errorf("got %+v", cvc)
	}
	if want := (&Target{Role: "textbox", Name: Is("CVC")}); !reflect.DeepEqual(cvc.Fill, want) {
		t.Errorf("got %+v", cvc.Fill)
	}
}

func TestMarshalGivesTheSameFile(t *testing.T) {
	source := shop(t)
	out, err := Marshal(mustParse(t, source))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != source {
		t.Errorf("got\n%s", out)
	}
}

func TestJSONKeepsTheScript(t *testing.T) {
	s := mustParse(t, shop(t))
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back Script
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s, &back) {
		t.Errorf("JSON changed the script: %s", data)
	}
	// The JSON form uses the same keys and shapes as YAML, so Parse reads it too.
	if fromYAML := mustParse(t, string(data)); !reflect.DeepEqual(s, fromYAML) {
		t.Error("Parse reads the JSON form differently")
	}
}

// JSON goes through the decoder of YAML: the same mistakes, with a place.
func TestJSONRefusesWhatYAMLRefuses(t *testing.T) {
	for step, want := range map[string]string{
		`{"expect":"status","contain":"Paid"}`:        `unknown key "contain", did you mean contains?`,
		`{"expect":"status","contains":""}`:           `the text is empty`,
		`{"expect":"status","stat":"hidden"}`:         `unknown key "stat", did you mean state?`,
		`{"expect":"status","text":null}`:             `null means no value: remove the key, or quote it: "null"`,
		`{"expect":"status","text":"a","text":"b"}`:   `"text" is written twice, first on line 3`,
		`{"click":{"rolle":"button"}}`:                `unknown target key "rolle", did you mean role?`,
		`{"click":"button","dialog":{"accept":true}}`: `write accept, dismiss or {accept: "text for the prompt"}`,
	} {
		source := "{\"steps\":[{\"goto\":\"https://a.example\"},\n\n " + step + "\n]}"
		_, err := Parse([]byte(source))
		var problems Problems
		if !errors.As(err, &problems) || len(problems) != 1 || problems[0].Message != want || problems[0].Line != 3 || problems[0].Column < 3 {
			t.Errorf("%s\n got %v\nwant 3:x: %s", step, err, want)
			continue
		}
		want, _, _ = strings.Cut(want, ", first on line")
		var s Script
		err = json.Unmarshal([]byte(source), &s)
		if path := problems[0].Path; err == nil || !strings.HasPrefix(path, "steps[1]") || err.Error() != path+": "+want {
			t.Errorf("Unmarshal gives %v", err)
		}
		if err := json.Unmarshal([]byte(step), &Step{}); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("Unmarshal of one step gives %v", err)
		}
	}
	for _, source := range []string{`{"steps":[],"stepz":1}`, `null`, `[]`, `{"steps":null}`} {
		if err := json.Unmarshal([]byte(source), &Script{}); err == nil {
			t.Errorf("Unmarshal accepts %s", source)
		}
	}
}

// Encoders of other languages write "\/" and two \u escapes for one character,
// which the YAML parser refuses.
func TestParseReadsAnyJSONText(t *testing.T) {
	s := mustParse(t, "\ufeff\n{\"steps\": [{\"goto\": \"https:\\/\\/a.example\"}, {\"fill\": \"textbox\",\r\n\t\"value\": \"\\ud83d\\ude00 # \u0085?\"}]}")
	if s.Steps[0].Goto != "https://a.example" || *s.Steps[1].Value != "\U0001F600 # \u0085?" {
		t.Errorf("got %+v", s.Steps)
	}
	_, err := Parse([]byte("{\"name\": \"é\", \"step\":\n  []}"))
	if want := "1:1: the script has no steps: write \"steps:\" and a list\n1:15: unknown key \"step\", did you mean steps?"; err == nil || !strings.HasSuffix(want, err.Error()) {
		t.Errorf("got %v", err)
	}
}

// The JSON decoder puts U+FFFD in place of what is no character.
func TestJSONRefusesWhatIsNoText(t *testing.T) {
	for value, refused := range map[string]bool{
		"a\xffb": true, `a\ud800b`: true, `\udc00\ud800`: true, "\uFFFD": false, `\uFFFD`: false, `\ud83d\ude00`: false,
	} {
		source := `{"steps":[{"fill":"textbox","value":"` + value + `"}]}`
		_, err := Parse([]byte(source))
		if refused != (err != nil) || refused && err.Error() != "1:37: the text is not valid UTF-8" {
			t.Errorf("Parse of %q: %v", value, err)
		}
		var s Script
		if err := json.Unmarshal([]byte(source), &s); err != nil || refused != (s.Validate() != nil) {
			t.Errorf("Unmarshal of %q: %v, %v", value, err, s.Validate())
		}
	}
}

func TestValuesKeepTheirSpelling(t *testing.T) {
	for source, want := range map[string]string{
		`007`: "007", `1e3`: "1e3", `2026-12-24`: "2026-12-24", `yes`: "yes", `true`: "true", `0x10`: "0x10",
		`""`: "", `"null"`: "null", `' a '`: " a ", `"a\nb"`: "a\nb", `5  # five`: "5", `a#b`: "a#b",
		`'it''s'`: "it's", `1_000`: "1_000", "|-\n      two\n      lines": "two\nlines",
	} {
		s := mustParse(t, "steps:\n  - fill: textbox\n    value: "+source+"\n")
		if got := *s.Steps[0].Value; got != want {
			t.Errorf("%s: got %q, want %q", source, got, want)
		}
	}
}

// Each case is the text after "steps:\n", and the exact problems.
func TestMistakes(t *testing.T) {
	tests := []struct{ name, source, want string }{
		// The YAML traps of the format.
		{"comment in a name", `  - click: button "Order #5"`,
			`2:12: " #" starts a comment, so the value ends at "button \"Order": put the whole value in single quotes: 'button "Order #5"'`},
		{"comment with a space", `  - click: button "Order # 5"`,
			`2:12: " #" starts a comment, so the value ends at "button \"Order": put the whole value in single quotes: 'button "Order # 5"'`},
		{"colon in a name", `  - click: button "Total: 5"`,
			`2:12: ": " inside a value needs quotes: put the whole value in single quotes: 'button "Total: 5"'`},
		{"colon in a later step", "  - goto: https://a.example\n  - click: button \"A\"\n    name: Total: 5",
			`4:11: ": " inside a value needs quotes: put the whole value in single quotes: 'Total: 5'`},
		{"template without quotes", "  - fill: textbox\n    value: {{x}}",
			`3:12: {{x}} without quotes is a YAML map: quote it: "{{x}}"`},
		{"template and text without quotes", "  - goto: {{base}}/login",
			`2:11: {{ without quotes starts a YAML map: quote it: "{{base}}/login"`},
		{"template in a flow map", `  - click: {label: {{x}}}`,
			`2:20: {{x}} without quotes is a YAML map: quote it: "{{x}}"`},
		{"template as a target", `  - click: {{x}}`,
			`2:12: {{x}} without quotes is a YAML map: quote it: "{{x}}"`},
		{"no value", "  - fill: textbox\n    value:",
			`3:11: the value is missing: write "" for an empty text`},
		{"null value", "  - fill: textbox\n    value: null",
			`3:12: null means no value: remove the key, or quote it: "null"`},
		{"value is a comment", "  - fill: textbox\n    value: #fff",
			`3:11: #fff is a comment here: quote it: "#fff"`},
		{"glued comment in a value", "  - fill: textbox\n    value: hunter #2",
			`3:12: " #" starts a comment, so the value ends at "hunter": put the whole value in single quotes: 'hunter #2'`},
		{"at sign", "  - fill: textbox\n    value: @ada",
			`3:12: a value cannot start with @: quote it: "@ada"`},
		{"star", "  - fill: textbox\n    value: *ada",
			`3:12: a value cannot start with *: quote it: "*ada"`},
		{"anchor", "  - fill: textbox\n    value: &a b",
			`3:12: YAML anchors and aliases are not supported: for a text that starts with &, quote it: "&a"`},
		{"tag", "  - fill: textbox\n    value: !important now",
			`3:12: !important is a YAML tag: quote the text: "!important now"`},
		{"tab", "\t- goto: https://a.example", `2:1: indent with spaces, not with a tab`},
		{"text after a quote", "  - fill: textbox\n    value: \"a\" b",
			`3:12: there is text after the closing quote: write '"a" b'`},
		{"colon in a flow map", `  - click: {role: button, name: Total: 5}`,
			`2:33: the text needs quotes: "Total: 5"`},
		{"duplicate key", "  - fill: textbox\n    value: a\n    value: b",
			`4:5: "value" is written twice, first on line 3`},

		{"question mark in a flow map", "  - goto: https://a.example\n  - click: {text: Forgot password?}",
			`3:19: the text needs quotes: "Forgot password?"`},
		{"question mark in a list", "  - click: button\n    frame: [{title: Pay}, {title: Ready?}]",
			`3:35: the text needs quotes: "Ready?"`},
		{"brackets in a flow map", "  - goto: https://a.example\n  - click: {css: input[name=a], nth: 0}",
			`3:18: the text needs quotes: "input[name=a]"`},
		{"at sign in a flow map", "  - goto: https://a.example\n  - click: {text: @ada}",
			`3:19: the text needs quotes: "@ada"`},
		{"hash in a flow map", `  - click: {text: Order # 12}`, `2:19: the text needs quotes: "Order # 12"`},
		{"template and text in a flow map", `  - click: {text: {{a}} items, nth: 0}`, `2:19: the text needs quotes: "{{a}} items"`},
		{"apostrophe in a flow map", `  - click: {text: 'it's', nth: 0}`,
			`2:19: there is text after the closing quote: write '''it''s'''`},
		{"text after a list", "  - fill: textbox\n    value: [draft] hello\n  - click: button",
			`3:12: there is text after the closing ]: put the whole value in quotes: '[draft] hello'`},
		{"no closing brace", "  - click: {text: Save\n  - click: button", `2:12: the { has no closing bracket`},
		{"comma in a flow map", `  - click: {text: Hello, world}`,
			`2:26: a comma ends the text inside { }: put the text in quotes: "Hello, world"`},
		{"no space after a colon", `  - click: {text:Save}`, `2:13: put a space after the colon: text: Save`},
		{"apostrophe in single quotes", "  - fill: textbox\n    value: 'it's'",
			`3:12: there is text after the closing quote: write "it's"`},
		{"quotes in double quotes", "  - fill: textbox\n    value: \"say \"hi\"\"",
			`3:12: there is text after the closing quote: write 'say "hi"'`},
		{"backslash in double quotes", "  - expect: status\n    matches: \"\\d+\"",
			`3:14: \d has no meaning in double quotes: use single quotes: '\d+'`},
		{"quote never closed", "  - fill: textbox\n    value: \"abc\n  - click: button \"A\"",
			`3:12: the text has no closing "`},
		{"dash", "  - fill: textbox\n    value: - 5", `3:12: a value cannot start with "- ": quote it: "- 5"`},
		{"option not under its verb", "  - goto: https://a.example\n  - click: button\n  timeout_ms: 5",
			`4:3: timeout_ms is an option of click: put 4 spaces before it, not 2`},
		{"option too far under its verb", "  - goto: https://a.example\n  - click: button \"A\"\n      timeout_ms: 5",
			`4:7: timeout_ms is an option of click: put 4 spaces before it, not 6`},
		{"step without a dash", "  - goto: https://a.example\n  click: button", `3:3: a step starts with "- ": write "- click: ..."`},
		{"comment after one space", "  - fill: textbox\n    value: Order # 12",
			`3:12: " #" starts a comment, so the value ends at "Order": put the whole value in single quotes: 'Order # 12', or only the text before a comment: 'Order' # 12`},
		{"spaces after a comment", "  - fill: textbox\n    value: Order # 12  ",
			`3:12: " #" starts a comment, so the value ends at "Order": put the whole value in single quotes: 'Order # 12', or only the text before a comment: 'Order' # 12`},
		{"tab after a comment, and a line break of Windows", "  - fill: textbox\n    value: Order # 12\t\r\n  - press: Tab\r",
			`3:12: " #" starts a comment, so the value ends at "Order": put the whole value in single quotes: 'Order # 12', or only the text before a comment: 'Order' # 12`},
		{"comment of two lines", "  - fill: textbox\n    value: Order # 12\n           # and more",
			`3:12: " #" starts a comment, so the value ends at "Order": put the whole value in single quotes: 'Order # 12', or only the text before a comment: 'Order' # 12`},
		{"space after a glued comment", "  - fill: textbox\n    value: hunter #2 ",
			`3:12: " #" starts a comment, so the value ends at "hunter": put the whole value in single quotes: 'hunter #2'`},
		{"comment after two lines", "  - fill: textbox\n    value: Order\n      no # 12",
			`3:12: " #" starts a comment, so the value ends at "Order no": put the whole value in single quotes: 'Order no # 12', or only the text before a comment: 'Order no' # 12`},
		{"a mistake after a block of text", "  - fill: textbox\n    value: |\n      a: b: c\n      'it's'\n  - click: {text: Ready?}",
			`6:19: the text needs quotes: "Ready?"`},
		{"unknown YAML mistake", "  - click: button\n    name: a\n     b: c",
			`4:6: this is not valid YAML, near this line: mapping values are not allowed in this context. A text that holds : # ? , [ ] { or } needs quotes`},

		// Targets.
		{"plain text target", `  - click: Sign in`,
			`2:12: "Sign in" is plain text, not a target: write button "Sign in" or {text: "Sign in"}`},
		{"role in upper case", `  - click: Button "Sign in"`,
			`2:12: unknown role "Button", did you mean button?`},
		{"unknown role", `  - click: buton "Sign in"`,
			`2:12: unknown role "buton", did you mean button?`},
		{"single quotes", `  - click: button 'Sign in'`,
			`2:12: put the name in double quotes: button "Sign in"`},
		{"no quotes", `  - click: button Sign in`,
			`2:12: put the name in double quotes: button "Sign in"`},
		{"quotes of a text editor", `  - click: button “Sign in”`, `2:12: put the name in double quotes: button "Sign in"`},
		{"French quotes", `  - click: button « Envoyer »`, `2:12: put the name in double quotes: button "Envoyer"`},
		{"quotes inside a text", `  - click: Say “hi”`,
			`2:12: "Say “hi”" is plain text, not a target: write button "Say “hi”" or {text: "Say “hi”"}`},
		{"element on lines of its own", "  - click:\n    role: button",
			"2:11: the element is missing: write it after the colon, such as button \"Sign in\" or {label: Password}\n" +
				`3:5: unknown key "role": there is no role here: write it in the element, such as {role: button, name: Save}`},
		{"label under the verb", "  - click: button\n    label: Email",
			`3:5: unknown key "label": there is no label here: write it in the element, such as {label: Password}`},
		{"css as short form", "  - click: .menu > a",
			`2:12: ".menu > a" is not a target: for a CSS selector write {css: ".menu > a"}`},
		{"attributes of a snapshot", `  - click: heading "A" [level=1]`,
			`2:12: remove [level=1]: a target is a role and a name, heading "A"`},
		{"two finders", `  - click: {label: a, css: b}`,
			`2:23: a target has one of label and css, not both: use within or has_text to narrow it`},
		{"name without role", `  - click: {name: Save}`,
			"2:12: a target needs one of role, label, placeholder, text, testid, alt, title, css\n" +
				`2:13: name needs role, such as {role: button, name: Save}`},
		{"unknown target key", `  - click: {testId: a}`, `2:13: unknown target key "testId", did you mean testid?`},
		{"unknown role in a map", `  - click: {role: buton}`, `2:19: unknown role "buton", did you mean button?`},
		{"template in css", `  - click: {css: "#a{{x}}"}`, `2:18: css cannot hold a {{template}}`},
		{"exact with css", `  - click: {css: a, exact: false}`, `2:21: exact has no text to apply to`},
		{"contains in a target", `  - click: {text: {contains: a}}`,
			`2:19: contains is not for targets: write the text and add "exact: false"`},
		{"selector chain", `  - click: {css: "a >> b"}`, `2:18: >> is not CSS: use within to search inside an element`},

		// Steps.
		{"no verb", `  - name: a`,
			`2:5: a step needs a verb: goto, click, fill, press, select, check, uncheck, hover, upload, drag, expect, read, screenshot, clock, mock`},
		{"two verbs", "  - click: button\n    hover: button",
			`3:5: a step has one verb, this one has click and hover: start a new step with "- "`},
		{"unknown verb", `  - tap: button`, `2:5: unknown key "tap", did you mean click?`},
		{"fixed wait", `  - sleep: 5`, `2:5: unknown key "sleep": there is no fixed wait: every step waits for its element, and expect waits until the page shows something`},
		{"typo in an option", "  - fill: textbox\n    vlaue: a", `3:5: unknown key "vlaue", did you mean value?`},
		{"colon missing", `  - click button`, `2:5: put a colon and a space after the verb: "- click: ..."`},
		{"wrong option", "  - fill: textbox\n    value: a\n    dialog: accept",
			`4:5: fill has no option dialog, it belongs to goto, click, press, drag: fill accepts value, within, frame, page, timeout_ms, name`},
		{"missing value", `  - fill: textbox`, `2:5: fill needs value`},
		{"two operators", "  - expect: status\n    text: a\n    count: 1",
			`4:5: expect checks one thing, not text and count: write two steps`},
		{"page without check", `  - expect: page`, `2:5: expect: page needs one of url, title, aria`},
		{"select twice", "  - select: listbox\n    option: a\n    index: 1", `2:5: select needs one of option, value, index`},
		{"unknown state", "  - expect: status\n    state: visble", `3:12: unknown state "visble", did you mean visible?`},
		{"optional without limit", "  - click: button\n    optional: true",
			`3:5: optional needs timeout_ms: how long to look for the element`},
		{"optional check", "  - expect: button\n    optional: true",
			`3:5: expect has no option optional, it belongs to click: expect accepts state, text, contains, matches, value, count, aria, within, frame, page, timeout_ms, name`},
		{"optional with effect", "  - click: button\n    optional: true\n    timeout_ms: 5\n    opens: a",
			`3:5: a click with dialog, opens or downloads cannot be optional`},
		{"page never opened", "  - click: link\n    opens: receipt\n  - click: link\n    page: receit",
			`5:11: no earlier step opens page "receit", did you mean receipt?`},
		{"page used too early", "  - click: link\n    page: a\n    opens: a",
			`3:11: no earlier step opens page "a": the click that opens it needs opens: a`},
		{"saved twice", "  - read: status\n    save_as: a\n  - read: status\n    save_as: a",
			`5:14: "a" is used twice: each name is given once`},
		{"value never saved", "  - fill: textbox\n    value: '{{steps.id}}'",
			`3:12: no earlier step saves "id": a read step needs save_as: id`},
		{"value used by its own step", "  - read: '{text: x}'\n    save_as: id",
			`2:11: "{text: x}" is plain text, not a target: write button "{text: x}" or {text: "{text: x}"}`},
		{"open template", "  - fill: textbox\n    value: 'a {{b'", `3:12: {{ has no closing }}`},
		{"template in a name", "  - screenshot: 'a{{b}}'", `2:17: screenshot cannot hold a {{template}}`},
		{"path in files", "  - upload: button\n    files: [/etc/passwd]",
			`3:13: "/etc/passwd" is a path: files are names that the program running the script knows`},
		{"key name", `  - press: enter`, `2:12: unknown key "enter", did you mean Enter?`},
		{"chord", `  - press: Ctrl+A`, `2:12: unknown modifier "Ctrl", did you mean Control?`},
		{"text in press", `  - press: hello world`, `2:12: unknown key "hello world": to type a text use fill`},
		{"timeout zero", "  - click: button\n    timeout_ms: 0", `3:17: the limit is 0: remove the key to use the default limit`},
		{"timeout with unit", "  - click: button\n    timeout_ms: 5s", `3:17: "5s" is not a number of milliseconds: write 5000`},
		{"boolean", "  - click: button\n    timeout_ms: 5\n    optional: yes", `4:15: write true or false, not "yes"`},

		{"dialog with true", "  - click: button\n    dialog: {accept: true}",
			`3:13: write accept, dismiss or {accept: "text for the prompt"}`},
		{"no name for a picture", `  - screenshot:`, `2:16: write a name after screenshot, such as screenshot: paid`},
		{"true as a name", "  - click: button\n    opens: true", `3:12: write a name after opens, such as opens: receipt`},
		{"one name for a list", "  - upload: button\n    files: a.png", `3:12: write a list: [a.png]`},
		{"spaces in a chord", `  - press: Control + A`, `2:12: write the keys without spaces: Control+A`},

		// Words from other tools.
		{"clicks", "  - click: button\n    clicks: 2", `3:5: unknown key "clicks", did you mean count?`},
		{"file", "  - upload: button\n    file: a", `3:5: unknown key "file", did you mean files?`},
		{"reload", `  - reload: true`, `2:5: unknown key "reload": there is no reload step: write goto with the same address`},
		{"reload alone", `  - reload`, `2:5: unknown step "reload": there is no reload step: write goto with the same address`},
		{"back", `  - back: true`, `2:5: unknown key "back": there is no back step: click a link of the page, or write goto with the address`},
		{"wait_for", `  - wait_for: button`, `2:5: unknown key "wait_for", did you mean expect?`},
		{"double_click", `  - double_click: button`, `2:5: unknown key "double_click", did you mean click with count: 2?`},
		{"right_click", `  - right_click: button`, `2:5: unknown key "right_click", did you mean click with button: right?`},
		{"drag without an end", "  - drag: button", "2:5: drag needs one of to, by"},
		{"drag with two ends", "  - drag: button\n    to: link\n    by: {x: 1, y: 1}", "2:5: drag needs one of to, by"},
		{"drag that goes nowhere", "  - drag: button\n    by: {x: 0, y: 0}", "3:9: a drag by 0, 0 goes nowhere"},
		{"drag too far", "  - drag: button\n    by: {x: 1, y: 1e9}", `3:19: "1e9" is not a number of pixels`},
		{"drag with half a way", "  - drag: button\n    by: {x: 10}", "3:9: write both x and y: {x: 10, y: 5}"},
		{"drag with a word of another tool", "  - drag: button\n    target: link", `3:5: unknown key "target", did you mean to?`},
		{"to under another verb", "  - click: button\n    to: link", "3:5: click has no option to, it belongs to drag: click accepts button, count, modifiers, position, dialog, opens, downloads, responds, optional, within, frame, page, timeout_ms, name"},
		{"scroll", `  - scroll: button`, `2:5: unknown key "scroll": there is no scroll step: every step scrolls to its element`},
		{"focus", `  - focus: button`, `2:5: unknown key "focus": there is no focus step: fill focuses its element, and so does press with on`},
		{"submit", `  - submit: button`, `2:5: unknown key "submit", did you mean click on the button, or press: Enter?`},
		{"not", "  - expect: button\n    not: visible", `3:5: unknown key "not", did you mean state: hidden?`},
		{"visible", "  - expect: button\n    visible: true", `3:5: unknown key "visible", did you mean state: visible?`},
		{"equals", "  - expect: button\n    equals: a", `3:5: unknown key "equals", did you mean text?`},
		{"text for value", "  - fill: textbox\n    text: a", `3:5: fill has no option text, did you mean value?`},
		{"level", `  - click: {role: heading, name: A, level: 2}`,
			`2:37: unknown target key "level": there is no level: a heading is found by its name`},
		{"a word nobody uses", `  - frobnicate: a`,
			`2:5: unknown key "frobnicate", use one of goto, click, fill, press, select, check, uncheck, hover, upload, drag, expect, read, screenshot, clock, mock`},
		{"an option nobody uses", "  - fill: textbox\n    frobnicate: a",
			`3:5: unknown key "frobnicate", use one of value, within, frame, page, timeout_ms, name`},
		{"text as a role", `  - expect: text "Welcome"`, `2:13: "text" is not a role: write {text: "Welcome"}`},
		{"test id as a role", `  - expect: test_id "a"`, `2:13: "test_id" is not a role: write {testid: "a"}`},
		{"role as a key", `  - click: {button: Sign in}`, `2:13: "button" is a role: write button "Sign in"`},
		{"unknown role without help", `  - click: frobnicator "a"`,
			`2:12: unknown role "frobnicator": write a role such as button, link, textbox or heading, or {text: "a"}`},
		{"options on the line of the target", `  - click: button "Edit" within row "Ada"`,
			`2:12: remove within row "Ada": write button "Edit" here, and each option on its own line below`},
		{"saved value without steps.", "  - read: status\n    save_as: orderId\n  - fill: textbox\n    value: '{{orderId}}'",
			`5:12: write {{steps.orderId}} for the value that an earlier step saved, not {{orderId}}`},
		{"address as an element", "  - expect: https://a.example",
			`2:13: to check the address write "expect: page", and "url: https://a.example" on the next line`},
		{"page in upper case", "  - expect: Page\n    url: https://a.example", `2:13: write "expect: page" in lower case`},
		{"text of a page", "  - expect: page\n    contains: Hello",
			`3:5: expect: page checks url or title: for a text on the page write expect: {text: Welcome, exact: false}`},
		{"wildcard", "  - expect: page\n    url: '**/dashboard'",
			`3:10: * is not a wildcard: write a part of the address, {contains: "/dashboard"}, or a pattern, {matches: "/orders/\\d+$"}`},

		// Addresses.
		{"file address", `  - goto: file:///etc/passwd`, `2:11: goto accepts only http, https and about:blank, not "file:"`},
		{"script address", `  - goto: "javascript:alert(1)"`, `2:11: goto accepts only http, https and about:blank, not "javascript:"`},
		{"relative without base", `  - goto: /login`,
			`2:11: "/login" is a relative address: set base_url at the top of the file, or write the whole address`},
		{"no scheme", `  - goto: shop.example/login`, `2:11: write the whole address: https://shop.example/login`},
		{"port without scheme", `  - goto: localhost:3000/a`, `2:11: write http:// or https:// before "localhost:3000/a"`},

		// Patterns.
		{"bad pattern", "  - expect: status\n    matches: 'a(b'", `3:14: a ( has no )`},
		{"go syntax", "  - expect: status\n    matches: '(?i)a'", `3:14: JavaScript has no group "(?i)"`},
		{"no group", "  - read: status\n    save_as: a\n    matches: '\\d+'",
			`4:14: the pattern needs exactly one group ( ) around the text to save, it has 0`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte("steps:\n" + tt.source + "\n"))
			if err == nil {
				t.Fatal("no error")
			}
			if err.Error() != tt.want {
				t.Errorf("\n got %s\nwant %s", err, tt.want)
			}
		})
	}
}

// Nodes from another parser come without the file, so the spaces are not known.
func TestCommentWithoutTheFile(t *testing.T) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte("steps:\n  - fill: textbox\n    value: Order # 12\n  - fill: textbox\n    value: 'Order' # 12\n"), &doc); err != nil {
		t.Fatal(err)
	}
	d := newDecoder()
	d.script(doc.Content[0])
	if len(d.problems) != 1 || d.problems[0].Line != 3 {
		t.Errorf("got %v", d.problems)
	}
}

func TestMistakesAtTheTop(t *testing.T) {
	for source, want := range map[string]string{
		"":                            `1:1: the file is empty: write "steps:" and a list of steps`,
		"# only a comment\n":          `1:1: the file is empty: write "steps:" and a list of steps`,
		"- goto: https://a.example\n": `1:1: write "steps:" above the list`,
		"name: a\n":                   `1:1: the script has no steps: write "steps:" and a list`,
		"steps: []\n":                 `1:8: the script has no steps: write "steps:" and a list`,
		"steps:\n  goto: a\n":         `2:3: steps is a list: start each step with "- "`,
		"step:\n  - goto: a\n":        `1:1: unknown key "step", did you mean steps?`,
		"\xff":                        `1:1: the file is not UTF-8 text`,
		"viewport: big\nsteps:\n  - screenshot: a\n":                                                                       `1:11: write width x height, such as 1280x720`,
		"viewport: 0x5\nsteps:\n  - screenshot: a\n":                                                                       `1:11: width and height go from 1 to 16384`,
		"viewport: 9000x9000\nsteps:\n  - screenshot: a\n":                                                                 `1:11: 9000x9000 has more than 25 million pixels`,
		"base_url: ftp://a\nsteps:\n  - goto: /a\n":                                                                        `1:11: goto accepts only http, https and about:blank, not "ftp:"`,
		"device: Pixel 7\nviewport: 3000x3000\nsteps:\n  - screenshot: a\n":                                                `2:11: 3000x3000 has more than 25 million pixels`,
		"device: pixel7\nsteps:\n  - screenshot: a\n":                                                                      `1:9: there is no device "pixel7", did you mean "Pixel 7"?`,
		"color_scheme: black\nsteps:\n  - screenshot: a\n":                                                                 `1:15: unknown color_scheme "black", use one of light, dark, no-preference`,
		"clock: 2026-12-24\nsteps:\n  - screenshot: a\n":                                                                   `1:8: "2026-12-24" is no time with a time zone: write one such as 2026-12-24T09:00:00Z or 2026-12-24T09:00:00-05:00`,
		"clock: 2026-12-24T09:00:00\nsteps:\n  - screenshot: a\n":                                                          `1:8: "2026-12-24T09:00:00" is no time with a time zone: write one such as 2026-12-24T09:00:00Z or 2026-12-24T09:00:00-05:00`,
		"steps:\n  - clock: 30m\n":                                                                                         `2:12: write one change, such as {fast_forward: 30m} or {pause_at: 2026-12-24T10:00:00Z}`,
		"steps:\n  - clock: {}\n":                                                                                          `2:12: write one change, such as {fast_forward: 30m} or {pause_at: 2026-12-24T10:00:00Z}`,
		"steps:\n  - clock: {fast_forward: 30}\n":                                                                          `2:27: 30 has no unit: write 30s or 30m`,
		"steps:\n  - clock: {run_for: -5s}\n":                                                                              `2:22: time goes on: use system_time to set the date back`,
		"steps:\n  - clock: {run_for: soon}\n":                                                                             `2:22: "soon" is no duration: write one such as 30s, 5m or 1h30m`,
		"steps:\n  - clock: {pause_at: 10h}\n":                                                                             `2:23: "10h" is no time with a time zone: write one such as 2026-12-24T09:00:00Z or 2026-12-24T09:00:00-05:00`,
		"steps:\n  - clock: {resume: false}\n":                                                                             `2:21: write resume: true, or pause_at with a time`,
		"steps:\n  - clock: {run_for: 5s, resume: true}\n":                                                                 `2:12: write one change, such as {fast_forward: 30m} or {pause_at: 2026-12-24T10:00:00Z}`,
		"steps:\n  - clock: {tick: 5s}\n":                                                                                  `2:13: unknown key "tick", did you mean run_for?`,
		"steps:\n  - clock: {run_for: }\n":                                                                                 `2:22: the value is missing: write it after the colon`,
		"steps:\n  - clock: {run_for: 5s}\n    dialog: accept\n":                                                           `3:5: clock has no option dialog, it belongs to goto, click, press, drag: clock accepts timeout_ms, name`,
		"geolocation: Paris\nsteps:\n  - screenshot: a\n":                                                                  `1:14: write both numbers: {latitude: 48.85, longitude: 2.35}`,
		"geolocation: {latitude: 5}\nsteps:\n  - screenshot: a\n":                                                          `1:14: write both numbers: {latitude: 48.85, longitude: 2.35}`,
		"geolocation: {latitude: 95, longitude: 5}\nsteps:\n  - screenshot: a\n":                                           `1:14: a latitude goes from -90 to 90`,
		"geolocation: {latitude: 5, longitude: east}\nsteps:\n  - screenshot: a\n":                                         `1:39: "east" is not a number of degrees`,
		"permissions: camera\nsteps:\n  - screenshot: a\n":                                                                 `1:14: write a list: [camera]`,
		"permissions: [camera, clipboard]\nsteps:\n  - screenshot: a\n":                                                    `1:23: unknown permission "clipboard", use one of ` + strings.Join(driver.Permissions, ", "),
		"locale: french\nsteps:\n  - screenshot: a\n":                                                                      `1:9: "french" is not a language: write a code such as fr or fr-CA`,
		"locale: fr_CA\nsteps:\n  - screenshot: a\n":                                                                       `1:9: "fr_CA" is not a language: write a code such as fr or fr-CA`,
		"locale: x\nsteps:\n  - screenshot: a\n":                                                                           `1:9: "x" is not a language: write a code such as fr or fr-CA`,
		"locale: zh-yue\nsteps:\n  - screenshot: a\n":                                                                      `1:9: "zh-yue" is not a language: write a code such as fr or fr-CA`,
		"timezone: posixrules\nsteps:\n  - screenshot: a\n":                                                                `1:11: "posixrules" is not a time zone: write a region and a city, such as Europe/Paris`,
		"timezone: Paris\nsteps:\n  - screenshot: a\n":                                                                     `1:11: "Paris" is not a time zone: write a region and a city, such as Europe/Paris`,
		"timezone: Local\nsteps:\n  - screenshot: a\n":                                                                     `1:11: "Local" is not a time zone: write a region and a city, such as Europe/Paris`,
		"overlays: button\nsteps:\n  - screenshot: a\n":                                                                    `1:11: overlays is a list: start each one with "- when: ..."`,
		"overlays: []\nsteps:\n  - screenshot: a\n":                                                                        `1:11: the list is empty`,
		"overlays:\n  - when: button\nsteps:\n  - screenshot: a\n":                                                         `2:5: an overlay needs click, such as {when: dialog "Cookies", click: button "Reject all"}`,
		"overlays:\n  - when: button\n    close: button\nsteps:\n  - screenshot: a\n":                                      `3:5: unknown key "close", did you mean click?`,
		"overlays:\n  - when: button\n    click: {css: a, text: b}\nsteps:\n  - screenshot: a\n":                           `3:13: a target has one of text and css, not both: use within or has_text to narrow it`,
		"overlays:\n  - when: button\n    click: {text: '{{steps.a}}'}\nsteps:\n  - screenshot: a\n":                       `3:19: no earlier step saves "a": a read step needs save_as: a`,
		"overlays:\n" + strings.Repeat("  - {when: button, click: button}\n", 21) + "steps:\n  - screenshot: a\n":          `2:3: the list has more than 20 entries: name only what comes at any time, and write a step for the rest`,
		"variables: {a: b}\nsteps:\n  - screenshot: a\n":                                                                   `1:1: unknown key "variables", did you mean inputs?`,
		"inputs: [orderId]\nsteps:\n  - read: status\n    save_as: orderId\n  - fill: textbox\n    value: '{{orderid}}'\n": `6:12: {{orderid}} is not in inputs, did you mean {{orderId}}?`,
		"inputs: [email]\nsteps:\n  - fill: textbox\n    value: '{{emial}}'\n":                                             `4:12: {{emial}} is not in inputs, did you mean {{email}}?`,
		"inputs: [email]\nsteps:\n  - fill: textbox\n    value: '{{other}}'\n":                                             `4:12: {{other}} is not in inputs: add it to the list`,
		"steps:\n  - goto: https://a.example\n---\nsteps: []\n":                                                            `3:1: the file holds a second document: remove the "---" line`,
	} {
		if _, err := Parse([]byte(source)); err == nil || err.Error() != want {
			t.Errorf("%q\n got %v\nwant %s", source, err, want)
		}
	}
}

func TestAllMistakesAreReported(t *testing.T) {
	_, err := Parse([]byte("steps:\n  - tap: a\n  - click: Sign in\n  - fill: textbox\n"))
	var problems Problems
	if !errors.As(err, &problems) || len(problems) != 3 {
		t.Fatalf("got %v", err)
	}
	if p := problems[1]; p.Line != 3 || p.Column != 12 || p.Path != "steps[1].click" {
		t.Errorf("got %+v", p)
	}
}

func TestValidateNamesThePath(t *testing.T) {
	s := &Script{Steps: []Step{{Click: &Target{Role: "button"}}, {Click: &Target{Role: "nope"}, Opens: "a b"}}}
	want := "steps[1].click.role: unknown role \"nope\", did you mean none?\n" +
		"steps[1].opens: \"a b\" is not a name: use letters, digits, _ and -, and start with a letter"
	if err := s.Validate(); err == nil || err.Error() != want {
		t.Errorf("\n got %v\nwant %s", err, want)
	}
	if _, err := Marshal(s); err == nil {
		t.Error("Marshal accepts a script that is not valid")
	}
}

func TestValidateRefusesBrokenGoValues(t *testing.T) {
	for name, step := range map[string]Step{
		"empty step":      {},
		"empty target":    {Click: &Target{}},
		"empty subject":   {Expect: &Subject{}},
		"page and target": {Expect: &Subject{Page: true, Target: &Target{Role: "button"}}, URL: Is("https://a.example")},
		"empty text":      {Click: &Target{Label: &Text{}}},
		"two texts":       {Click: &Target{Label: &Text{Is: "a", Matches: "b"}}},
		"dismiss text":    {Click: &Target{Role: "button"}, Dialog: &Answer{Text: new(string)}},
		"negative limit":  {Click: &Target{Role: "button"}, TimeoutMS: -1},
		"bad UTF-8":       {Click: &Target{CSS: "\xff"}},
		"empty frame":     {Click: &Target{Role: "button"}, Frame: Frames{{}}},
	} {
		if err := (&Script{Steps: []Step{step}}).Validate(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestReferences(t *testing.T) {
	got := strings.Join(mustParse(t, shop(t)).References(), " ")
	if got != "shopUrl email password runId" {
		t.Errorf("got %s", got)
	}
}

// Every key that the tables allow templates in must be rewritten.
func TestRewriteCoversEveryTemplateField(t *testing.T) {
	const mark = "{{x}}"
	text := func() *Text { return Is(mark) }
	full := func() *Target {
		return &Target{Name: text(), Label: text(), Placeholder: text(), Text: text(), TestID: mark, Alt: text(), Title: text(), HasText: text()}
	}
	value := mark
	s := Step{
		Goto: mark, Click: full(), Fill: full(), Select: full(), Check: full(), Uncheck: full(), Hover: full(), Drag: full(), To: full(),
		Upload: full(), Expect: &Subject{Target: full()}, Read: full(), Value: &value, On: full(), Option: mark,
		Dialog: &Answer{Accept: true, Text: &value}, Text: &value, Contains: mark, Matches: mark, Aria: "- button \"" + mark + "\": " + quote(mark),
		URL: text(), Title: text(), Within: full(), Frame: Frames{*full()}, Name: mark, Responds: &Response{URL: mark},
		Mock: &Mock{URL: mark, Body: &value, JSON: json.RawMessage(`{"a": ["{{x}}"]}`), Headers: map[string]string{"X": mark}},
	}
	for _, f := range stepFields {
		if f.templates && f.get(&s) == nil {
			t.Errorf("the test does not set %s", f.name)
		}
	}
	out, err := rewrite(s, func(string, bool) (string, error) { return "done", nil })
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(out)
	if strings.Contains(string(data), mark) {
		t.Errorf("left a template: %s", data)
	}
	if data, _ := json.Marshal(s); strings.Contains(string(data), "done") {
		t.Errorf("rewrite changed its input: %s", data)
	}
}

// Two spaces make a comment, whatever stands at its end or below it.
func TestCommentsWithSpacesAndLines(t *testing.T) {
	for _, comment := range []string{"  # a", "  # a  ", "\t# a\t", "   # a \r", "  # a\n           # b", "  # a \n           # b "} {
		s, err := Parse([]byte("steps:\n  - fill: textbox\n    value: Order" + comment + "\n  - press: Tab\n"))
		if err != nil {
			t.Errorf("%q: %v", comment, err)
		} else if s.Steps[0].Value == nil || *s.Steps[0].Value != "Order" {
			t.Errorf("%q: %v", comment, s.Steps[0].Value)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(shop(f))
	f.Add("steps:\n  - click: button \"Order #5\"\n")
	f.Add("steps:\n  - fill: {label: {matches: \"a\\\\d\"}}\n    value: {{x}}\n")
	f.Add("steps:\n  - click: button \"a\"\n    dialog: {accept: 'x: y'}\n    position: {x: 1e2, y: -0}\n")
	f.Add(`{"steps": [{"click": "button", "position": {"x": 1, "y": 2.5}}, {"fill": {"css": "\\/"}, "value": ""}]}`)
	breaks := strings.NewReplacer("\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")
	f.Fuzz(func(t *testing.T, source string) {
		s, err := Parse([]byte(source))
		if err != nil {
			var problems Problems
			if !errors.As(err, &problems) || len(problems) == 0 {
				t.Fatalf("not a list of problems: %v", err)
			}
			for _, p := range problems {
				if p.Line < 1 || p.Column < 1 || p.Message == "" || p.Line > strings.Count(breaks.Replace(source), "\n")+1 {
					t.Fatalf("bad position %+v", p)
				}
			}
			return
		}
		out, err := Marshal(s)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		back, err := Parse(out)
		if err != nil {
			t.Fatalf("Parse(Marshal): %v\n%s", err, out)
		}
		if !reflect.DeepEqual(s, back) {
			t.Fatalf("changed by Marshal:\n%s", out)
		}
	})
}

func TestParseNodeKeepsTheLinesOfTheFile(t *testing.T) {
	var file struct{ Browser yaml.Node }
	read := func(source string) (*Script, error) {
		if err := yaml.Unmarshal([]byte(source), &file); err != nil {
			t.Fatal(err)
		}
		return ParseNode([]byte(source), &file.Browser)
	}
	script, err := read("title: x\nbrowser:\n  steps:\n    - goto: https://example.com\n")
	if err != nil || script.Steps[0].Goto != "https://example.com" {
		t.Fatalf("got %+v, %v", script, err)
	}
	for source, line := range map[string]int{
		"title: x\nbrowser:\n  steps:\n    - goto: https://example.com\n    - clik: button\n": 5,
		"title: &a x\nbrowser:\n  steps:\n    - goto: *a\n":                                   4,
		"title: x\nbrowser:\n  timeout_ms: soon\n  steps:\n    - goto: https://example.com\n": 3,
	} {
		_, err = read(source)
		problems, ok := errors.AsType[Problems](err)
		if !ok || problems[0].Line != line {
			t.Errorf("%q: got %v, want a problem on line %d", source, err, line)
		}
	}
}

// saltimbanque check and a server that uses ParseNode must agree.
func TestParseNodeReadsComments(t *testing.T) {
	list := func(before string) string {
		return `flows:
  - browser:
      name: Buy a plan` + before + `# a
      inputs:
        - password` + before + `# b
      steps:
        - click:
            css: a` + before + `# c
        - fill: textbox "N"
          value: Ada` + before + `# the name
        - select: combobox
          option: Canada
            and more` + before + `# d
`
	}
	read := func(source string, withSource bool) error {
		var file struct{ Flows []struct{ Browser yaml.Node } }
		if err := yaml.Unmarshal([]byte(source), &file); err != nil {
			t.Fatal(err)
		}
		data := []byte(source)
		if !withSource {
			data = nil
		}
		_, err := ParseNode(data, &file.Flows[0].Browser)
		return err
	}
	if err := read(list("  "), true); err != nil {
		t.Errorf("two spaces: %v", err)
	}
	for name, err := range map[string]error{"one space": read(list(" "), true), "no source": read(list("  "), false)} {
		if problems, _ := errors.AsType[Problems](err); len(problems) != 5 {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A node that a program has built has no line.
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "Ada", LineComment: "# a"}
	list1 := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Value: "name"}, n}}
	if _, err := ParseNode([]byte("name: Ada # a\n"), list1); err == nil {
		t.Error("no error for a script without steps")
	}
}
