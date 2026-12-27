package steps_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/steps"
)

// Every button makes one mistake.
var faultyPages = map[string]string{
	"/": `<!doctype html><title>Shop</title><script src="/app.js"></script><p role=status></p>
		<button onclick="pay()">Throw</button>
		<button onclick="Promise.reject(new Error('no answer'))">Reject</button>
		<button onclick="Promise.reject('plain')">Reject a text</button>
		<button onclick="setTimeout(() => { say('late'); nothing.here }, 500)">Later</button>
		<button onclick="setTimeout(() => { nothing.here }, 1000)">Much later</button>
		<button onclick="console.error(new Error('only logged')); fetch('/missing'); new Image().src = '/missing.png'; try { pay() } catch {}; Promise.reject(1).catch(() => {})">Log</button>
		<button onclick="window.onerror = () => true; window.onunhandledrejection = e => e.preventDefault(); setTimeout(() => say('handled'), 100); Promise.reject(new Error('mine')); pay()">Handle</button>
		<button onclick="new Worker('/worker.js')">Worker</button>
		<button onclick="resize()">Resize</button>
		<button onclick="throw new Error('key ' + code.value)">Code</button><input id=code aria-label=Code>
		<button onclick="throw new Error('key' + ' '.repeat(65530) + code.value)">Far code</button>
		<button onclick="window.open('/broken')">Open</button>
		<button onclick="window.addEventListener('beforeunload', () => { throw new Error('leaves') })">Leave</button>
		<iframe name=near src="/frame"></iframe><iframe name=far src="{{far}}/frame"></iframe>`,
	"/app.js": `const say = text => document.querySelector('[role=status]').textContent = text;
function pay() {
  const total = undefined;
  total.toFixed(2);
}
function resize() {
  window.addEventListener('error', e => say(e.message));
  let height = 0;
  const box = document.body.appendChild(document.createElement('div'));
  new ResizeObserver(() => { box.style.height = ++height + 'px'; }).observe(box);
}
`,
	"/worker.js": "throw new RangeError('in the worker')",
	"/frame":     `<!doctype html><button onclick="nested.pay()">Inside</button>`,
	"/broken":    `<!doctype html><h1>Broken</h1><script>throw new SyntaxError('half a page')</script>`,
	"/fine":      `<!doctype html><h1>Fine</h1>`,
}

func serveFaulty(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text, ok := faultyPages[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if strings.HasSuffix(r.URL.Path, ".js") {
			w.Header().Set("Content-Type", "text/javascript")
		}
		_, _ = io.WriteString(w, strings.ReplaceAll(text, "{{far}}", strings.Replace("http://"+r.Host, "127.0.0.1", "localhost", 1)))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func runFaulty(t *testing.T, browser *saltimbanque.Browser, base, setting, list string) (*steps.Result, error) {
	t.Helper()
	script, err := steps.Parse([]byte("base_url: " + base + "\nfail_on_page_errors: " + setting + "\nsteps:\n  - goto: /\n" + list))
	if err != nil {
		t.Fatal(err)
	}
	page, err := browser.NewPage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = page.Close() }()
	return steps.Run(t.Context(), page, script, steps.Options{
		Resolve: func(string) (string, bool, error) { return "swordfish-42", true, nil },
	})
}

func TestPageErrorsInABrowser(t *testing.T) {
	browser, base := launch(t), serveFaulty(t)
	const fine = "  - expect: button \"Throw\"\n"
	for name, tt := range map[string]struct {
		setting string
		list    string
		step    int // that fails, from 0; -1 for none
		want    string
	}{
		"off":                {"false", "  - click: button \"Throw\"\n", -1, ""},
		"thrown":             {"true", "  - click: button \"Throw\"\n" + fine, 1, "TypeError: Cannot read properties of undefined (reading 'toFixed') (" + base + "/app.js:4:9)\n"},
		"in the last step":   {"true", fine + "  - click: button \"Throw\"\n", 2, "/app.js:4:9"},
		"rejected":           {"true", "  - click: button \"Reject\"\n" + fine, 1, "in the page: Error: no answer (" + base + "/:"},
		"rejected with text": {"true", "  - click: button \"Reject a text\"\n" + fine, 1, "in the page: plain"},
		"during a later one": {"true", "  - click: button \"Later\"\n  - expect: status\n    text: late\n  - goto: /fine\n", 2, "ReferenceError: nothing is not defined"},
		"after the end":      {"true", "  - click: button \"Much later\"\n", -1, ""},
		"logged or caught":   {"true", "  - click: button \"Log\"\n    responds: {url: /missing}\n" + fine, -1, ""},
		"handled by itself":  {"true", "  - click: button \"Handle\"\n  - expect: status\n    text: handled\n", -1, ""},
		"in an iframe":       {"true", "  - click: button \"Inside\"\n    frame: {css: \"[name=near]\"}\n" + fine, 1, "ReferenceError: nested is not defined (" + base + "/frame:1:"},
		"in a far iframe":    {"true", "  - click: button \"Inside\"\n    frame: {css: \"[name=far]\"}\n", 1, "ReferenceError: nested is not defined (http://localhost:"},
		"in a page that opens": {"true", "  - click: button \"Open\"\n    opens: other\n  - expect: heading \"Broken\"\n    page: other\n", 1,
			"SyntaxError: half a page (" + base + "/broken:1:"},
		"in a page nobody named":       {"true", "  - click: button \"Open\"\n", 1, "/broken"},
		"while it leaves":              {"true", "  - click: button \"Leave\"\n  - goto: /fine\n" + "  - expect: heading\n", 2, "Error: leaves"},
		"beside a failure":             {"true", "  - click: button \"Throw\"\n    opens: other\n    timeout_ms: 700\n", 1, "\nbesides, there was an uncaught error in the page: TypeError: "},
		"allowed text":                 {"{allow: [\"TypeError: Cannot read properties of undefined (reading 'toFixed')\"]}", "  - click: button \"Throw\"\n" + fine, -1, ""},
		"allowed part":                 {"{allow: [{contains: toFixed}]}", "  - click: button \"Throw\"\n" + fine, -1, ""},
		"allowed pattern":              {`{allow: [{matches: '^TypeError.*\(reading .(?<name>toFixed)(?!x)'}]}`, "  - click: button \"Throw\"\n" + fine, -1, ""},
		"another one allowed":          {`{allow: [{matches: '^TypeError(?=x)'}]}`, "  - click: button \"Throw\"\n" + fine, 1, "toFixed"},
		"a loop that the browser ends": {"true", "  - click: button \"Resize\"\n  - expect: status\n    contains: ResizeObserver loop\n", -1, ""},
		"secret":                       {"true", "  - fill: textbox \"Code\"\n    value: '{{secret}}'\n  - click: button \"Code\"\n", 2, "Error: key *** ("},
		// The engine keeps 64 KiB of a text. Half a secret at its end is one that nobody finds.
		"secret behind a gap": {"true", "  - fill: textbox \"Code\"\n    value: '{{secret}}'\n  - click: button \"Far code\"\n", 2, "Error: key *** ("},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := runFaulty(t, browser, base, tt.setting, tt.list)
			if tt.step < 0 {
				if err != nil {
					t.Error(err)
				}
				return
			}
			failed, ok := errors.AsType[*steps.StepError](err)
			if !ok || !errors.Is(err, steps.ErrPageError) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v\nwant %s", err, tt.want)
			}
			if failed.Index != tt.step || len(res.PageErrors) != 1 || res.PageErrors[0].Step != tt.step {
				t.Errorf("%v\nwant step %d; errors %+v", err, tt.step+1, res.PageErrors)
			}
			if strings.Contains(err.Error()+res.PageErrors[0].Stack, "swordfish") {
				t.Errorf("the report has the secret: %v", err)
			}
		})
	}
}

// A worker starts beside the page: its error comes during the click, or during the step after it.
func TestPageErrorInAWorker(t *testing.T) {
	browser, base := launch(t), serveFaulty(t)
	_, err := runFaulty(t, browser, base, "true", "  - click: button \"Worker\"\n  - expect: button \"Nowhere\"\n    timeout_ms: 1500\n")
	failed, ok := errors.AsType[*steps.StepError](err)
	want := "RangeError: in the worker (" + base + "/worker.js:1:"
	if !ok || !errors.Is(err, steps.ErrPageError) || !strings.Contains(err.Error(), want) || failed.Index == 0 {
		t.Errorf("got %v\nwant %s", err, want)
	}
}

// Another page of the same browser context is not a part of the run.
func TestPageErrorsOfAnotherPage(t *testing.T) {
	browser, base := launch(t), serveFaulty(t)
	context, err := browser.NewContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	other, err := context.NewPage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	page, err := context.NewPage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Evaluate(t.Context(), "() => { setInterval(() => { throw new Error('other') }, 5) }", nil); err != nil {
		t.Fatal(err)
	}
	script, err := steps.Parse([]byte("base_url: " + base + "\nfail_on_page_errors: true\nsteps:\n  - goto: /\n  - click: button \"Later\"\n    timeout_ms: 5000\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := steps.Run(t.Context(), page, script, steps.Options{}); err != nil {
		t.Error(err)
	}
}

// The browser tells of errors while it holds its lock. An answer to a dialog takes both locks.
func TestPageErrorsAndDialogsAtOnce(t *testing.T) {
	browser := launch(t)
	base := servePages(t, map[string]string{"/": `<button onclick="for (let i = 0; i < 30; i++) { setTimeout(() => { throw new Error('one') }); setTimeout(() => alert(i)); }">Go</button>`})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, err := runFaulty(t, browser, base, "true", "  - click: button \"Go\"\n    dialog: accept\n")
	if err == nil || !errors.Is(err, steps.ErrPageError) || ctx.Err() != nil {
		t.Errorf("got %v", err)
	}
}
