package steps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/bridge"
)

func TestFailOnPageErrorsSetting(t *testing.T) {
	for source, want := range map[string]*FailOnPageErrors{
		"name: a":                    nil,
		"fail_on_page_errors: false": nil,
		"fail_on_page_errors: true":  {},
		"fail_on_page_errors: {}":    {},
		"fail_on_page_errors:\n  allow:\n    - 'TypeError: a is null'\n    - {contains: ResizeObserver}\n    - {matches: '^Loading chunk \\d+'}": {
			Allow: []Text{{Is: "TypeError: a is null"}, {Contains: "ResizeObserver"}, {Matches: `^Loading chunk \d+`}},
		},
		`fail_on_page_errors: {"allow": ["{{text}}"]}`: {Allow: []Text{{Is: "{{text}}"}}},
	} {
		script, err := Parse([]byte(source + oneStep))
		if err != nil {
			t.Errorf("%s: %v", source, err)
			continue
		}
		if !reflect.DeepEqual(script.FailOnPageErrors, want) {
			t.Errorf("%s: %+v, want %+v", source, script.FailOnPageErrors, want)
		}
		checkRoundTrip(t, script)
		if err := newSchemaCheck(t).document(t, source+oneStep); err != nil {
			t.Errorf("the schema refuses %s: %v", source, err)
		}
	}
}

func TestMistakesInFailOnPageErrors(t *testing.T) {
	const usage = `write true, or {allow: ["the text of an error"]}, not `
	for source, want := range map[string]string{
		"fail_on_page_errors: yes":                                          `1:22: ` + usage + `"yes"`,
		"fail_on_page_errors:":                                              `1:21: ` + usage + `an empty value`,
		"fail_on_page_errors: [a]":                                          `1:22: ` + usage + `a list`,
		"fail_on_page_errors: {ignore: [a]}":                                `1:23: unknown key "ignore", did you mean allow?`,
		"fail_on_page_errors: {allow: a}":                                   `1:30: want a list, such as ["TypeError: x is null", {contains: a part of the text}]`,
		"fail_on_page_errors: {allow: []}":                                  `1:30: the list is empty`,
		"fail_on_page_errors: {allow: ['']}":                                `1:31: the text is empty`,
		"fail_on_page_errors: {allow: [{regex: a}]}":                        `1:32: unknown key "regex", did you mean matches?`,
		"fail_on_page_errors: {allow: [a, {matches: '('}]}":                 `1:34: a ( has no )`,
		"page_errors: fail":                                                 `1:1: unknown key "page_errors", did you mean fail_on_page_errors?`,
		"failOnPageErrors: true":                                            `1:1: unknown key "failOnPageErrors", did you mean fail_on_page_errors?`,
		"fail_on_page_errors: {allow: ['{{steps.a}}']}":                     `1:31: no earlier step saves "a": a read step needs save_as: a`,
		"fail_on_page_errors: {allow: [" + strings.Repeat("a,", 101) + "]}": `1:30: the list has 101 entries, the limit is 100: use a pattern for errors that are alike`,
	} {
		if _, err := Parse([]byte(source + oneStep)); err == nil || err.Error() != want {
			t.Errorf("%s\n got %v\nwant %s", source, err, want)
		}
	}
	if err := (&Script{FailOnPageErrors: &FailOnPageErrors{Allow: []Text{{}}}, Steps: []Step{{Screenshot: "a"}}}).Validate(); err == nil || err.Error() != "fail_on_page_errors.allow[0]: the text is empty" {
		t.Errorf("got %v", err)
	}
}

// A program that keeps the setting in a form of its own reads the same JSON.
func TestFailOnPageErrorsInJSON(t *testing.T) {
	var node struct {
		Errors *FailOnPageErrors `json:"errors,omitempty"`
	}
	for source, want := range map[string]string{
		`{}`:               `{}`,
		`{"errors": null}`: `{}`,
		`{"errors": true}`: `{"errors":{}}`,
		`{"errors": {"allow": ["a", {"contains": "b"}, {"matches": "c"}]}}`: `{"errors":{"allow":["a",{"contains":"b"},{"matches":"c"}]}}`,
	} {
		node.Errors = nil
		if err := json.Unmarshal([]byte(source), &node); err != nil {
			t.Errorf("%s: %v", source, err)
		}
		if out, err := json.Marshal(node); err != nil || string(out) != want {
			t.Errorf("%s: %s, %v", source, out, err)
		}
	}
	if err := json.Unmarshal([]byte(`{"errors": false}`), &node); err == nil || !strings.Contains(err.Error(), "leave the key out") {
		t.Errorf("got %v", err)
	}
}

// failing returns a page that has these errors during the calls that they name.
func failing(during map[string][]bridge.PageError) *fakePage {
	p := newFake()
	p.on = func(_ context.Context, call string) error {
		for _, e := range during[call] {
			p.failed(p, e)
		}
		return nil
	}
	return p
}

var isNull = bridge.PageError{Name: "TypeError", Message: "a is\n  null", URL: "https://shop.example/app.js", Line: 12, Column: 7, Stack: "TypeError: a is null\n    at pay"}

func TestPageErrorFailsItsStep(t *testing.T) {
	const list = "steps:\n  - hover: link\n  - click: button\n    name: Pay\n  - hover: link\n"
	const at = "TypeError: a is null (https://shop.example/app.js:12:7)"
	boom := bridge.PageError{Message: "boom"}
	for name, tt := range map[string]struct {
		setting  string
		errs     []bridge.PageError
		statuses string
		want     string
	}{
		"off":            {"name: a", []bridge.PageError{isNull}, "passed passed passed", ""},
		"false":          {"fail_on_page_errors: false", []bridge.PageError{isNull}, "passed passed passed", ""},
		"none":           {"fail_on_page_errors: true", nil, "passed passed passed", ""},
		"one":            {"fail_on_page_errors: true", []bridge.PageError{isNull}, "passed failed not_run", "an uncaught error in the page: " + at + "\nwhen it is expected, add it to allow in fail_on_page_errors"},
		"again":          {"fail_on_page_errors: true", []bridge.PageError{isNull, isNull}, "passed failed not_run", "an uncaught error in the page: " + at + ", 2 times\nwhen it is expected, add it to allow in fail_on_page_errors"},
		"two":            {"fail_on_page_errors: true", []bridge.PageError{isNull, boom}, "passed failed not_run", "2 uncaught errors in the page:\n  - " + at + "\n  - boom\nwhen it is expected, add it to allow in fail_on_page_errors"},
		"whole text":     {"fail_on_page_errors: {allow: ['TypeError: a is null']}", []bridge.PageError{isNull}, "passed passed passed", ""},
		"not the name":   {"fail_on_page_errors: {allow: [a is null]}", []bridge.PageError{isNull}, "passed failed not_run", "an uncaught error in the page: " + at + "\nwhen it is expected, add it to allow in fail_on_page_errors"},
		"a part":         {"fail_on_page_errors: {allow: [{contains: a is null}]}", []bridge.PageError{isNull}, "passed passed passed", ""},
		"a pattern":      {"fail_on_page_errors: {allow: [b, {matches: '^Type.*null$'}]}", []bridge.PageError{isNull}, "passed passed passed", ""},
		"not all":        {"fail_on_page_errors: {allow: [{contains: a is null}]}", []bridge.PageError{isNull, boom}, "passed failed not_run", "an uncaught error in the page: boom\nwhen it is expected, add it to allow in fail_on_page_errors"},
		"an empty text":  {"fail_on_page_errors: true", []bridge.PageError{{URL: "https://shop.example/app.js", Line: 1, Column: 2}}, "passed failed not_run", "an uncaught error in the page: an error without a text (https://shop.example/app.js:1:2)\nwhen it is expected, add it to allow in fail_on_page_errors"},
		"allowed empty":  {"fail_on_page_errors: {allow: [an error without a text]}", []bridge.PageError{{}}, "passed passed passed", ""},
		"without a text": {"fail_on_page_errors: true", []bridge.PageError{{Name: "Error"}}, "passed failed not_run", "an uncaught error in the page: Error\nwhen it is expected, add it to allow in fail_on_page_errors"},
	} {
		t.Run(name, func(t *testing.T) {
			p := failing(map[string][]bridge.PageError{"click button": tt.errs})
			res, err := run(t.Context(), p, mustParse(t, tt.setting+"\n"+list), Options{ScreenshotOnFailure: true})
			if got := statuses(res); got != tt.statuses || res.Steps[1].Error != tt.want {
				t.Errorf("got %s, %q\nwant %q", got, res.Steps[1].Error, tt.want)
			}
			if p.hears.Load() != nil {
				t.Error("the run still listens")
			}
			if tt.want == "" {
				if err != nil || res.Status != Passed || res.PageErrors != nil {
					t.Errorf("got %v, %+v", err, res)
				}
				return
			}
			failed, ok := errors.AsType[*StepError](err)
			if !ok || failed.Index != 1 || !errors.Is(err, ErrPageError) || err.Error() != "step 2 (Pay: click button): "+tt.want {
				t.Errorf("got %v", err)
			}
			if len(res.Screenshots) != 1 {
				t.Errorf("%d pictures of the failure", len(res.Screenshots))
			}
		})
	}
	p := failing(map[string][]bridge.PageError{"click button": {isNull}})
	res, _ := run(t.Context(), p, mustParse(t, "fail_on_page_errors: true\n"+list), Options{})
	want := []PageError{{Step: 1, Message: "TypeError: a is null", Times: 1, URL: isNull.URL, Line: 12, Column: 7, Stack: isNull.Stack}}
	if !reflect.DeepEqual(res.PageErrors, want) {
		t.Errorf("got %+v", res.PageErrors)
	}
}

// The step says why it failed itself, and what the page did wrong meanwhile, which can be the cause.
func TestPageErrorBesideAFailure(t *testing.T) {
	p := failing(map[string][]bridge.PageError{"click button": {isNull}})
	fail := p.on
	p.on = func(ctx context.Context, call string) error {
		_ = fail(ctx, call)
		if call != "click button" {
			return nil
		}
		return &saltimbanque.Error{Op: "click", Kind: saltimbanque.ErrNotFound, Reason: "no element matches"}
	}
	res, err := run(t.Context(), p, mustParse(t, "fail_on_page_errors: true\nsteps:\n  - click: button\n"), Options{ScreenshotOnFailure: true})
	want := "no element matches\nbesides, there was an uncaught error in the page: TypeError: a is null (https://shop.example/app.js:12:7)"
	if res.Steps[0].Error != want || !errors.Is(err, ErrPageError) || !errors.Is(err, saltimbanque.ErrNotFound) || len(res.Screenshots) != 1 {
		t.Errorf("got %v", err)
	}
	// A click that is not needed is skipped, but the error counts.
	res, err = run(t.Context(), p, mustParse(t, "fail_on_page_errors: true\nsteps:\n  - click: button\n    optional: true\n    timeout_ms: 10\n"), Options{})
	if res.Steps[0].Status != Failed || !errors.Is(err, ErrPageError) || errors.Is(err, saltimbanque.ErrNotFound) || len(res.Steps[0].Warnings) != 1 {
		t.Errorf("got %v, %+v", err, res.Steps[0])
	}
}

// A page that computes cannot compare a pattern that only a browser knows. Then the error counts.
func TestPatternThatCannotBeCompared(t *testing.T) {
	p := failing(map[string][]bridge.PageError{"click button": {isNull}})
	fail := p.on
	p.on = func(ctx context.Context, call string) error {
		if call == "find null$" {
			return context.DeadlineExceeded
		}
		return fail(ctx, call)
	}
	_, err := run(t.Context(), p, mustParse(t, "fail_on_page_errors: {allow: [{matches: null$}]}\nsteps:\n  - click: button\n"), Options{})
	if err == nil || !strings.Contains(err.Error(), `; the pattern "null$" could not be compared: context deadline exceeded`) {
		t.Errorf("got %v", err)
	}
}

// The time limit of the file still tells that it was the reason.
func TestPageErrorWhenTheTimeIsOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newFake()
		p.on = func(ctx context.Context, _ string) error {
			p.failed(p, isNull)
			<-ctx.Done()
			return ctx.Err()
		}
		_, err := run(t.Context(), p, mustParse(t, "fail_on_page_errors: true\ntimeout_ms: 50\nsteps:\n  - click: button\n"), Options{})
		if !errors.Is(err, ErrTimeout) || !errors.Is(err, ErrPageError) || !strings.Contains(err.Error(), "TypeError: a is null") {
			t.Errorf("got %v", err)
		}
	})
}

// After the last step the page has a moment, then the run is over.
func TestPageErrorAfterTheLastStep(t *testing.T) {
	for after, want := range map[time.Duration]Status{0: Failed, settleLimit - 1: Failed, settleLimit + 1: Passed} {
		synctest.Test(t, func(t *testing.T) {
			p := newFake()
			p.on = func(_ context.Context, call string) error {
				if call == "click button" {
					time.AfterFunc(after, func() { p.failed(p, isNull) })
				}
				return nil
			}
			var last StepResult
			res, _ := run(t.Context(), p, mustParse(t, "fail_on_page_errors: true\nsteps:\n  - click: button\n"), Options{OnStep: func(s StepResult) { last = s }})
			time.Sleep(time.Second)
			if res.Status != want || last.Status != want {
				t.Errorf("after %s: %s, and the program heard %s", after, res.Status, last.Status)
			}
		})
	}
}

func TestSecretsInPageErrors(t *testing.T) {
	secret := "swordfish-42"
	leak := bridge.PageError{Name: "Error", Message: "no login for " + secret, URL: "https://shop.example/a.js?key=" + secret, Line: 1, Column: 1, Stack: "Error: " + secret}
	p := failing(map[string][]bridge.PageError{"fill textbox = " + secret + " (secret)": {leak}})
	p.next = p.child("receipt")
	res, err := run(t.Context(), p, mustParse(t, "fail_on_page_errors: {allow: ['x{{secret}}']}\nsteps:\n  - fill: textbox\n    value: '{{secret}}'\n"), Options{Resolve: fromMap(map[string]string{"secret": secret})})
	report, _ := json.Marshal(res)
	if err == nil || !strings.Contains(err.Error(), "Error: no login for ***") || strings.Contains(err.Error()+string(report), secret) {
		t.Errorf("%v\n%s", err, report)
	}
	// Nobody knows yet what this step reads, so nobody can cover it.
	p = failing(map[string][]bridge.PageError{"read status ": {leak}})
	res, err = run(t.Context(), p, mustParse(t, "fail_on_page_errors: true\nsteps:\n  - read: status\n    attribute: b\n    save_as: a\n    secret: true\n    timeout_ms: 30\n"), Options{})
	report, _ = json.Marshal(res)
	if err == nil || strings.Contains(err.Error(), "no login") {
		t.Errorf("%v\n%s", err, report)
	}
}

// Only the pages of the run count: that of the start, and those that open.
func TestPageErrorsOfOtherPages(t *testing.T) {
	p := newFake()
	other, opened := p.child("other"), p.child("receipt")
	*p.all = append(*p.all, other)
	p.next = opened
	p.on = func(_ context.Context, call string) error {
		p.failed(other, isNull)
		if call == "click button" {
			p.failed(opened, isNull)
		}
		return nil
	}
	res, err := run(t.Context(), p, mustParse(t, "fail_on_page_errors: true\nsteps:\n  - hover: link\n  - click: button\n    opens: receipt\n"), Options{})
	if statuses(res) != "passed failed" || !strings.Contains(err.Error(), "(https://shop.example/app.js:12:7), on page receipt\n") || res.PageErrors[0].Page != "receipt" {
		t.Errorf("got %v, %+v", err, res.PageErrors)
	}
}

// Two pages can have the same error in turn, such as two tabs that lost their server.
func TestSamePageErrorInTwoPages(t *testing.T) {
	p := newFake()
	opened := p.child("receipt")
	p.next = opened
	p.on = func(_ context.Context, call string) error {
		if call == "click button" {
			for range 30 {
				p.failed(p, isNull)
				p.failed(opened, isNull)
			}
		}
		return nil
	}
	res, err := run(t.Context(), p, mustParse(t, "fail_on_page_errors: true\nsteps:\n  - click: button\n    opens: receipt\n"), Options{})
	if err == nil || !strings.Contains(err.Error(), "60 uncaught errors") || len(res.PageErrors) != 2 || res.PageErrors[0].Times != 30 || res.PageErrors[1].Times != 30 {
		t.Errorf("got %v, %d errors", err, len(res.PageErrors))
	}
}

// A page can fail faster than anybody reads.
func TestManyPageErrors(t *testing.T) {
	var many []bridge.PageError
	for i := range maxErrors + 5 {
		many = append(many, bridge.PageError{Name: "Error", Message: fmt.Sprint("number ", i)})
	}
	p := failing(map[string][]bridge.PageError{"click button": many})
	const script = "fail_on_page_errors: {allow: [{contains: number}]}\nsteps:\n  - click: button\n"
	res, err := run(t.Context(), p, mustParse(t, script), Options{})
	if err == nil || !strings.Contains(err.Error(), "more different errors than can be compared") || len(res.PageErrors) != 1 {
		t.Errorf("errors that nobody has compared: %v", err)
	}
	p = failing(map[string][]bridge.PageError{"click button": many[:maxErrors]})
	if _, err = run(t.Context(), p, mustParse(t, script), Options{}); err != nil {
		t.Error(err)
	}
	res, err = run(t.Context(), p, mustParse(t, "fail_on_page_errors: true\nsteps:\n  - click: button\n"), Options{})
	if err == nil || !strings.Contains(err.Error(), "1000 uncaught errors") || !strings.Contains(err.Error(), "- and 990 others") || len(res.PageErrors) != maxKept {
		t.Errorf("%d errors: %v", len(res.PageErrors), err)
	}
	if !slices.ContainsFunc(res.Steps[0].Warnings, func(w string) bool { return strings.Contains(w, "950 page errors") }) {
		t.Errorf("warnings %q", res.Steps[0].Warnings)
	}
}

func TestGoInAScript(t *testing.T) {
	for source, want := range map[string]string{
		"go: previous":                 "2:9: unknown go \"previous\", did you mean back?",
		"go: https://a.example":        "2:9: unknown go \"https://a.example\", use one of back, forward",
		"go: back\n    within: status": `3:5: go has no option within, it belongs to`,
		"goBack: true":                 "2:5: unknown key \"goBack\", did you mean go: back?",
		"go_forward: true":             "2:5: unknown key \"go_forward\", did you mean go: forward?",
	} {
		if _, err := Parse([]byte("steps:\n  - " + source + "\n")); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s\n got %v\nwant %s", source, err, want)
		}
	}
	p := newFake()
	p.status = 404
	res, err := run(t.Context(), p, &Script{Steps: []Step{{Go: Back}, {Go: Forward}}}, Options{})
	if err != nil || !slices.Equal(*p.calls, []string{"go back", "go forward"}) {
		t.Errorf("%v: %q", err, *p.calls)
	}
	if s := res.Steps[0]; s.Verb != Go || s.Target != "back" || !slices.Equal(s.Warnings, []string{"the server answered with status 404"}) {
		t.Errorf("got %+v", s)
	}
}
