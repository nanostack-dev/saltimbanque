package steps

import (
	"encoding/json"
	goflag "flag"
	"fmt"
	"math"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var update = goflag.Bool("update", false, "write schema/steps.schema.json")

const schemaFile = "../schema/steps.schema.json"

func TestSchemaFileIsCurrent(t *testing.T) {
	if *update {
		if err := os.WriteFile(schemaFile, Schema(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(schemaFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(Schema()) {
		t.Error("the schema file is old: run go test ./steps -run TestSchemaFileIsCurrent -update")
	}
}

// The schema and the parser must agree on shapes.
func TestSchemaAgreesWithParse(t *testing.T) {
	check := newSchemaCheck(t)
	valid := []string{
		shop(t),
		"steps:\n  - goto: https://a.example\n  - fill: textbox\n    value: 007\n",
		"steps:\n  - expect: button \"a \\\"b\\\"\"\n    state: hidden\n",
		"steps:\n  - select: listbox\n    index: 0\n  - press: Enter\n",
		"steps:\n  - click: {text: 5}\n    dialog: dismiss\n",
		"clock: 2026-12-24T09:00:00Z\nsteps:\n  - clock: {pause_at: 2026-12-24T09:00:00.5-05:00}\n  - clock: {resume: true}\n  - clock: {run_for: 1h30m0.5s}\n",
	}
	for _, source := range valid {
		mustParse(t, source)
		if err := check.document(t, source); err != nil {
			t.Errorf("the schema refuses a valid file: %v\n%s", err, source)
		}
	}
	for _, step := range []string{
		"tap: button", "click: Sign in", "click: buton", "click: {label: a, css: b}", "click: {name: a}",
		"click: {role: buton}", "click: {text: {contains: a}}", "click: button\n    hover: link", "name: a",
		"fill: textbox", "fill: textbox\n    value: a\n    dialog: accept", "fill: textbox\n    value: [a]",
		"expect: status\n    text: a\n    count: 1", "expect: page", "expect: page\n    url: a\n    title: b",
		"expect: page\n    state: visible", "expect: status\n    state: shown", "select: listbox",
		"select: listbox\n    option: a\n    index: 1", "click: button\n    optional: true", "read: status",
		"click: button\n    timeout_ms: 0", "click: button\n    timeout_ms: 5s", "click: button\n    position: {x: 1}",
		"click: button\n    dialog: ok", "click: button\n    modifiers: [Ctrl]", "upload: button\n    files: []",
		"screenshot: a b", "read: status\n    save_as: 5", "click: button\n    frame: []",
		"clock: 30m", "clock: {}", "clock: {run_for: 30}", "clock: {run_for: -30s}", "clock: {resume: false}", "clock: {pause_at: '2026-12-24'}", "clock: {run_for: 5s, resume: true}",
	} {
		source := "steps:\n  - " + step + "\n"
		if _, err := Parse([]byte(source)); err == nil {
			t.Errorf("Parse accepts %q", step)
		}
		if err := check.document(t, source); err == nil {
			t.Errorf("the schema accepts %q", step)
		}
	}
	if check.document(t, "stepz: []\n") == nil || check.document(t, "steps: []\n") == nil {
		t.Error("the schema accepts a file without steps")
	}
}

// schemaCheck validates the part of JSON Schema that Schema uses, and fails on
// any other keyword.
type schemaCheck struct{ root map[string]any }

func newSchemaCheck(t *testing.T) schemaCheck {
	var c schemaCheck
	if err := json.Unmarshal(Schema(), &c.root); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c schemaCheck) document(t *testing.T, source string) error {
	var v any
	if err := yaml.Unmarshal([]byte(source), &v); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return c.check(c.root, v, "")
}

func (c schemaCheck) count(schemas any, v any, at string) (int, error) {
	n, first := 0, error(nil)
	for _, s := range schemas.([]any) {
		if err := c.check(s.(map[string]any), v, at); err == nil {
			n++
		} else if first == nil {
			first = err
		}
	}
	return n, first
}

func (c schemaCheck) check(schema map[string]any, v any, at string) error {
	for keyword, want := range schema {
		if err := c.keyword(schema, keyword, want, v, at); err != nil {
			return err
		}
	}
	return nil
}

func (c schemaCheck) keyword(schema map[string]any, keyword string, want, v any, at string) error {
	bad := func(ok bool) error {
		if ok {
			return nil
		}
		return fmt.Errorf("%s: %v is not %s %v", at, v, keyword, want)
	}
	m, _ := v.(map[string]any)
	list, isList := v.([]any)
	number, isNumber := v.(float64)
	text, isText := v.(string)
	switch keyword {
	case "$schema", "$id", "title", "description", "definitions":
		return nil
	case "$ref":
		name := strings.TrimPrefix(want.(string), "#/definitions/")
		return c.check(c.root["definitions"].(map[string]any)[name].(map[string]any), v, at)
	case "type":
		types, ok := want.([]any)
		if !ok {
			types = []any{want}
		}
		return bad(slices.ContainsFunc(types, func(name any) bool { return isType(name.(string), v) }))
	case "enum":
		return bad(slices.Contains(want.([]any), v))
	case "const":
		return bad(reflect.DeepEqual(want, v))
	case "pattern":
		return bad(!isText || regexp.MustCompile(want.(string)).MatchString(text))
	case "minimum":
		return bad(!isNumber || number >= want.(float64))
	case "maximum":
		return bad(!isNumber || number <= want.(float64))
	case "maxItems":
		return bad(!isList || float64(len(list)) <= want.(float64))
	case "minItems":
		return bad(!isList || float64(len(list)) >= want.(float64))
	case "items":
		for i, item := range list {
			if err := c.check(want.(map[string]any), item, fmt.Sprintf("%s[%d]", at, i)); err != nil {
				return err
			}
		}
		return nil
	case "required":
		return bad(m == nil || !slices.ContainsFunc(want.([]any), func(k any) bool { return m[k.(string)] == nil }))
	case "properties":
		for k, s := range want.(map[string]any) {
			if value, ok := m[k]; ok {
				if err := c.check(s.(map[string]any), value, at+"."+k); err != nil {
					return err
				}
			}
		}
		return nil
	case "additionalProperties":
		known := schema["properties"].(map[string]any)
		for k := range m {
			if _, ok := known[k]; !ok {
				return fmt.Errorf("%s: unknown key %s", at, k)
			}
		}
		return nil
	case "dependencies":
		for k, needs := range want.(map[string]any) {
			if m[k] != nil && slices.ContainsFunc(needs.([]any), func(n any) bool { return m[n.(string)] == nil }) {
				return bad(false)
			}
		}
		return nil
	case "allOf":
		n, err := c.count(want, v, at)
		if n == len(want.([]any)) {
			return nil
		}
		return err
	case "anyOf":
		n, _ := c.count(want, v, at)
		return bad(n > 0)
	case "oneOf":
		n, _ := c.count(want, v, at)
		if n == 1 {
			return nil
		}
		return fmt.Errorf("%s: %v matches %d forms, not one", at, v, n)
	case "not":
		return bad(c.check(want.(map[string]any), v, at) != nil)
	}
	return fmt.Errorf("the test does not know the keyword %s", keyword)
}

func isType(name string, v any) bool {
	switch v := v.(type) {
	case string:
		return name == "string"
	case bool:
		return name == "boolean"
	case float64:
		return name == "number" || name == "integer" && v == math.Trunc(v)
	case []any:
		return name == "array"
	case map[string]any:
		return name == "object"
	}
	return false
}
