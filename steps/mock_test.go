package steps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

func TestMocksKeepEveryKey(t *testing.T) {
	s := mustParse(t, `base_url: https://shop.example
mocks:
  - url: "**/api/stock/{a,b}"
    method: POST
    status: 201
    json:
      available: true
      # a comment
      list: [1, -2.5e3, null, ~, 2026-12-24, "007", yes, {deep: "a\nb"}]
      "a: b": 'x # y'
    headers: {X-Total: 3, x: "a: b"}
    times: 2
    delay: 1500ms
  - {url: /api/cart, body: "", content_type: text/csv}
  - {url: "https://cdn.example/**", abort: true}
steps:
  - mock: {url: "**/late", delay: 2s}
    name: Slow
  - goto: /
    responds: {url: /api/me, method: GET, status: 200}
  - press: Enter
    responds: {url: "**/api/{{x}}"}
`)
	want := `{"available": true, "list": [1, -2.5e3, null, null, "2026-12-24", "007", "yes", {"deep": "a\nb"}], "a: b": "x # y"}`
	if got := string(s.Mocks[0].JSON); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if m := s.Mocks[0]; m.Times != 2 || m.Delay != Duration(1500*time.Millisecond) || m.Headers["X-Total"] != "3" || m.String() != "POST **/api/stock/{a,b}" {
		t.Errorf("got %+v", m)
	}
	used := map[string]bool{}
	for i := range s.Mocks {
		for _, f := range setFields(mockKeys, &s.Mocks[i]) {
			used[f.name] = true
		}
	}
	if len(used) != len(mockKeys) {
		t.Errorf("the example uses only %v", used)
	}

	out, err := Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if back := mustParse(t, string(out)); !reflect.DeepEqual(s, back) {
		t.Errorf("Marshal changes the script:\n%s", out)
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back Script
	if err := json.Unmarshal(data, &back); err != nil || !reflect.DeepEqual(s, &back) {
		t.Errorf("JSON changes the script: %v\n%s", err, data)
	}
}

func TestMistakesInMocks(t *testing.T) {
	for source, want := range map[string]string{
		`{url: "**/a"}`:                                     `a mock needs what the request gets: status, json or body, or abort: true, or a delay`,
		`{status: 200}`:                                     `the url is missing: write a pattern such as **/api/cart`,
		`{url: api/cart, status: 200}`:                      `"api/cart" matches no address: start with **/, with / or with https://`,
		`{url: /api/cart, status: 200}`:                     `"/api/cart" is a relative address: set base_url at the top of the file, or start with **/`,
		`{url: "**/{a", status: 200}`:                       `the pattern "**/{a" has a { without }`,
		`{url: "**/a", status: 99}`:                         `status goes from 200 to 599, not 99`,
		`{url: "**/a", json: 1, body: a}`:                   `a mock has one content: json or body`,
		`{url: "**/a", abort: true, status: 1}`:             `a mock with abort gives no answer`,
		`{url: "**/a", content_type: text/csv}`:             `content_type needs a content: add json or body`,
		`{url: "**/a", method: post, status: 1}`:            `did you mean POST?`,
		`{url: "**/a", delay: 2}`:                           `"2" is not a time: write a number and its unit, such as 2s or 500ms`,
		`{url: "**/a", delay: 1h}`:                          `"1h" is not a time`,
		`{url: "**/a", delay: 30s}`:                         `a delay goes from 1ms to 20s, not 30s`,
		`{url: "**/a", json: 007}`:                          `007 is not a number in JSON: for a text, quote it: "007"`,
		`{url: "**/a", json: .5}`:                           `.5 is not a number in JSON`,
		`{url: "**/a", json: 1e999}`:                        `1e999 is not a number in JSON`,
		`{url: "**/a", json: {a: }}`:                        `the value is missing: write null, or "" for an empty text`,
		`{url: "**/a", json: {a: 1, a: 2}}`:                 `"a" is written twice`,
		`{url: "**/a", json: {a: "{{ }}"}}`:                 `"{{ }}" is not a name: write {{name}}`,
		`{url: "**/a", headers: {Content-Type: text/html}}`: `write content_type beside headers, not in them`,
		`{url: "**/a", headers: {content-length: 1}}`:       `the content of the mock decides about content-length: remove it`,
		`{url: "**/a", headers: {"a b": 1}}`:                `"a b" is not the name of a header`,
		`{url: "**/a", headers: []}`:                        `want names and values, such as {X-Total: 3}`,
		`{url: "**/a", statusCode: 200}`:                    `did you mean status?`,
		`{url: "**/a", path: x.json}`:                       `did you mean url?`,
		`{url: "**/a", body: a, content_type: csv}`:         `"csv" is not a content type: write one such as text/csv`,
		`{url: "**/a", body: a, content_type: text/html}`:   `a mock cannot be a page or a script: text/html is for the server alone`,
	} {
		_, err := Parse([]byte("steps:\n  - mock: " + source + "\n"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n got %v\nwant %s", source, err, want)
		}
	}
	for _, kind := range []string{"application/xhtml+xml", "image/svg+xml", "Text/HTML; charset=utf-8", "application/javascript", "text/x-ecmascript", "application/wasm"} {
		_, err := Parse([]byte("steps:\n  - mock: {url: '**', body: a, content_type: " + quote(kind) + "}\n"))
		if err == nil {
			t.Errorf("a mock can be %s", kind)
		}
	}
	for source, want := range map[string]string{
		"- mocks: a": `did you mean mock?`,
		"- route: a": `did you mean mock, to answer requests in place of the server?`,
		"- mock: {url: '**', status: 200}\n    page: a":            `mock has no option page`,
		"- fill: textbox\n    value: a\n    responds: {url: '**'}": `fill has no option responds`,
		"- press: Enter\n    responds: {status: 200}":              `the url is missing`,
		"- press: Enter\n    responds: {url: '**', body: 1}":       `unknown key "body"`,
	} {
		_, err := Parse([]byte("steps:\n  " + source + "\n"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n got %v\nwant %s", source, err, want)
		}
	}
	for source, want := range map[string]string{
		"mocks: {url: a}": `mocks is a list: start each mock with "- "`,
		"mocks: []":       `the list is empty`,
		"mocks: [{url: '**/{{steps.x}}', status: 200}]": `no earlier step saves "x"`,
	} {
		_, err := Parse([]byte(source + "\nsteps:\n  - screenshot: a\n"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n got %v\nwant %s", source, err, want)
		}
	}
	if err := (&Script{Steps: []Step{{Mock: &Mock{URL: "**", JSON: json.RawMessage("{")}}}}).Validate(); err == nil || !strings.Contains(err.Error(), "this is not JSON") {
		t.Errorf("got %v", err)
	}
}

// fakeRequest records what a mock decided.
type fakeRequest struct {
	verb, kind string
	got        chan string
}

func (q fakeRequest) method() string  { return q.verb }
func (q fakeRequest) address() string { return "https://shop.example/api/cart?token=secret-token" }
func (q fakeRequest) asksFor() string { return q.kind }
func (q fakeRequest) fulfill(_ context.Context, reply saltimbanque.Reply) error {
	q.got <- fmt.Sprintf("%d %s %s", reply.Status, reply.ContentType, reply.Body)
	return nil
}
func (q fakeRequest) next(context.Context) error  { q.got <- "next"; return nil }
func (q fakeRequest) send(context.Context) error  { q.got <- "send"; return nil }
func (q fakeRequest) abort(context.Context) error { q.got <- "abort"; return nil }

// asks sends requests to the newest mock at the time of a call to the browser.
func asks(p *fakePage, requests ...string) string {
	var out []string
	for _, request := range requests {
		verb, kind, _ := strings.Cut(request, " ")
		q := fakeRequest{verb, kind, make(chan string, 1)}
		if err := p.mocks[0].answer(context.Background(), q); err != nil {
			out = append(out, err.Error())
			continue
		}
		out = append(out, <-q.got)
	}
	return strings.Join(out, ", ")
}

func TestMocksDecide(t *testing.T) {
	for source, want := range map[string]string{
		`{url: "**", json: {a: "{{x}}"}}`:        `0 application/json {"a": "1*"}, 0 application/json {"a": "1*"}, next, next, next, next`,
		`{url: "**", method: POST, status: 500}`: `next, 500  , next, next, next, next`,
		`{url: "**", body: "{{x}}", times: 1}`:   `0 text/plain; charset=utf-8 1*, next, next, next, next, next`,
		`{url: "**", abort: true}`:               `abort, abort, abort, abort, abort, abort`,
		`{url: "**", delay: 1ms}`:                `send, send, send, send, send, send`,
		`{url: "**", method: PUT, delay: 1ms}`:   `next, next, next, next, next, next`,
	} {
		p := newFake()
		got := ""
		p.on = func(_ context.Context, call string) error {
			if strings.HasPrefix(call, "press") {
				got = asks(p, "GET fetch", "POST xhr", "GET document", "GET script", "GET other", "GET ")
			}
			return nil
		}
		script, err := Parse([]byte("steps:\n  - mock: " + source + "\n  - press: Enter\n"))
		if err != nil {
			t.Fatal(err)
		}
		res, err := run(t.Context(), p, script, Options{Resolve: fromMap(map[string]string{"x": "1*"})})
		if err != nil || got != want {
			t.Errorf("%s: %v\n got %s\nwant %s", source, err, got, want)
		}
		if len(p.mocks) != 0 {
			t.Errorf("%s: the mock is in force after the run", source)
		}
		warned := strings.Contains(source, "json") || strings.Contains(source, "body")
		if got := len(res.Steps[1].Warnings); (got == 1) != warned || got > 1 {
			t.Errorf("%s: warnings %q", source, res.Steps[1].Warnings)
		}
	}
}

func TestMockNotesHideSecrets(t *testing.T) {
	p := newFake()
	p.on = func(_ context.Context, call string) error {
		if strings.HasPrefix(call, "press") {
			asks(p, "GET script")
		}
		return nil
	}
	script := mustParse(t, "mocks: [{url: '**/{{secret}}', json: 1}]\nsteps:\n  - press: Enter\n")
	res, err := run(t.Context(), p, script, Options{Resolve: fromMap(map[string]string{"secret": "secret-token"})})
	if err != nil {
		t.Fatal(err)
	}
	want := `the mock "**/***" has data, so it does not answer this script, which went to the server: https://shop.example/api/cart?token=***`
	if got := res.Steps[0].Warnings; !slices.Equal(got, []string{want}) {
		t.Errorf("got %q", got)
	}
}

func TestMockRefusesALineBreakInAHeader(t *testing.T) {
	script := mustParse(t, "steps:\n  - mock: {url: '**', headers: {X-A: '{{x}}'}}\n")
	_, err := run(t.Context(), newFake(), script, Options{Resolve: fromMap(map[string]string{"x": "a\r\nX-B: b"})})
	if err == nil || !strings.Contains(err.Error(), "the header X-A holds a line break") {
		t.Errorf("got %v", err)
	}
}

// A value that holds a sign of a pattern means this sign.
func TestValuesInMockAddresses(t *testing.T) {
	p := newFake()
	script := mustParse(t, "base_url: https://shop.example\nmocks: [{url: '/api/{{x}}/*', abort: true}]\nsteps:\n  - press: Enter\n")
	if _, err := run(t.Context(), p, script, Options{Resolve: fromMap(map[string]string{"x": "a*{b}"})}); err != nil {
		t.Fatal(err)
	}
	if want := []string{`mock https://shop.example/api/a\*\{b\}/*`, "press Enter"}; !slices.Equal(*p.calls, want) {
		t.Errorf("got %q", *p.calls)
	}
	p = newFake()
	p.on = func(context.Context, string) error { return errors.New("the page is closed") }
	res, err := run(t.Context(), p, mustParse(t, "mocks: [{url: '**', abort: true}]\nsteps:\n  - press: Enter\n"), Options{})
	if err == nil || err.Error() != "mocks[0]: the page is closed" || res.Steps[0].Status != NotRun {
		t.Errorf("got %v, %v", err, res.Steps)
	}
}

// A delay ends with the run, so no request waits for a program that has gone on.
func TestDelayEndsWithTheRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newFake()
		q := fakeRequest{"GET", "document", make(chan string, 1)}
		started := time.Now()
		p.on = func(_ context.Context, call string) error {
			if strings.HasPrefix(call, "press") {
				answer := p.mocks[0].answer
				go func() { _ = answer(context.Background(), q) }()
				time.Sleep(time.Second)
			}
			return nil
		}
		if _, err := run(t.Context(), p, mustParse(t, "mocks: [{url: '**', delay: 20s}]\nsteps:\n  - press: Enter\n"), Options{}); err != nil {
			t.Fatal(err)
		}
		if got := <-q.got; got != "send" || time.Since(started) > 2*time.Second {
			t.Errorf("got %s after %s", got, time.Since(started))
		}
	})
}

// slowRequest counts the answers that are on their way to the browser.
type slowRequest struct {
	fakeRequest
	now, most *atomic.Int64
}

func (q slowRequest) fulfill(ctx context.Context, reply saltimbanque.Reply) error {
	if n := q.now.Add(1); n > q.most.Load() {
		q.most.Store(n)
	}
	time.Sleep(time.Millisecond)
	q.now.Add(-1)
	return q.fakeRequest.fulfill(ctx, reply)
}

// Each answer on its way holds a copy of its content, so many that waited do not go at once.
func TestManyAnswersAfterADelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const requests = 1000
		p := newFake()
		got := make(chan string, requests)
		var now, most atomic.Int64
		p.on = func(_ context.Context, call string) error {
			if strings.HasPrefix(call, "press") {
				answer := p.mocks[0].answer
				for range requests {
					go func() { _ = answer(context.Background(), slowRequest{fakeRequest{"GET", "fetch", got}, &now, &most}) }()
				}
				time.Sleep(2 * time.Second)
			}
			return nil
		}
		if _, err := run(t.Context(), p, mustParse(t, "mocks: [{url: '**', delay: 1s, body: text}]\nsteps:\n  - press: Enter\n"), Options{}); err != nil {
			t.Fatal(err)
		}
		if len(got) != requests || most.Load() > maxAnswers {
			t.Errorf("%d answers, %d of them at once", len(got), most.Load())
		}
	})
}

func TestResponds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const wanted = "\n    timeout_ms: 1000\n    responds: {url: '**/api', method: POST, status: 200}\n"
		for _, step := range []string{"goto: https://shop.example/", "click: button", "press: Enter", "drag: button\n    by: {x: 9, y: 0}"} {
			p := newFake()
			p.responses = []fakeResponse{{"GET", 200}, {"POST", 500}, {"POST", 200}, {"POST", 201}}
			if _, err := run(t.Context(), p, mustParse(t, "steps:\n  - "+step+wanted), Options{}); err != nil {
				t.Fatal(err)
			}
			if got := len(*p.calls); got != 4 { // the action and three answers
				t.Errorf("%s: got %q", step, *p.calls)
			}
		}
		script := mustParse(t, "steps:\n  - click: button"+wanted)
		for want, responses := range map[string][]fakeResponse{
			"POST https://shop.example/api got status 500, expected 200; gave up after 1s, the timeout_ms of this step": {{"GET", 200}, {"POST", 500}},
			"no answer came for POST **/api; gave up after 1s, the timeout_ms of this step":                             {{"GET", 200}},
		} {
			p := newFake()
			p.responses = responses
			res, err := run(t.Context(), p, script, Options{})
			if !errors.Is(err, saltimbanque.ErrExpectation) || res.Steps[0].Error != want {
				t.Errorf("got  %v\nwant %s", res.Steps[0].Error, want)
			}
		}
	})
}
