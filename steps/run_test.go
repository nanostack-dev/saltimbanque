package steps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

// fromMap resolves names; the ones that start with "secret" are secrets.
func fromMap(values map[string]string) func(string) (string, bool, error) {
	return func(name string) (string, bool, error) {
		v, ok := values[name]
		if !ok {
			return "", false, errors.New("not defined")
		}
		return v, strings.HasPrefix(name, "secret"), nil
	}
}

func stepList(steps string) string { return "steps:\n" + steps }

func statuses(r *Result) string {
	var out []string
	for _, s := range r.Steps {
		out = append(out, string(s.Status))
	}
	return strings.Join(out, " ")
}

func TestRunCallsTheBrowserInOrder(t *testing.T) {
	p := newFake()
	p.next = p.child("receipt")
	p.file = "content"
	p.texts[`{testid: order-id}`] = reading{text: "Order 42", found: true}
	p.on = func(_ context.Context, call string) error {
		if strings.HasPrefix(call, `click row`) || strings.Contains(call, "Rename") || call == "go forward" {
			p.dialogs(&fakeDialog{typ: "confirm"})
		}
		return nil
	}
	values := map[string]string{"shopUrl": "https://shop.example", "email": "ada@example.com", "password": "pw", "runId": "7"}
	res, err := run(t.Context(), p, mustParse(t, shop(t)), Options{
		Resolve: fromMap(values),
		OpenFile: func(name string) (saltimbanque.File, error) {
			return saltimbanque.File{Body: strings.NewReader("body of " + name)}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`goto https://shop.example/login`,
		`fill textbox "Email" = ada@example.com`,
		`fill {label: Password} = pw`,
		`press Enter on {label: Password}`,
		`expect url ^https://shop\.example/dashboard(?:\?[^#]*)?(?:#.*)?$`,
		`expect title {contains: Dashboard}`,
		`click row "Invoice 7" > button "Delete"`,
		`click button "Rename"`,
		`fill frame {title: Secure payment} > textbox "Card number" = 4242424242424242`,
		`fill frame {title: Secure payment} > frame {css: "iframe[name=cvc]"} > textbox "CVC" = 007`,
		`select {label: Country} label Canada`,
		`check {role: checkbox, name: {matches: "^I accept"}} = true`,
		`check checkbox "Newsletter" = false`,
		`upload {label: Logo} logo body of logo`,
		`hover {text: Plans, exact: false, nth: 0}`,
		`click button "Accept cookies"`,
		`click link "Receipt"`,
		`click button "Save" right 2 [Control Shift] {10 5.5}`,
		`click link "Invoice #5"`,
		`receipt: expect heading "Receipt" visible "" 0`,
		`read {testid: order-id} `,
		`expect status contains "Order 42 is paid" 0`,
		`expect listitem count "" 0`,
		`expect aria "- heading \"Order 42\" [level=1]\n- list:\n  - /children: equal\n  - listitem: /Tea .*/"`,
		`screenshot`,
		`clock {fast_forward: 30m}`,
		`drag listitem "Milk" > button "Move" to {role: listitem, has_text: Done}`,
		`drag slider "Price" by 120, -5.5`,
		`go back`,
		`go forward`,
	}
	if !slices.Equal(*p.calls, want) {
		for i := range max(len(want), len(*p.calls)) {
			if i >= len(want) || i >= len(*p.calls) || want[i] != (*p.calls)[i] {
				t.Fatalf("call %d\n got %q\nwant %q", i, (*p.calls)[min(i, len(*p.calls)-1):], want[min(i, len(want)-1):])
			}
		}
	}
	if res.Status != Passed || res.Values["orderId"].String() != "42" {
		t.Errorf("got %+v", res)
	}
	if len(res.Pages) != 1 || res.Pages[0].Name != "receipt" || res.Pages[0].Step != 16 {
		t.Errorf("pages: %+v", res.Pages)
	}
	if want := []Download{{Step: 18, Name: "invoice", File: "file.txt", URL: "https://shop.example/file", Bytes: 7}}; !reflect.DeepEqual(res.Downloads, want) {
		t.Errorf("downloads: %+v", res.Downloads)
	}
	if want := []Picture{{Step: 24, Name: "paid", MediaType: "image/png", Bytes: []byte("image")}}; !reflect.DeepEqual(res.Screenshots, want) {
		t.Errorf("pictures: %+v", res.Screenshots)
	}
	if len(res.Dialogs) != 0 || p.dialogs != nil {
		t.Error("the dialog function is still set, or a declared dialog was reported")
	}
}

func TestFailureStopsTheRun(t *testing.T) {
	p := newFake()
	p.on = func(_ context.Context, call string) error {
		if call == "click button" {
			return &saltimbanque.Error{Op: "click", Target: `getByRole("button")`, Kind: saltimbanque.ErrAmbiguous, Reason: "2 elements match", Matches: []string{"a", "b"}}
		}
		return nil
	}
	var events []string
	res, err := run(t.Context(), p, mustParse(t, stepList("  - hover: link\n  - click: button\n    name: Save it\n  - hover: link\n")), Options{
		ScreenshotOnFailure: true,
		OnStep:              func(s StepResult) { events = append(events, fmt.Sprintf("%d %s", s.Index, s.Status)) },
	})
	var failed *StepError
	if !errors.As(err, &failed) || failed.Index != 1 || !errors.Is(err, saltimbanque.ErrAmbiguous) {
		t.Fatalf("got %v", err)
	}
	if want := "step 2 (Save it: click button): 2 elements match\n  - a\n  - b"; err.Error() != want {
		t.Errorf("got  %s\nwant %s", err, want)
	}
	if res.Status != Failed || statuses(res) != "passed failed not_run" {
		t.Errorf("got %s %s", res.Status, statuses(res))
	}
	if want := "2 elements match\n  - a\n  - b"; res.Steps[1].Error != want {
		t.Errorf("got %q", res.Steps[1].Error)
	}
	if want := []string{"0 running", "0 passed", "1 running", "1 failed"}; !slices.Equal(events, want) {
		t.Errorf("events %v", events)
	}
	if len(res.Screenshots) != 1 || res.Screenshots[0].Name != "failure" || res.Screenshots[0].Step != 1 {
		t.Errorf("pictures %+v", res.Screenshots)
	}
}

func timeoutError(ctx context.Context, op string, kind error) error {
	<-ctx.Done()
	return &saltimbanque.Error{Op: op, Kind: kind, Err: ctx.Err()}
}

func TestTheErrorNamesTheLimit(t *testing.T) {
	p := newFake()
	p.on = func(ctx context.Context, call string) error {
		if call == "screenshot" {
			return nil
		}
		return timeoutError(ctx, "click", saltimbanque.ErrNotFound)
	}

	res, err := run(t.Context(), p, mustParse(t, stepList("  - click: button\n    timeout_ms: 30\n")), Options{ScreenshotOnFailure: true})
	if errors.Is(err, ErrTimeout) {
		t.Error("the limit of a step matches ErrTimeout")
	}
	if want := "no element matches; gave up after 30ms, the timeout_ms of this step"; res.Steps[0].Error != want || len(res.Screenshots) != 1 {
		t.Errorf("got %q, %d pictures", res.Steps[0].Error, len(res.Screenshots))
	}

	res, err = run(t.Context(), p, mustParse(t, "timeout_ms: 40\n"+stepList("  - click: button\n    timeout_ms: 5000\n")), Options{})
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, saltimbanque.ErrNotFound) {
		t.Errorf("the limit of the script: got %v", err)
	}
	if want := "no element matches; gave up after 40ms, the timeout_ms of the script"; res.Steps[0].Error != want {
		t.Errorf("got %q", res.Steps[0].Error)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	res, err = run(ctx, p, mustParse(t, stepList("  - click: button\n")), Options{})
	if want := "no element matches; gave up at the deadline of the program that runs the script"; res.Steps[0].Error != want {
		t.Errorf("got %q", res.Steps[0].Error)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}

	ctx, cancel = context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	res, err = run(ctx, p, mustParse(t, stepList("  - click: button\n  - click: button\n")), Options{ScreenshotOnFailure: true})
	if want := "no element matches: context canceled; the run was cancelled"; res.Steps[0].Error != want || !errors.Is(err, context.Canceled) {
		t.Errorf("got %q, %v", res.Steps[0].Error, err)
	}
	if statuses(res) != "failed not_run" || len(res.Screenshots) != 0 {
		t.Errorf("got %s, %d pictures", statuses(res), len(res.Screenshots))
	}
}

func TestDefaultLimits(t *testing.T) {
	p := newFake()
	var got []time.Duration
	p.on = func(ctx context.Context, _ string) error {
		deadline, _ := ctx.Deadline()
		got = append(got, time.Until(deadline).Round(time.Second))
		return nil
	}
	steps := "  - click: button\n  - expect: button\n  - expect: button\n    timeout_ms: 9000\n"
	if _, err := run(t.Context(), p, mustParse(t, stepList(steps)), Options{}); err != nil {
		t.Fatal(err)
	}
	if want := []time.Duration{30 * time.Second, 5 * time.Second, 9 * time.Second}; !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
}

func TestOptionalClick(t *testing.T) {
	const source = "  - click: button\n    optional: true\n    timeout_ms: 20\n  - hover: link\n"
	for _, tt := range []struct {
		name  string
		err   error
		want  string
		total string
	}{
		{"not there", &saltimbanque.Error{Op: "click", Kind: saltimbanque.ErrNotFound}, "skipped passed", ""},
		{"ambiguous", &saltimbanque.Error{Op: "click", Kind: saltimbanque.ErrAmbiguous}, "failed not_run", ""},
		{"closed", &saltimbanque.Error{Op: "click", Kind: saltimbanque.ErrClosed}, "failed not_run", ""},
		{"script limit", nil, "failed not_run", "timeout_ms: 10\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := newFake()
			p.on = func(ctx context.Context, call string) error {
				if call != "click button" {
					return nil
				}
				if tt.err == nil {
					return timeoutError(ctx, "click", saltimbanque.ErrNotFound)
				}
				return tt.err
			}
			res, _ := run(t.Context(), p, mustParse(t, tt.total+stepList(source)), Options{})
			if statuses(res) != tt.want {
				t.Errorf("got %s", statuses(res))
			}
			if tt.name == "not there" && !slices.Equal(res.Steps[0].Warnings, []string{"skipped: no element matches"}) {
				t.Errorf("warnings %q", res.Steps[0].Warnings)
			}
		})
	}
}

func TestNothingRunsWithoutEveryValue(t *testing.T) {
	const pass = "hunter2hunter2"
	for name, tt := range map[string]struct {
		source  string
		options Options
		want    string
	}{
		"unresolved": {
			"  - hover: link\n  - fill: textbox\n    value: '{{a}} {{b}}'\n",
			Options{Resolve: fromMap(nil)},
			"{{a}} has no value: not defined\n{{b}} has no value: not defined",
		},
		"no resolver": {"  - fill: textbox\n    value: '{{a}}'\n", Options{}, "{{a}} has no value: Options.Resolve is not set"},
		"no files":    {"  - hover: link\n  - upload: button\n    files: [a]\n", Options{}, "steps[1]: upload needs Options.OpenFile"},
		"bad address": {
			"  - hover: link\n  - goto: '{{secretUrl}}'\n",
			Options{Resolve: fromMap(map[string]string{"secretUrl": "file:///" + pass})},
			"steps[1]: goto accepts only http, https and about:blank, not \"file:\"",
		},
		"secret in an address": {
			"  - goto: '{{secretUrl}}'\n",
			Options{Resolve: fromMap(map[string]string{"secretUrl": pass + ".example/x"})},
			"steps[0]: write the whole address: https://***",
		},
		"empty name": {
			"  - click: button \"{{a}}\"\n", Options{Resolve: fromMap(map[string]string{"a": ""})},
			`steps[0]: "{{a}}" is empty once the names have values`,
		},
		"only white space": {
			"  - expect: status\n    contains: '{{a}}'\n", Options{Resolve: fromMap(map[string]string{"a": "\u00a0 \u200b\n"})},
			`steps[0]: "{{a}}" is empty once the names have values`,
		},
		"secret in the resolver's error": {
			"  - fill: textbox\n    value: '{{a}}{{b}}'\n",
			Options{Resolve: func(name string) (string, bool, error) {
				if name == "a" {
					return pass, true, nil
				}
				return "", false, errors.New("store refused " + pass)
			}},
			"{{b}} has no value: store refused ***",
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newFake()
			res, err := run(t.Context(), p, mustParse(t, stepList(tt.source)), tt.options)
			if err == nil || err.Error() != tt.want {
				t.Errorf("\n got %v\nwant %s", err, tt.want)
			}
			if len(*p.calls) != 0 || strings.Contains(statuses(res), "passed") || res.Status != Failed {
				t.Errorf("calls %q, statuses %s", *p.calls, statuses(res))
			}
		})
	}
}

func TestClockOfTheScript(t *testing.T) {
	const nine, list = "clock: 2026-12-24T09:00:00Z\n", "steps:\n  - goto: https://shop.example\n  - clock: {fast_forward: 30m}\n"
	p := newFake()
	for range 2 { // the second one finds the clock of the first
		if _, err := run(t.Context(), p, mustParse(t, nine+list), Options{}); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"install the clock at 2026-12-24T09:00:00Z", "goto https://shop.example", "clock {fast_forward: 30m}",
		"goto https://shop.example", "clock {fast_forward: 30m}",
	}
	if !slices.Equal(*p.calls, want) {
		t.Errorf("got %q", *p.calls)
	}
	*p.calls = nil
	result, err := run(t.Context(), p, mustParse(t, "clock: 2026-12-24T10:00:00Z\n"+list), Options{})
	if !errors.Is(err, saltimbanque.ErrInvalid) || !strings.Contains(err.Error(), "began at 2026-12-24T09:00:00Z, and the script has clock: 2026-12-24T10:00:00Z: run it on a page of a new browser context") {
		t.Errorf("got %v", err)
	}
	if len(*p.calls) != 0 || result.Steps[0].Status != NotRun {
		t.Errorf("steps ran: %q", *p.calls)
	}
	if _, err := run(t.Context(), p, mustParse(t, list), Options{}); err != nil {
		t.Errorf("a script without a clock: %v", err)
	}
}

func TestBrowserOfTheScript(t *testing.T) {
	const list = "steps:\n  - fill: textbox\n    value: '{{password}}'\n"
	options := Options{Resolve: func(string) (string, bool, error) { return "hunter2hunter2", true, nil }}
	p := newFake()
	_, err := run(t.Context(), p, mustParse(t, "browser: firefox\n"+list), options)
	if !errors.Is(err, saltimbanque.ErrUnsupported) || !strings.Contains(err.Error(), "the script asks for firefox, but the page is in chromium") {
		t.Errorf("got %v", err)
	}
	if len(*p.calls) != 0 || len(p.hidden) != 1 || p.dialogs != nil {
		t.Errorf("before the comparison come the secrets, and nothing else: %q, %d secrets", *p.calls, len(p.hidden))
	}
	for _, source := range []string{"browser: chromium\n" + list, list} {
		if _, err := run(t.Context(), newFake(), mustParse(t, source), options); err != nil {
			t.Errorf("%s: %v", source, err)
		}
	}
	if n := len(mustParse(t, list).LaunchOptions()); n != 0 {
		t.Errorf("%d options for any browser", n)
	}
	_, err = saltimbanque.Launch(t.Context(), mustParse(t, "browser: webkit\n"+list).LaunchOptions()...)
	if !errors.Is(err, saltimbanque.ErrUnsupported) || !strings.Contains(err.Error(), `"webkit"`) {
		t.Errorf("launch: %v", err)
	}
}

func TestResolveIsCalledOncePerName(t *testing.T) {
	calls := 0
	p := newFake()
	_, err := run(t.Context(), p, mustParse(t, stepList("  - fill: textbox\n    value: '{{$email}}'\n  - expect: status\n    text: '{{ $email }}'\n")), Options{
		Resolve: func(string) (string, bool, error) { calls++; return fmt.Sprint(calls), false, nil },
	})
	if err != nil || calls != 1 || (*p.calls)[1] != `expect status text "1" 0` {
		t.Errorf("%d calls, %v, %q", calls, err, *p.calls)
	}
}

func TestValuesInAPatternAreText(t *testing.T) {
	p := newFake()
	_, err := run(t.Context(), p, mustParse(t, stepList("  - expect: status\n    matches: '^{{a}}$'\n")), Options{Resolve: fromMap(map[string]string{"a": "1+(2"})})
	if err != nil || (*p.calls)[0] != `expect status matches "^1\\+\\(2$" 0` {
		t.Errorf("%v %q", err, *p.calls)
	}
}

func TestDialogs(t *testing.T) {
	const source = "  - click: button\n    dialog: %s\n    timeout_ms: 200\n  - hover: link\n"
	first, second := &fakeDialog{typ: "prompt", message: "name?"}, &fakeDialog{typ: "alert", message: "done"}
	p := newFake()
	p.on = func(_ context.Context, call string) error {
		if call == "click button" {
			show := p.dialogs
			go func() { // the engine calls the function on its own goroutine, maybe late
				time.Sleep(10 * time.Millisecond)
				show(first)
				show(second)
			}()
		} else {
			time.Sleep(30 * time.Millisecond)
		}
		return nil
	}
	res, err := run(t.Context(), p, mustParse(t, stepList(fmt.Sprintf(source, "{accept: Ada}"))), Options{})
	if err != nil || first.answer != "accept Ada" || second.answer != "dismiss" {
		t.Fatalf("%v, first %q, second %q", err, first.answer, second.answer)
	}
	if len(res.Dialogs) != 1 || res.Dialogs[0].Message != "done" || res.Dialogs[0].Answer != "dismissed" {
		t.Errorf("dialogs %+v", res.Dialogs)
	}

	p = newFake()
	res, err = run(t.Context(), p, mustParse(t, stepList(fmt.Sprintf(source, "accept"))), Options{})
	if err == nil || res.Steps[0].Error != "the click opened no dialog; gave up after 200ms, the timeout_ms of this step" {
		t.Errorf("got %v", err)
	}
}

func TestUndeclaredDialogIsReported(t *testing.T) {
	p := newFake()
	alert, leave := &fakeDialog{typ: "alert", message: "hi"}, &fakeDialog{typ: "beforeunload"}
	p.on = func(_ context.Context, call string) error {
		if call == "hover link" {
			p.dialogs(alert)
			p.dialogs(leave)
		}
		return nil
	}
	res, err := run(t.Context(), p, mustParse(t, stepList("  - click: button\n  - hover: link\n")), Options{})
	if err != nil || alert.answer != "dismiss" || leave.answer != "accept " {
		t.Fatalf("%v %+v %+v", err, alert, leave)
	}
	want := []Dialog{{1, "alert", "hi", "dismissed"}, {1, "beforeunload", "", "accepted"}}
	if !slices.Equal(res.Dialogs, want) || len(res.Steps[0].Warnings) != 0 || len(res.Steps[1].Warnings) != 2 {
		t.Errorf("got %+v, %q", res.Dialogs, res.Steps[1].Warnings)
	}
}

func TestOpenedPages(t *testing.T) {
	p := newFake()
	stray := p.child("stray")
	p.on = func(_ context.Context, call string) error {
		if call == "hover link" {
			*p.all = append(*p.all, stray)
		}
		return nil
	}
	var seen []string
	res, err := run(t.Context(), p, mustParse(t, stepList("  - hover: link\n  - hover: button\n")), Options{
		OnPage: func(o OpenedPage) { seen = append(seen, o.URL) },
	})
	if err != nil || len(res.Pages) != 1 || res.Pages[0].Name != "" || len(res.Steps[0].Warnings) != 1 || len(seen) != 1 {
		t.Errorf("%v %+v %+v", err, res.Pages, res.Steps[0])
	}

	p = newFake()
	res, err = run(t.Context(), p, mustParse(t, stepList("  - click: link\n    opens: a\n    timeout_ms: 20\n")), Options{})
	if err == nil || res.Steps[0].Error != "no page opened; gave up after 20ms, the timeout_ms of this step" {
		t.Errorf("got %v", err)
	}
}

func TestOverlaysOfEveryPage(t *testing.T) {
	p := newFake()
	p.next = p.child("receipt")
	script := mustParse(t, `overlays:
  - when: {text: "Hello {{name}}"}
    click: button "Close"
    frame: {title: Chat}
`+stepList("  - click: link\n    opens: receipt\n  - hover: button\n    page: receipt\n"))
	equal := func(got, want []string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	equal(script.References(), []string{"name"})
	if _, err := run(t.Context(), p, script, Options{Resolve: fromMap(map[string]string{"name": "Ada"})}); err != nil {
		t.Fatal(err)
	}
	const overlay = `frame {title: Chat} > {text: Hello Ada} -> frame {title: Chat} > button "Close"`
	equal(p.overlays, []string{overlay, "stop " + overlay})
	equal(p.next.overlays, []string{overlay, "stop " + overlay})
	if text := script.Overlays[0].When.Text.Is; text != "Hello {{name}}" {
		t.Errorf("the script of the caller changed: %s", text)
	}
}

// What comes shortly after the last action is in the result, and a run waits for it only
// when that action has just ended.
func TestLateEffectsAreNoticed(t *testing.T) {
	for name, tt := range map[string]struct {
		list  string
		takes time.Duration // of the whole run
		found int
	}{
		"nothing acted":         {"  - expect: button\n  - screenshot: a\n", 0, 0},
		"the click was last":    {"  - click: link\n", settleLimit, 2},
		"a check came after it": {"  - click: link\n  - expect: button\n", settleLimit, 2},
		"a slow check":          {"  - click: link\n  - expect: status\n", time.Second, 2},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newFake()
				p.on = func(_ context.Context, call string) error {
					switch call {
					case "click link":
						go func() {
							time.Sleep(30 * time.Millisecond)
							p.mu.Lock()
							*p.all = append(*p.all, p.child("late"))
							p.mu.Unlock()
							p.dialogs(&fakeDialog{typ: "alert", message: "Error 500"})
						}()
					case `expect status visible "" 0`:
						time.Sleep(time.Second)
					}
					return nil
				}
				started := time.Now()
				res, err := run(t.Context(), p, mustParse(t, stepList(tt.list)), Options{})
				if err != nil {
					t.Fatal(err)
				}
				if took := time.Since(started); took != tt.takes {
					t.Errorf("took %v, want %v", took, tt.takes)
				}
				if n := len(res.Pages) + len(res.Dialogs); n != tt.found || tt.found > 0 && len(res.Steps[0].Warnings) != tt.found {
					t.Errorf("%d in the result, warnings of the click: %q", n, res.Steps[0].Warnings)
				}
			})
		})
	}
}

// A page that navigates in the middle of a look says nothing about the text.
func TestTextChecksOutliveANavigation(t *testing.T) {
	for _, list := range []string{"  - expect: status\n    text: Paid\n", "  - read: status\n    save_as: x\n"} {
		p := newFake()
		p.texts["status"] = reading{text: "Paid", found: true}
		p.on = func(context.Context, string) error {
			if len(*p.calls) < 3 {
				return &saltimbanque.Error{Op: "evaluate", Kind: saltimbanque.ErrNavigation}
			}
			return nil
		}
		if _, err := run(t.Context(), p, mustParse(t, stepList(list)), Options{}); err != nil || len(*p.calls) != 3 {
			t.Errorf("%v after %d looks", err, len(*p.calls))
		}
	}
}

func TestLimitsOnTexts(t *testing.T) {
	p := newFake()
	p.texts["status"] = reading{text: strings.Repeat("x", maxText), found: true}
	read := func(name string) string { return "  - read: status\n    save_as: " + name + "\n" }

	res, err := run(t.Context(), p, mustParse(t, stepList(read("x")+"  - click: link\n    name: '"+strings.Repeat("{{steps.x}}", 600)+"'\n")), Options{})
	if err == nil || res.Steps[1].Error != "the text is longer than 1 MiB once {{steps.x}} has its value" || len(res.Steps[1].Name) > 10_000 {
		t.Errorf("%.200v", err)
	}

	frames := strings.Repeat("{label: '{{steps.x}}'}, ", 900)
	_, err = run(t.Context(), p, mustParse(t, stepList(read("x")+"  - click: link\n    frame: ["+frames+"]\n")), Options{})
	if err == nil || !strings.HasSuffix(err.Error(), "the texts of the step are longer than 4 MiB together once the names have values") {
		t.Errorf("%.200v", err)
	}

	_, err = run(t.Context(), newFake(), mustParse(t, stepList(strings.Repeat("  - goto: '{{x}}'\n", 200))), Options{
		Resolve: fromMap(map[string]string{"x": strings.Repeat("x", maxText)}),
	})
	if problems, ok := errors.AsType[Problems](err); !ok || len(problems) != maxKept {
		t.Errorf("%.200v, %d problems", err, len(problems))
	}

	list := ""
	for i := range 9 {
		list += read(fmt.Sprintf("x%d", i))
	}
	res, err = run(t.Context(), p, mustParse(t, stepList(list)), Options{})
	if err == nil || res.Steps[8].Error != "the saved texts are longer than 8 MiB together: read smaller elements" || len(res.Values) != 8 {
		t.Errorf("%.200v, %d values", err, len(res.Values))
	}

	res, err = run(t.Context(), p, mustParse(t, stepList(read("x")+"  - hover: {text: \"{{steps.x}}\"}\n    name: '{{steps.x}}'\n")), Options{})
	if s := res.Steps[1]; err != nil || len(s.Name) > maxShown+3 || len(s.Target) > maxShown+3 || !strings.HasSuffix(s.Name, "x…") {
		t.Errorf("%.200v, name of %d bytes, target of %d", err, len(s.Name), len(s.Target))
	}
}

// Thousands of secrets and many late pages must not hold the run after its time.
func TestRedactionHasOneLimitForTheRun(t *testing.T) {
	r := newRunner(newFake(), &Script{}, Options{})
	r.redact.Add("hunter22")
	if got := r.short("a harmless text", maxShown); got != "a harmless text" || r.shortening.Load() == 0 {
		t.Errorf("got %q after %d ns", got, r.shortening.Load())
	}
	r.shortening.Store(int64(shortLimit))
	if got := r.short("a harmless text", maxShown); got != "***" {
		t.Errorf("got %q", got)
	}
}

func TestOpeningPagesBelongToTheirStep(t *testing.T) {
	p := newFake()
	slow, never := p.child("slow"), p.child("never")
	p.on = func(_ context.Context, call string) error {
		p.mu.Lock()
		defer p.mu.Unlock()
		switch call {
		case "click link":
			p.announced = []page{slow, never}
		case "hover button":
			p.announced = []page{never}
			*p.all = append(*p.all, slow)
		}
		return nil
	}
	res, err := run(t.Context(), p, mustParse(t, stepList("  - click: link\n  - hover: button\n  - hover: link\n")), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Pages) != 2 || res.Pages[0].Step != 0 || res.Pages[1].Step != 0 || len(res.Steps[0].Warnings) != 2 {
		t.Errorf("%+v, %q", res.Pages, res.Steps[0].Warnings)
	}
}

func TestPagesAreCounted(t *testing.T) {
	p := newFake()
	p.on = func(_ context.Context, call string) error {
		if call == "click link" {
			for range 60 {
				*p.all = append(*p.all, p.child(strings.Repeat("x", 1<<20)))
			}
		}
		return nil
	}
	p.next = p.child("receipt")
	source := "  - click: link\n  - click: button\n    opens: receipt\n  - hover: button\n    page: receipt\n"
	seen := 0
	res, err := run(t.Context(), p, mustParse(t, stepList(source)), Options{OnPage: func(OpenedPage) { seen++ }})
	if err != nil || p.next.dialogs != nil {
		t.Fatalf("%v, or a dialog function is still set", err)
	}
	last := res.Steps[2].Warnings
	if want := []string{"the result keeps 50 of each, these are left out: 11 pages, 10 warnings"}; !slices.Equal(last, want) {
		t.Errorf("%q", last)
	}
	if size := len(everything(res, nil)); len(res.Pages) != 50 || seen != 50 || len(res.Steps[0].Warnings) != 50 || size > 5<<20 {
		t.Errorf("%d pages, %d seen, %d warnings, %d bytes", len(res.Pages), seen, len(res.Steps[0].Warnings), size)
	}
}

func TestDownloadsAreCounted(t *testing.T) {
	p := newFake()
	p.file, p.fileName = "a", "export-hunter22.csv"
	var names []string
	res, err := run(t.Context(), p, mustParse(t, stepList(strings.Repeat("  - click: link\n    downloads: a\n    name: '{{secretKey}}'\n", 53))), Options{
		Resolve:    fromMap(map[string]string{"secretKey": "hunter22"}),
		OnDownload: func(d Download, _ io.Reader) error { names = append(names, d.File); return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 53 || names[0] != "export-***.csv" {
		t.Errorf("the program got %d files, %q", len(names), names)
	}
	if want := []string{"the result keeps 50 of each, these are left out: 3 downloads"}; len(res.Downloads) != 50 || !slices.Equal(res.Steps[52].Warnings, want) {
		t.Errorf("%d downloads, %q", len(res.Downloads), res.Steps[52].Warnings)
	}
}

func TestDownloadContentReachesTheProgram(t *testing.T) {
	const source = "  - click: link\n    downloads: report\n"
	p := newFake()
	p.file = "abc"
	var got string
	_, err := run(t.Context(), p, mustParse(t, stepList(source)), Options{OnDownload: func(d Download, content io.Reader) error {
		data, err := io.ReadAll(content)
		got = d.Name + " " + string(data)
		return err
	}})
	if err != nil || got != "report abc" {
		t.Errorf("%v %q", err, got)
	}
	p = newFake() // the file never arrives
	if _, err := run(t.Context(), p, mustParse(t, stepList(source)), Options{}); err == nil {
		t.Error("a failed download passed")
	}
}

type closer struct {
	io.Reader
	closed bool
}

func (c *closer) Close() error { c.closed = true; return nil }

func TestUploadClosesTheFile(t *testing.T) {
	body := &closer{Reader: strings.NewReader("x")}
	_, err := run(t.Context(), newFake(), mustParse(t, stepList("  - upload: button\n    files: [a]\n")), Options{
		OpenFile: func(string) (saltimbanque.File, error) { return saltimbanque.File{Body: body}, nil },
	})
	if err != nil || !body.closed {
		t.Errorf("%v, closed %t", err, body.closed)
	}
}

func TestReadWaitsForTheText(t *testing.T) {
	p := newFake()
	reads := 0
	p.on = func(_ context.Context, call string) error {
		if strings.HasPrefix(call, "read") {
			p.mu.Lock()
			defer p.mu.Unlock()
			if reads++; reads == 3 {
				p.texts["status"] = reading{text: "id 7", found: true}
			}
		}
		return nil
	}
	p.texts["status"] = reading{text: "loading", found: true}
	source := stepList("  - read: status\n    matches: 'id (\\d+)'\n    save_as: id\n    timeout_ms: 2000\n  - goto: https://a.example/{{steps.id}}\n")
	res, err := run(t.Context(), p, mustParse(t, source), Options{})
	if err != nil || reads != 3 || res.Values["id"].Reveal() != "7" || (*p.calls)[3] != "goto https://a.example/7" {
		t.Errorf("%v, %d reads, %q", err, reads, *p.calls)
	}

	p = newFake()
	res, _ = run(t.Context(), p, mustParse(t, stepList("  - read: status\n    attribute: href\n    save_as: id\n    timeout_ms: 60\n")), Options{})
	if want := `the element has no attribute "href"; gave up after 60ms, the timeout_ms of this step`; res.Steps[0].Error != want {
		t.Errorf("got %q", res.Steps[0].Error)
	}
}

func TestSavedValueCannotLeaveTheWeb(t *testing.T) {
	p := newFake()
	p.texts["link"] = reading{text: "file:///etc/passwd", found: true}
	res, err := run(t.Context(), p, mustParse(t, stepList("  - read: link\n    save_as: next\n  - goto: '{{steps.next}}'\n")), Options{})
	if err == nil || statuses(res) != "passed failed" || len(*p.calls) != 1 {
		t.Errorf("%v %q", err, *p.calls)
	}
}

const secretText = `p&ss "w+rd" 9`

// everything prints a result in all the ways a program may.
func everything(res *Result, err error) string {
	data, _ := json.Marshal(res)
	var log strings.Builder
	slog.New(slog.NewTextHandler(&log, nil)).Info("done", "result", res, "values", res.Values["got"], "err", err)
	text := string(data) + log.String()
	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%d", "%x", "%q"} {
		text += fmt.Sprintf(format, res) + fmt.Sprintf(format, *res) + fmt.Sprintf(format, res.Values)
	}
	if err != nil {
		text += fmt.Sprintf(" %v %+v %#v", err, err, err)
		if engine, ok := errors.AsType[*saltimbanque.Error](err); ok {
			text += fmt.Sprintf("%+v %#v", *engine, *engine)
		}
	}
	return text
}

func TestSecretsNeverReachTheResult(t *testing.T) {
	p := newFake()
	p.on = func(_ context.Context, call string) error {
		if strings.HasPrefix(call, "hover") {
			p.dialogs(&fakeDialog{typ: "alert", message: "your password is " + secretText})
		}
		if strings.HasPrefix(call, "expect") {
			return &saltimbanque.Error{
				Op: "expect to have text", Target: "status", Kind: saltimbanque.ErrExpectation,
				Reason: fmt.Sprintf("got %q, p%%26ss%%20%%22w+rd%%22%%209, p&amp;ss &#34;w&#43;rd&#34; 9 and P&SS \"W+RD\" 9", secretText),
				URL:    "https://a.example/?q=p%26ss+%22w%2Brd%22+9", Matches: []string{`getByText("p&ss \"w+…`},
				Note: "the last click opened " + secretText,
				Err:  fmt.Errorf("cause %s: %w", secretText, context.DeadlineExceeded),
			}
		}
		return nil
	}
	p.texts[`{label: Pass}`] = reading{text: secretText, found: true}
	source := `
  - fill: {label: Pass}
    value: "{{secretPass}}"
    name: Type {{secretPass}}
  - read: {label: Pass}
    save_as: got
  - goto: https://a.example/?q={{secretPass}}
  - hover: 'button "{{secretName}}"'
  - expect: status
    text: "{{steps.got}}"
`
	var events strings.Builder
	res, err := run(t.Context(), p, mustParse(t, stepList(source)), Options{
		Resolve: fromMap(map[string]string{"secretPass": secretText, "secretName": secretText}),
		OnStep:  func(s StepResult) { fmt.Fprintf(&events, "%+v\n", s) },
	})
	if err == nil || statuses(res) != "passed passed passed passed failed" {
		t.Fatalf("%v %s", err, statuses(res))
	}
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, saltimbanque.ErrExpectation) {
		t.Error("the error lost its kind")
	}
	all := everything(res, err) + events.String()
	for _, part := range []string{"w+rd", "w%2B", "w\\+rd", "W+RD", "w&#43;", "p&ss", "p&amp;ss", "p%26ss", fmt.Sprintf("%x", secretText)} {
		if strings.Contains(all, part) {
			t.Errorf("found %q in\n%s", part, all)
		}
	}
	if v := res.Values["got"]; !v.Secret() || v.Reveal() != secretText || v.String() != "***" {
		t.Errorf("got %v", v)
	}
	if !res.Steps[0].Secret || (*p.calls)[0] != "fill {label: Pass} = "+secretText+" (secret)" {
		t.Errorf("the engine was not told that the value is a secret: %q", (*p.calls)[0])
	}
	if len(res.Steps[3].Warnings) != 2 {
		t.Errorf("warnings %q", res.Steps[3].Warnings)
	}
}

func TestSecretReadLateHidesEarlierTexts(t *testing.T) {
	p := newFake()
	p.texts["status"] = reading{text: "token-123456", found: true}
	p.on = func(_ context.Context, call string) error {
		if call == "hover link" {
			p.dialogs(&fakeDialog{typ: "alert", message: "token-123456"})
		}
		return nil
	}
	source := "  - hover: link\n  - read: status\n    save_as: open\n  - read: status\n    save_as: token\n    secret: true\n"
	res, err := run(t.Context(), p, mustParse(t, stepList(source)), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if all := everything(res, nil); strings.Contains(all, "123456") {
		t.Errorf("found the token in %s", all)
	}
}

// The program that starts the run knows secrets that stand in the script, or that only the page
// shows. No cut leaves a part of one.
func TestSecretsOfTheProgram(t *testing.T) {
	const secret = "hunter22-swordfish"
	long := strings.Repeat("x", maxShown-8) + secret
	p := newFake()
	p.on = func(_ context.Context, call string) error {
		if strings.HasPrefix(call, "hover") {
			p.dialogs(&fakeDialog{typ: "alert", message: long})
			return &saltimbanque.Error{Op: "hover", Kind: saltimbanque.ErrNotFound, Reason: strings.Repeat("y", maxReason-20) + secret}
		}
		return nil
	}
	p.texts["status"] = reading{text: "your key is " + secret, found: true}
	script := mustParse(t, "name: with "+secret+"\nsteps:\n  - fill: {label: Key}\n    value: "+secret+"\n  - read: status\n    save_as: key\n  - screenshot: "+secret+
		"\n  - hover: {text: "+secret+"}\n    name: "+long+"\n")
	var events strings.Builder
	res, err := run(t.Context(), p, script, Options{Secrets: []string{"", secret}, OnStep: func(s StepResult) { fmt.Fprintf(&events, "%+v\n", s) }})
	if statuses(res) != "passed passed passed failed" {
		t.Fatalf("%v %s", err, statuses(res))
	}
	if all := everything(res, err) + events.String(); strings.Contains(all, "hunter") || strings.Contains(all, "swordfish") || strings.Contains(all, "xhun") {
		t.Errorf("found the secret in %s", all)
	}
	if v := res.Values["key"]; !v.Secret() || !res.Steps[0].Secret {
		t.Errorf("value %v, step %+v", v, res.Steps[0])
	}
	if !slices.Equal(p.covered, []string{"{label: Key}", "status"}) || !slices.Contains(p.hidden, secret) {
		t.Errorf("covered %q, hidden %q", p.covered, p.hidden)
	}

	_, err = run(t.Context(), newFake(), script, Options{Secrets: []string{secret}, Video: io.Discard})
	if !errors.Is(err, saltimbanque.ErrInvalid) || !strings.Contains(err.Error(), "Options.Secrets") {
		t.Errorf("a video: %v", err)
	}
	wrong := &Script{Steps: []Step{{Goto: "/" + secret}}}
	_, err = run(t.Context(), newFake(), wrong, Options{Secrets: []string{secret}})
	if _, ok := errors.AsType[Problems](err); !ok || strings.Contains(err.Error(), "hunter") {
		t.Errorf("a mistake in the script: %v", err)
	}
}

func TestPicturesCoverSecrets(t *testing.T) {
	const source = "  - fill: {label: Pass}\n    value: '{{secretPass}}'\n  - fill: {label: Mail}\n    value: '{{mail}}'\n  - screenshot: a\n"
	options := Options{Resolve: fromMap(map[string]string{"secretPass": "hunter22", "mail": "m"})}
	p := newFake()
	res, err := run(t.Context(), p, mustParse(t, stepList(source)), options)
	if err != nil || len(res.Screenshots) != 1 || !slices.Equal(p.covered, []string{"{label: Pass}"}) || !slices.Equal(p.hidden, []string{"hunter22"}) {
		t.Errorf("%v, covered %q, hidden %q", err, p.covered, p.hidden)
	}

	p = newFake()
	p.texts["textbox"] = reading{text: "token-1", found: true}
	_, err = run(t.Context(), p, mustParse(t, stepList("  - read: textbox\n    save_as: a\n    secret: true\n  - screenshot: a\n")), options)
	if err != nil || !slices.Equal(p.covered, []string{"textbox"}) || !slices.Equal(p.hidden, []string{"token-1"}) {
		t.Errorf("%v, covered %q, hidden %q", err, p.covered, p.hidden)
	}
}

// Nobody knows the secret before the step has read it, so what the page shows until then
// must stay out of the report.
func TestSecretReadThatFails(t *testing.T) {
	const source = "  - read: {css: code}\n    save_as: a\n    secret: true\n    timeout_ms: 50\n"
	for _, failure := range []error{
		&saltimbanque.Error{Op: "evaluate", Kind: saltimbanque.ErrAmbiguous, Reason: "2 elements match", Matches: []string{`getByText("tok_A")`, `getByText("tok_B")`}},
		&saltimbanque.Error{Op: "evaluate", Kind: saltimbanque.ErrNotFound, Matches: []string{`getByText("tok_A")`}},
		nil, // the pattern does not match
	} {
		p := newFake()
		p.texts["{css: code}"] = reading{text: "tok_A", found: true}
		p.on = func(context.Context, string) error { return failure }
		list := source
		if failure == nil {
			list += "    matches: ^(\\d+)$\n"
		}
		res, err := run(t.Context(), p, mustParse(t, stepList(list)), Options{ScreenshotOnFailure: true})
		if err == nil || strings.Contains(everything(res, err), "tok_") {
			t.Errorf("the report holds the secret: %v", err)
		}
		if want := []string{"no picture of the failure: it may show the secret that the step reads"}; len(res.Screenshots) != 0 || !slices.Equal(res.Steps[0].Warnings, want) {
			t.Errorf("%d pictures, %q", len(res.Screenshots), res.Steps[0].Warnings)
		}
	}
}

func TestPictureBeforeASecretReadIsAWarning(t *testing.T) {
	const read = "  - read: status\n    save_as: a\n    secret: true\n"
	const picture = "  - screenshot: a\n"
	for list, want := range map[string]int{picture + read: 1, read + picture: 0, picture + strings.Replace(read, "true", "false", 1): 0} {
		p := newFake()
		p.texts["status"] = reading{text: "token-1", found: true}
		res, err := run(t.Context(), p, mustParse(t, stepList(list)), Options{})
		if err != nil || len(slices.Concat(res.Steps[0].Warnings, res.Steps[1].Warnings)) != want || len(res.Steps[0].Warnings) != 0 {
			t.Errorf("%s%v, %q", list, err, res.Steps[1].Warnings)
		}
	}
}

// A picture of the failure may outlast the limits of the script and the step, but not the
// context of the caller.
func TestFailurePictureEndsWithTheCaller(t *testing.T) {
	for name, tt := range map[string]struct {
		cancelled bool
		header    string
	}{
		"deadline":            {false, ""},
		"cancelled":           {true, ""},
		"limit of the script": {false, "timeout_ms: 1000\n"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newFake()
				p.on = func(ctx context.Context, _ string) error {
					return timeoutError(ctx, "goto", saltimbanque.ErrNavigation)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				if tt.cancelled {
					ctx, cancel = context.WithCancel(t.Context())
					time.AfterFunc(3*time.Second, cancel)
				}
				started := time.Now()
				source := tt.header + stepList("  - goto: https://a.example\n    timeout_ms: 1500\n")
				_, err := run(ctx, p, mustParse(t, source), Options{ScreenshotOnFailure: true})
				if took := time.Since(started); err == nil || took != 3*time.Second || len(*p.calls) != 2 {
					t.Errorf("took %v, calls %q", took, *p.calls)
				}
			})
		})
	}
}

func TestPictureLimits(t *testing.T) {
	const source = "  - screenshot: a\n  - screenshot: b\n  - screenshot: c\n"
	res, err := run(t.Context(), newFake(), mustParse(t, stepList(source)), Options{MaxScreenshots: 2})
	if err != nil || len(res.Screenshots) != 2 || len(res.Steps[2].Warnings) != 1 {
		t.Errorf("%v, %d pictures, %q", err, len(res.Screenshots), res.Steps[2].Warnings)
	}
	res, err = run(t.Context(), newFake(), mustParse(t, stepList(source)), Options{MaxScreenshotBytes: 5})
	if err != nil || len(res.Screenshots) != 1 || len(res.Steps[1].Warnings) != 1 {
		t.Errorf("%v, %d pictures", err, len(res.Screenshots))
	}
}

func TestServerErrorIsAWarning(t *testing.T) {
	p := newFake()
	p.status = 404
	res, err := run(t.Context(), p, mustParse(t, stepList("  - goto: https://a.example\n")), Options{})
	if err != nil || !slices.Equal(res.Steps[0].Warnings, []string{"the server answered with status 404"}) {
		t.Errorf("%v %q", err, res.Steps[0].Warnings)
	}
}

func TestInvalidScriptDoesNotRun(t *testing.T) {
	p := newFake()
	res, err := run(t.Context(), p, &Script{Steps: []Step{{Goto: "file:///x"}}}, Options{})
	if err == nil || statuses(res) != "not_run" || len(*p.calls) != 0 {
		t.Errorf("%v %s", err, statuses(res))
	}
}

func TestSmallVariants(t *testing.T) {
	p := newFake()
	source := `
  - press: Control+A
  - select: listbox
    value: ca
  - select: listbox
    index: 2
  - expect: checkbox
    state: unchecked
  - expect: textbox
    value: ""
  - expect: status
    text: ""
  - expect: page
    url: {contains: "?a=1"}
  - expect: page
    url: {matches: "/a$"}
  - goto: about:blank
`
	if _, err := run(t.Context(), p, mustParse(t, stepList(source)), Options{}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"press Control+A", "select listbox value ca", "select listbox index 2", `expect checkbox unchecked "" 0`,
		`expect textbox value "" 0`, `expect status text "" 0`, `expect url (?:\?|%3F)a=1`, `expect url /a$`, "goto about:blank",
	}
	if !slices.Equal(*p.calls, want) {
		t.Errorf("got %q", *p.calls)
	}
}

func TestAddressPattern(t *testing.T) {
	for _, tt := range []struct {
		want, address string
		match         bool
	}{
		{"/dashboard", "https://a.example/dashboard", true},
		{"/dashboard", "https://a.example/dashboard?tab=1#x", true},
		{"/dashboard", "https://a.example/dashboard/2", false},
		{"/dashboard", "https://b.example/dashboard", false},
		{"/d?tab=1", "https://a.example/d?tab=1#x", true},
		{"/d?tab=1", "https://a.example/d?tab=2", false},
		{"/d#x", "https://a.example/d#x", true},
		{"/d#x", "https://a.example/d", false},
		{"/a b/é", "https://a.example/a%20b/%C3%A9", true},
		{"https://B.example:443", "https://b.example/", true},
		{"/", "https://a.example/?q=1", true},
		{"about:blank", "about:blank", true},
	} {
		pattern, err := addressPattern("https://a.example/login", tt.want)
		if err != nil {
			t.Fatal(err)
		}
		if got := mustMatch(t, pattern, tt.address); got != tt.match {
			t.Errorf("%s against %s: %t, pattern %s", tt.want, tt.address, got, pattern)
		}
	}
}

func mustMatch(t *testing.T, pattern, s string) bool {
	t.Helper()
	re, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatal(err)
	}
	return re.MatchString(s)
}
