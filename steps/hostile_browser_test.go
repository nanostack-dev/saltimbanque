package steps_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/steps"
)

// These tests play pages that work against the program that runs the script.

func servePages(t *testing.T, pages map[string]string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<!doctype html>"+pages[r.URL.Path])
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// play runs a script in which {{secret}} has this value.
func play(t *testing.T, browser *saltimbanque.Browser, base, secret, list string) (*steps.Result, error) {
	t.Helper()
	script, err := steps.Parse([]byte("base_url: " + base + "\nsteps:\n" + list))
	if err != nil {
		t.Fatal(err)
	}
	page, err := browser.NewPage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = page.Close() }()
	return steps.Run(t.Context(), page, script, steps.Options{
		Resolve: func(string) (string, bool, error) { return secret, true, nil },
	})
}

func TestLongTextIsReadAsASecret(t *testing.T) {
	browser := launch(t)
	log := strings.Repeat("2026-12-24T05:17:01.123Z [info] GET /api/v1/items?id=42 -> 200 (12ms)\n", 10_000)
	for name, tt := range map[string]struct{ body, read, want string }{
		"punctuation":       {strings.Repeat("!-", 100_000), "    secret: true\n", ""},
		"a log":             {log, "    secret: true\n", ""},
		"a log with a key":  {log + "hunter2hunter2", "", ""},
		"longer than 1 MiB": {strings.Repeat("x", 1<<20+1), "", "the text is longer than 1 MiB, the limit of read: choose a smaller element"},
	} {
		t.Run(name, func(t *testing.T) {
			base := servePages(t, map[string]string{"/": "<pre>" + tt.body + "</pre>"})
			result, err := play(t, browser, base, "hunter2hunter2", "  - goto: /\n    name: '{{secret}}'\n  - read: {css: pre}\n    save_as: x\n"+tt.read)
			if got := result.Steps[1].Error; got != tt.want {
				t.Fatalf("%v", err)
			}
			if tt.want == "" && (!result.Values["x"].Secret() || len(result.Values["x"].Reveal()) < 200_000) {
				t.Errorf("the value is not a secret, or not complete")
			}
		})
	}
}

// The page has 20 MB of text. None of it may reach the program.
func TestLongTextStaysInThePage(t *testing.T) {
	browser := launch(t)
	base := servePages(t, map[string]string{"/": `<p></p><script>document.querySelector('p').textContent = 'x'.repeat(20e6)</script>`})
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := play(t, browser, base, "", "  - goto: /\n  - read: {css: p}\n    matches: '(.*)'\n    save_as: x\n")
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; err == nil || !strings.Contains(err.Error(), "longer than 1 MiB") || used > 20<<20 {
		t.Errorf("%v, %d MiB allocated", err, used>>20)
	}
}

func TestHostileAddressesDoNotHoldTheRun(t *testing.T) {
	base := servePages(t, map[string]string{"/": `<h1>Shop</h1><script>for (let i = 0; i < 4; i++) open('about:blank#' + '%....'.repeat(50000))</script>`})
	started := time.Now()
	result, err := play(t, launch(t), base, "sk_live_"+strings.Repeat("a1b2c3d4", 7), "  - goto: /?k={{secret}}\n  - expect: heading\n")
	if took := time.Since(started); err != nil || took > 15*time.Second {
		t.Errorf("%v after %v", err, took)
	}
	for _, p := range result.Pages {
		if len(p.URL) > 3000 {
			t.Errorf("an address of %d bytes is in the result", len(p.URL))
		}
	}
	if len(result.Pages) != 4 {
		t.Errorf("%d pages", len(result.Pages))
	}
}

func TestDialogsAreCounted(t *testing.T) {
	base := servePages(t, map[string]string{"/": `<script>setTimeout(() => { for (let i = 0; i < 300; i++) alert('x'.repeat(1e6)); document.title = 'done' }, 20)</script>`})
	result, err := play(t, launch(t), base, "", "  - goto: /\n  - expect: page\n    title: done\n    timeout_ms: 20000\n")
	if err != nil {
		t.Fatal(err)
	}
	report, _ := json.Marshal(result)
	if len(result.Dialogs) != 50 || len(result.Steps[0].Warnings) != 50 || len(report) > 200_000 {
		t.Errorf("%d dialogs, %d warnings, %d bytes", len(result.Dialogs), len(result.Steps[0].Warnings), len(report))
	}
	if got, want := result.Steps[1].Warnings, "the result keeps 50 of each, these are left out: 250 dialogs"; len(got) != 1 || got[0] != want {
		t.Errorf("got %q", got)
	}
}

// The list of matching elements shortens a text at a word, without dots.
func TestErrorsHideTheStartOfASecret(t *testing.T) {
	const (
		key    = "3f2b8c1e-9a7d-4e5f-8a6b-7c1d2e3f4a5b"
		phrase = "ribbon velvet cactus mother garage orphan puzzle walnut jungle copper silent wagon hazard lemon tunnel oxygen"
	)
	browser := launch(t)
	for name, tt := range map[string]struct{ secret, html, step string }{
		"key in a list":     {key, "<ul><li>" + key + " is the key of the account</li><li>Other</li></ul>", "click: {css: li}"},
		"button":            {phrase, "<button>" + phrase + "</button><button>Other</button>", "click: {css: button}"},
		"after other words": {phrase, "<ul><li>Your recovery phrase is: " + phrase + "</li><li>Other</li></ul>", "click: {css: li}"},
		"title":             {key, `<ul><li title="Copy the access key now: ` + key + `"></li><li>Other</li></ul>`, "click: {css: li}"},
		"picture":           {phrase, `<img alt="Your phrase is: ` + phrase + `"><img alt=b>`, "click: {css: img}"},
		"near match":        {phrase, "<button>Your phrase is: " + phrase + "</button>", `click: button "Your phrase"`},
		"cover":             {phrase, `<button>ok</button><div style="position:fixed;inset:0" title="` + phrase + `">` + phrase + "</div>", `click: button "ok"`},
		"text":              {phrase, "<p>" + strings.Repeat("a ", 145) + phrase + "</p>", "expect: paragraph\n    text: x"},
		"base64":            {key, "<p>Basic " + base64.StdEncoding.EncodeToString([]byte("ada:"+key)) + "</p>", "expect: paragraph\n    text: x"},
	} {
		t.Run(name, func(t *testing.T) {
			base := servePages(t, map[string]string{"/": tt.html})
			_, err := play(t, browser, base, tt.secret, "  - goto: /?k={{secret}}\n  - "+tt.step+"\n    timeout_ms: 500\n")
			if err == nil {
				t.Fatal("no error")
			}
			t.Log(err)
			encoded := base64.StdEncoding.EncodeToString([]byte("ada:" + tt.secret))
			if text := err.Error(); strings.Contains(text, tt.secret[:4]) || strings.Contains(text, encoded[8:14]) {
				t.Errorf("a part of the secret is in %s", text)
			}
		})
	}
}

func TestLatePagesAndDialogsBelongToTheClick(t *testing.T) {
	browser := launch(t)
	base := servePages(t, map[string]string{
		"/":  `<h1>Home</h1><a href=/p target=_blank rel=opener>Pop</a><button onclick="setTimeout(() => { alert('Error 500'); document.title = 'done' }, 200)">Slow</button>`,
		"/p": `<h1>Popup</h1><script>setTimeout(() => opener.document.title = 'done', 200)</script>`,
	})
	for name, list := range map[string]string{
		"a page after the last step":  "  - click: link \"Pop\"\n",
		"a page while a check runs":   "  - click: link \"Pop\"\n  - expect: page\n    title: done\n",
		"a dialog while a check runs": "  - click: button \"Slow\"\n  - expect: page\n    title: done\n",
		"a dialog two steps later":    "  - click: button \"Slow\"\n  - read: heading\n    save_as: x\n  - expect: page\n    title: done\n",
	} {
		t.Run(name, func(t *testing.T) {
			result, err := play(t, browser, base, "", "  - goto: /\n"+list)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Pages)+len(result.Dialogs) != 1 {
				t.Errorf("%d pages, %d dialogs", len(result.Pages), len(result.Dialogs))
			}
			for i, s := range result.Steps {
				if want := i == 1; want != (len(s.Warnings) == 1 && strings.Contains(s.Warnings[0], "to the click")) {
					t.Errorf("warnings of step %d: %q", i+1, s.Warnings)
				}
			}
		})
	}
}

func TestUndeclaredDownloadIsReported(t *testing.T) {
	base := servePages(t, map[string]string{
		"/": `<a href="data:text/csv,a" download=of-hunter2.csv onclick="setTimeout(() => document.title = 'done', 300)">Export</a>`,
	})
	list := "  - goto: /\n    name: for {{secret}}\n  - click: link\n  - expect: page\n    title: done\n"
	result, err := play(t, launch(t), base, "hunter2", list)
	if err != nil {
		t.Fatal(err)
	}
	want := `a download that the step does not declare was refused: "of-***.csv"; to keep it, add downloads to the click`
	if got := result.Steps[1].Warnings; len(got) != 1 || got[0] != want {
		t.Errorf("warnings: %q", got)
	}
	if len(result.Steps[2].Warnings) != 0 {
		t.Errorf("warnings of the check: %q", result.Steps[2].Warnings)
	}
}

// Every step sees the text as a person does.
func TestReadAndExpectSeeTheSameText(t *testing.T) {
	browser := launch(t)
	base := servePages(t, map[string]string{"/": `
<span id=id style="text-transform:uppercase">ab-12</span>
<p role=status>Order <span style="text-transform:uppercase">ab-12</span> is<br>paid <i hidden>not yet</i></p>
<p id=price>
  1&nbsp;234,50&nbsp;€
</p>
<div id=shadow>Total: <my-price style="text-transform:uppercase">light <b>7</b></my-price> only</div>
<input type=submit value="Send it">
<form id=form>In a form<input name=innerText hidden></form>
<script>document.querySelector('my-price').attachShadow({ mode: 'open' }).innerHTML =
	'<style>b { color: red }</style><b>twelve</b><i style="display:none">hidden</i> <slot></slot><p>euros</p>';
	Array.from = list => [].slice.call(list) // as old libraries do</script>`})
	for name, tt := range map[string]struct{ list, read string }{
		"case":               {"  - read: {css: '#id'}\n    save_as: x\n  - expect: status\n    contains: Order {{steps.x}} is paid\n", "AB-12"},
		"line break":         {"  - read: status\n    save_as: x\n  - expect: status\n    text: Order AB-12 is paid\n", "Order AB-12 is paid"},
		"pattern":            {"  - read: status\n    save_as: x\n    matches: 'is (\\w+)$'\n  - expect: status\n    matches: 'is (\\w+)$'\n", "paid"},
		"non-breaking space": {"  - read: {css: '#price'}\n    save_as: x\n    matches: '^([\\d\\s,]+)\\s€$'\n  - expect: {css: '#price'}\n    matches: '^([\\d\\s,]+)\\s€$'\n", "1 234,50"},
		"lookbehind":         {"  - read: {css: '#price'}\n    save_as: x\n    matches: '(?<=1\\s)(\\d+)'\n", "234"},
		"shadow root":        {"  - read: {css: '#shadow'}\n    save_as: x\n  - expect: {css: '#shadow'}\n    text: '{{steps.x}}'\n", "Total: TWELVE LIGHT 7 EUROS only"},
		"button":             {"  - read: button\n    save_as: x\n  - expect: button\n    text: '{{steps.x}}'\n", "Send it"},
		"control in a form":  {"  - read: {css: '#form'}\n    save_as: x\n  - expect: {css: '#form'}\n    text: '{{steps.x}}'\n", "In a form"},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := play(t, browser, base, "", "  - goto: /\n"+strings.ReplaceAll(tt.list, "\n  - ", "\n    timeout_ms: 1000\n  - ")+"    timeout_ms: 1000\n")
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Values["x"].Reveal(); got != tt.read {
				t.Errorf("read %q, want %q", got, tt.read)
			}
		})
	}
}

func TestExpectTextWaits(t *testing.T) {
	browser := launch(t)
	base := servePages(t, map[string]string{
		"/":  `<p role=status>Loading</p><script>setTimeout(() => document.querySelector('p').textContent = 'Ready', 300)</script>`,
		"/b": `<p role=status>Ready</p><p id=gone>Soon gone</p><script>setTimeout(() => gone.remove(), 100)</script>`,
		"/a": `<script>setTimeout(() => location = '/', 150)</script><p role=status>Moving</p>`,
	})
	if _, err := play(t, browser, base, "", "  - goto: /a\n  - expect: status\n    text: Ready\n"); err != nil {
		t.Error(err)
	}
	for list, want := range map[string]string{
		"  - expect: status\n    text: Done\n":            `expect to have text: found "Ready", expected "Done"; gave up after 1.5s, the timeout_ms of this step`,
		"  - expect: status\n    contains: Done\n":        `expect to contain text: found "Ready", expected "Done"; gave up after 1.5s, the timeout_ms of this step`,
		"  - expect: status\n    matches: ^D\n":           `expect to have text: found "Ready", expected /^D/; gave up after 1.5s, the timeout_ms of this step`,
		"  - expect: {css: '#gone'}\n    text: Done\n":    `expect to have text: no element matches; gave up after 1.5s, the timeout_ms of this step`,
		"  - expect: alert\n    text: Done\n":             `expect to have text: no element matches; gave up after 1.5s, the timeout_ms of this step`,
		"  - expect: page\n    url: /c?x={{secret}}\n":    `expect to have URL: the address is "` + base + `/b", expected "` + base + `/c?x=***"; gave up after 1.5s, the timeout_ms of this step`,
		"  - expect: page\n    url: {contains: cart}\n":   `expect to have URL: the address is "` + base + `/b", expected one that contains "cart"; gave up after 1.5s, the timeout_ms of this step`,
		"  - expect: page\n    url: {matches: 'cart$'}\n": `expect to have URL: the address is "` + base + `/b", expected one that matches /cart$/; gave up after 1.5s, the timeout_ms of this step`,
	} {
		result, err := play(t, browser, base, "s3cret-key", "  - goto: /b\n"+list+"    timeout_ms: 1500\n")
		if err == nil || result.Steps[1].Error != want {
			t.Errorf("\n got %s\nwant %s", result.Steps[1].Error, want)
		}
	}
}

// The report of a step that failed must not hold the secret that it should read.
func TestSecretReadFindsSeveralElements(t *testing.T) {
	base := servePages(t, map[string]string{"/": "<code>tok_AAAA1111</code><code>tok_BBBB2222</code>"})
	script, err := steps.Parse([]byte("base_url: " + base + "\nsteps:\n  - goto: /\n  - read: {css: code}\n    save_as: tok\n    secret: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	page, err := launch(t).NewPage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	result, err := steps.Run(t.Context(), page, script, steps.Options{ScreenshotOnFailure: true})
	engine, ok := errors.AsType[*saltimbanque.Error](err)
	if !ok || !errors.Is(err, saltimbanque.ErrAmbiguous) || len(engine.Matches) != 0 || strings.Contains(err.Error()+engine.Error(), "tok_") || len(result.Screenshots) != 0 {
		t.Errorf("%v, %d pictures", err, len(result.Screenshots))
	}
}

func TestEngineErrorHidesSecretsInAddresses(t *testing.T) {
	browser := launch(t)
	base := servePages(t, map[string]string{"/": "<h1>x</h1>"})
	for _, secret := range []string{"correct horse battery", "k7Jp+9xQ2mLw/Rt5v=="} {
		for _, url := range []string{"/x?k={{secret}}", "{contains: '{{secret}}'}", "{matches: '{{secret}}'}"} {
			_, err := play(t, browser, base, secret, "  - goto: /\n  - expect: page\n    url: "+url+"\n    timeout_ms: 100\n")
			engine, ok := errors.AsType[*saltimbanque.Error](err)
			if !ok {
				t.Fatal(err)
			}
			if text := fmt.Sprintf("%v %+v", err, *engine); strings.Contains(text, secret[:4]) || strings.Contains(text, "battery") {
				t.Errorf("%s: %s", url, text)
			}
		}
	}
}

func TestNameOfADownloadHidesSecrets(t *testing.T) {
	const secret = `wJal:UtnF/K7MDENG+bPx"RfiCY==`
	base := servePages(t, map[string]string{"/": `<a href="data:text/csv,a" onclick="setTimeout(() => document.title = 'done', 300)">Export</a>
		<script>document.links[0].download = 'x-' + ` + "`" + secret + "`" + ` + '.csv'</script>`})
	result, err := play(t, launch(t), base, secret, "  - goto: /\n    name: for {{secret}}\n  - click: link\n    downloads: a\n  - click: link\n  - expect: page\n    title: done\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Downloads[0].File; got != "x-***.csv" {
		t.Errorf("the file is %q", got)
	}
	if got := result.Steps[2].Warnings; len(got) != 1 || !strings.Contains(got[0], `refused: "x-***.csv"`) {
		t.Errorf("warnings: %q", got)
	}
}

// A test for saved data opens the page again. An address with a # is no exception.
func TestGotoLoadsThePageAgain(t *testing.T) {
	browser := launch(t)
	base := servePages(t, map[string]string{"/": `<button onclick="this.textContent = 'Added'">Add</button><p role=status>Home</p>
		<script>onhashchange = () => document.querySelector('p').textContent = location.hash</script>`})
	for _, address := range []string{"/", "/#/cart", "/?a=1#/the cart|é"} {
		list := fmt.Sprintf("  - goto: %q\n  - click: button \"Add\"\n  - goto: %q\n  - expect: button \"Add\"\n    timeout_ms: 1000\n", address, address)
		if _, err := play(t, browser, base, "", list); err != nil {
			t.Errorf("%s: %v", address, err)
		}
	}
	// Another part of the same page is not a new page, for the browser too.
	list := "  - goto: /#/cart\n  - click: button \"Add\"\n  - goto: /#/orders\n  - expect: button \"Added\"\n  - expect: status\n    text: \"#/orders\"\n"
	if _, err := play(t, browser, base, "", list); err != nil {
		t.Error(err)
	}
}

// The browser says nothing of who opened these tabs.
func TestTabOfAKeyOrTheMiddleButton(t *testing.T) {
	browser := launch(t)
	base := servePages(t, map[string]string{"/": `<a href=/p>Receipt</a>`, "/p": `<h1>Paid</h1>`})
	for _, how := range []string{"button: middle", "modifiers: [ControlOrMeta]", "modifiers: [Shift]"} {
		list := "  - goto: /\n  - click: link\n    " + how + "\n    opens: receipt\n    timeout_ms: 5000\n  - expect: heading \"Paid\"\n    page: receipt\n"
		result, err := play(t, browser, base, "", list)
		if err != nil {
			t.Errorf("%s: %v", how, err)
		}
		if len(result.Pages) != 1 || result.Pages[0].Name != "receipt" || len(result.Steps[1].Warnings) != 0 {
			t.Errorf("%s: pages %v, warnings %q", how, result.Pages, result.Steps[1].Warnings)
		}
	}
}
