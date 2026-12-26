package steps_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/png"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
	"github.com/nanostack-dev/saltimbanque/steps"
)

const password = "correct horse"

// The scenarios repeat, on local pages, what the benchmark does on public sites.
var scenarios = map[string]string{
	"wiki": `
  - goto: /wiki.html
  - fill: {placeholder: Search the wiki}
    value: Chromium (web browser)
  - click: button "Search"
  - expect: heading "Chromium (web browser)"
  - click: link "View history"
  - expect: {text: Revision history, exact: false}
  - expect: page
    url: /history.html
  - expect: page
    title: History
`,
	"repository": `
  - goto: /repo.html
  - click: link "docs, (Directory)"
  - expect: heading "docs"
  - click: link "getting-started.md, (File)"
  - expect: {role: heading, name: Getting Started, exact: false}
  - click: link "Issues"
  - expect: link "New issue"
  - expect: page
    url: /repo.html#issues
`,
	"docs": `
  - goto: /docs.html
  - click: button "Search"
  - fill: {placeholder: Search docs}
    value: useDeferredValue
  - click: option "useDeferredValue"
  - expect: heading "useDeferredValue"
  - click: link "useEffect"
  - expect: paragraph
    contains: useEffect is a hook
`,
	"store": `
  - goto: /store.html
  - fill: {placeholder: Username}
    value: ada
  - fill: {placeholder: Password}
    value: "{{password}}"
  - click: button "Login"
  - click: {css: "[data-test=add-backpack]"}
  - click: {css: "[data-test=cart]"}
  - expect: {text: 1 item}
  - click: button "Checkout"
  - fill: {placeholder: First name}
    value: Ada
  - fill: {placeholder: Last name}
    value: Lovelace
  - fill: {placeholder: Postal code}
    value: 01001
  - click: button "Continue"
  - click: button "Finish"
  - expect: {text: Thank you for your order!}
`,
	"dashboards": `
  - goto: /boards.html
  - expect: link
    count: 301
  - fill: {placeholder: Search for dashboards}
    value: Time series graphs
  - expect: link
    count: 1
  - click: link "Time series graphs"
  - expect: {css: "[data-panel] canvas"}
`,
	"reference": `
  - goto: /reference.html
  - click: button "Search the site"
  - fill: combobox "Search"
    value: dialog element
  - click: option "<dialog> HTML dialog element"
  - expect: heading "<dialog> HTML dialog element"
`,
	"reference frame": `
  - goto: /reference.html
  - expect: {text: Something small enough, exact: false}
    frame: {title: Example}
    state: hidden
  - click: {css: summary}
    frame: {css: "iframe[src*=runner]"}
  - expect: {text: Something small enough, exact: false}
    frame: {css: "iframe[src*=runner]"}
`,
	"plan": `
  - goto: /plan.html
  - drag: button "Move"
    within: {role: listitem, has_text: Milk}
    to: {role: listitem, has_text: Done}
  - expect: status
    text: Bread, Done, Milk
  - drag: slider "Price"
    by: {x: 40, y: 0}
  - expect: slider "Price"
    value: "140"
  - drag: note
    by: {x: 100, y: 60}
  - expect: status
    text: Note at 600, 100
`,
	"account": `
  - goto: /account.html
  - click: button "Accept cookies"
    optional: true
    timeout_ms: 300
  - click: button "Delete"
    within: row "Invoice 7 Delete"
    dialog: accept
  - expect: row
    count: 1
  - select: {label: Country}
    option: Canada
  - expect: {label: Country}
    value: ca
  - check: {label: I accept the terms}
  - expect: checkbox
    state: checked
  - upload: {label: Logo}
    files: [logo]
  - expect: {css: "#logo"}
    text: "logo.txt: the logo"
  - fill: textbox "Card number"
    frame: {title: Secure payment}
    value: "4242424242424242"
  - expect: {text: 16 digits}
    frame: {title: Secure payment}
  - click: button "Say hello"
  - click: link "Export"
    downloads: report
  - click: link "Receipt"
    opens: receipt
  - read: {testid: order-id}
    page: receipt
    matches: "Order (\\d+)"
    save_as: orderId
  - expect: status
    page: receipt
    contains: Order {{steps.orderId}} is paid
  - fill: {label: Token}
    value: "{{password}}"
  - read: {label: Token}
    save_as: token
  - screenshot: end
`,
}

func launch(t *testing.T) *saltimbanque.Browser {
	t.Helper()
	testserver.Browser(t)
	browser, err := testserver.Launch(func() (*saltimbanque.Browser, error) { return saltimbanque.Launch(t.Context()) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	return browser
}

func serve(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.FileServer(http.Dir("testdata/pages")))
	t.Cleanup(server.Close)
	return server.URL
}

func runScript(t *testing.T, browser *saltimbanque.Browser, base, list string) (*steps.Result, error) {
	t.Helper()
	script, err := steps.Parse([]byte("base_url: " + base + "\nviewport: 1000x700\ntimeout_ms: 20000\nsteps:" + list))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	page, err := browser.NewPage(ctx, script.ContextOptions()...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = page.Close() }()
	return steps.Run(ctx, page, script, steps.Options{
		ScreenshotOnFailure: true,
		Resolve: func(name string) (string, bool, error) {
			if name != "password" {
				return "", false, errors.New("not defined")
			}
			return password, true, nil
		},
		OpenFile: func(name string) (saltimbanque.File, error) {
			return saltimbanque.File{Name: name + ".txt", MIMEType: "text/plain", Body: strings.NewReader("the " + name)}, nil
		},
	})
}

func TestScenarios(t *testing.T) {
	browser, base := launch(t), serve(t)
	for name, list := range scenarios {
		t.Run(name, func(t *testing.T) {
			result, err := runScript(t, browser, base, list)
			if err != nil {
				t.Fatal(err)
			}
			report, _ := json.Marshal(result)
			if bytes.Contains(report, []byte(password)) {
				t.Errorf("the report holds the password: %s", report)
			}
			if name == "account" {
				checkAccount(t, result)
			}
		})
	}
}

func checkAccount(t *testing.T, r *steps.Result) {
	t.Helper()
	if r.Steps[1].Status != steps.Skipped {
		t.Errorf("optional click: %+v", r.Steps[1])
	}
	if got := r.Values["orderId"].Reveal(); got != "4711" {
		t.Errorf("orderId is %q", got)
	}
	if v := r.Values["token"]; !v.Secret() || v.Reveal() != password {
		t.Errorf("token is %v", v)
	}
	if len(r.Dialogs) != 1 || r.Dialogs[0].Message != "Hello" || r.Dialogs[0].Type != "alert" {
		t.Errorf("dialogs: %+v", r.Dialogs)
	}
	if len(r.Downloads) != 1 || r.Downloads[0].Bytes != 5 || r.Downloads[0].File != "report.csv" {
		t.Errorf("downloads: %+v", r.Downloads)
	}
	if len(r.Pages) != 1 || r.Pages[0].Name != "receipt" || !strings.HasSuffix(r.Pages[0].URL, "/receipt.html") {
		t.Errorf("pages: %+v", r.Pages)
	}
	if len(r.Screenshots) != 1 {
		t.Fatalf("%d pictures", len(r.Screenshots))
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(r.Screenshots[0].Bytes))
	if err != nil || format != "png" || config.Width != 1000 || config.Height != 700 {
		t.Errorf("picture: %s %+v %v", format, config, err)
	}
}

// Two scripts on one page, the second with the clock of the first.
func TestClockOfTheScript(t *testing.T) {
	browser, base := launch(t), serve(t)
	parse := func(list string) *steps.Script {
		script, err := steps.Parse([]byte("base_url: " + base + "\ntimeout_ms: 20000\nclock: 2026-12-24T09:00:00Z\nsteps:" + list))
		if err != nil {
			t.Fatal(err)
		}
		return script
	}
	first := parse(`
  - goto: /session.html
  - expect: status
    text: Signed in at 09:00
  - clock: {pause_at: 2026-12-24T09:20:00Z}
  - click: button "Continue"
  - clock: {run_for: 29m}
  - expect: status
    text: Signed in at 09:20
  - clock: {fast_forward: 1m}
  - expect: heading "Your session has ended"
  - clock: {system_time: 2026-12-24T12:00:00Z}
  - goto: /session.html
  - expect: status
    text: Signed in at 12:00
  - clock: {fixed_time: 2026-12-24T13:00:00Z}
  - clock: {resume: true}
  - click: button "Continue"
  - expect: status
    text: Signed in at 13:00
`)
	page, err := browser.NewPage(t.Context(), first.ContextOptions()...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := steps.Run(t.Context(), page, first, steps.Options{}); err != nil {
		t.Fatal(err)
	}
	second := parse(`
  - expect: status
    text: Signed in at 13:00
  - clock: {pause_at: 2026-12-24T12:00:00Z}
`)
	_, err = steps.Run(t.Context(), page, second, steps.Options{})
	if !errors.Is(err, saltimbanque.ErrInvalid) || !strings.Contains(err.Error(), "2026-12-24T12:00:00Z is in the past: the pages have 2026-12-24T13:00:00Z") {
		t.Errorf("got %v", err)
	}
}

func TestRunRecordsAHARFile(t *testing.T) {
	browser, base := launch(t), serve(t)
	script, err := steps.Parse([]byte("base_url: " + base + "\nsteps:\n  - goto: /account.html?token={{password}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	page, err := browser.NewPage(t.Context(), script.ContextOptions()...)
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	var out bytes.Buffer
	if _, err := steps.Run(t.Context(), page, script, steps.Options{
		HAR: &out, Resolve: func(string) (string, bool, error) { return password, true, nil },
	}); err != nil {
		t.Fatal(err)
	}
	var file struct {
		Log struct {
			Entries []struct{ Request struct{ URL string } }
		}
	}
	if err := json.Unmarshal(out.Bytes(), &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Log.Entries) == 0 || !strings.HasSuffix(file.Log.Entries[0].Request.URL, "/account.html?token=***") {
		t.Errorf("requests: %+v", file.Log.Entries)
	}
	if bytes.Contains(out.Bytes(), []byte(password)) {
		t.Error("the file holds the password")
	}
}

func TestRunRecordsATrace(t *testing.T) {
	browser, base := launch(t), serve(t)
	script, err := steps.Parse([]byte("base_url: " + base + "\nsteps:\n  - goto: /account.html?token={{password}}\n    name: Open the account of {{password}}\n" +
		"  - fill: {label: Token}\n    value: '{{password}}'\n"))
	if err != nil {
		t.Fatal(err)
	}
	page, err := browser.NewPage(t.Context(), script.ContextOptions()...)
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	var out bytes.Buffer
	if _, err := steps.Run(t.Context(), page, script, steps.Options{
		Trace: &out, Resolve: func(string) (string, bool, error) { return password, true, nil },
	}); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range z.File {
		text, err := fs.ReadFile(z, f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(text, []byte(password)) {
			t.Errorf("%s has the password", f.Name)
		}
		if f.Name == "trace.trace" && (!bytes.Contains(text, []byte(`"title":"Open the account of ***"`)) || !bytes.Contains(text, []byte(`"method":"fill"`))) {
			t.Errorf("the steps are missing in %s", text)
		}
	}
}

// What a killed program leaves is removed by the next browser, but only from its own directories.
func TestRecordingsAreInAProfile(t *testing.T) {
	temp, work := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", temp)
	browser, err := testserver.Launch(func() (*saltimbanque.Browser, error) {
		return saltimbanque.Launch(t.Context(), saltimbanque.WorkDir(work))
	})
	if err != nil {
		t.Skip(err)
	}
	defer browser.Close()
	page, err := browser.NewPage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadDir(temp) // where Chromium itself can have something
	if err != nil {
		t.Fatal(err)
	}
	script, err := steps.Parse([]byte("steps:\n  - goto: about:blank\n"))
	if err != nil {
		t.Fatal(err)
	}
	list := func() (names []string) {
		after, err := os.ReadDir(temp)
		if err != nil || len(after) > len(before) {
			t.Errorf("beside the directory of WorkDir: %v, %v", after, err)
		}
		entries, err := os.ReadDir(work)
		for _, e := range entries {
			names = append(names, e.Name())
			if !strings.HasPrefix(e.Name(), "saltimbanque-profile-") {
				t.Errorf("nobody removes %s", e.Name())
			}
		}
		if err != nil {
			t.Error(err)
		}
		return names
	}
	var most int
	if _, err := steps.Run(t.Context(), page, script, steps.Options{
		Trace: io.Discard, HAR: io.Discard, OnStep: func(steps.StepResult) { most = max(most, len(list())) },
	}); err != nil {
		t.Fatal(err)
	}
	if left := list(); most < 2 || len(left) != 1 {
		t.Errorf("%d directories during the run, and %v after it", most, left)
	}
}

func TestRunRecordsAVideo(t *testing.T) {
	browser, base := launch(t), serve(t)
	script, err := steps.Parse([]byte("base_url: " + base + "\nsteps:\n  - goto: /account.html\n  - fill: {label: Token}\n    value: '{{password}}'\n"))
	if err != nil {
		t.Fatal(err)
	}
	page, err := browser.NewPage(t.Context(), script.ContextOptions()...)
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	var out bytes.Buffer
	options := steps.Options{Video: &out, Resolve: func(string) (string, bool, error) { return password, true, nil }}
	if _, err := steps.Run(t.Context(), page, script, options); !errors.Is(err, saltimbanque.ErrInvalid) || out.Len() > 0 {
		t.Errorf("%v, %d bytes", err, out.Len())
	}
	options.VideoWithSecrets = true
	if _, err := steps.Run(t.Context(), page, script, options); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte("av01")) || !bytes.Contains(out.Bytes(), []byte("mdat")) {
		t.Errorf("no video in %d bytes", out.Len())
	}
}

// A field with a secret must look the same whatever the secret is.
func TestPictureHidesTheSecret(t *testing.T) {
	browser, base := launch(t), serve(t)
	shot := func(list string) []byte {
		result, err := runScript(t, browser, base, "\n  - goto: /account.html\n"+list+"  - screenshot: a\n")
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Screenshots) != 1 {
			t.Fatalf("no picture: %+v", result.Steps)
		}
		return result.Screenshots[0].Bytes
	}
	secret := shot("  - fill: {label: Token}\n    value: '{{password}}'\n  - click: heading\n")
	open := shot("  - fill: {label: Token}\n    value: correct horse\n  - click: heading\n")
	if bytes.Equal(secret, open) {
		t.Error("the picture shows the secret")
	}
	if !covered(t, secret) || covered(t, open) {
		t.Error("the mask is not where it should be")
	}
	// This field changes its label once it has a value, and the page repeats it.
	if !covered(t, shot("  - fill: {label: Code}\n    value: '{{password}}'\n  - expect: {label: Valid code}\n")) {
		t.Error("a field that changed its label is not covered")
	}
}

func TestCopyButton(t *testing.T) {
	browser := launch(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<button onclick="navigator.clipboard.writeText('order 12').then(() => out.textContent = 'Copied', () => out.textContent = 'Copy failed')">Copy</button><p id=out role=status></p><input aria-label=Search>`)
	}))
	defer server.Close()
	for permissions, want := range map[string]string{"": "Copy failed", "permissions: [clipboard-write]\n": "Copied"} {
		script, err := steps.Parse([]byte("base_url: " + server.URL + "\n" + permissions + "steps:\n  - goto: /\n  - click: button \"Copy\"\n  - expect: status\n    text: " + want + "\n" +
			"  - press: ControlOrMeta+V\n    on: textbox \"Search\"\n  - read: textbox \"Search\"\n    save_as: pasted\n"))
		if err != nil {
			t.Fatal(err)
		}
		page, err := browser.NewPage(t.Context(), script.ContextOptions()...)
		if err != nil {
			t.Fatal(err)
		}
		result, err := steps.Run(t.Context(), page, script, steps.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := result.Values["pasted"].Reveal(); want == "Copied" && got != "order 12" {
			t.Errorf("pasted %q", got)
		}
	}
}

// A sign-in page keeps a password field in reserve, which nobody sees or which is empty.
func TestCoverOfPasswordFields(t *testing.T) {
	script, err := steps.Parse([]byte("steps:\n  - screenshot: page\n"))
	if err != nil {
		t.Fatal(err)
	}
	browser := launch(t)
	for field, want := range map[string]bool{
		`<input type=password value=abc>`:                                           true,
		`<input type=password>`:                                                     false,
		`<input type=password placeholder=Password>`:                                false,
		`<input type=password value=abc style="opacity: 0">`:                        false,
		`<div style="opacity: 0"><input type=password value=abc></div>`:             false,
		`<input type=password value=abc style="visibility: hidden">`:                false,
		`<input type=password value=abc style="display: none">`:                     false,
		`<input type=password><input type=password value=abc><input type=password>`: true,
	} {
		page, err := browser.NewPage(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := page.SetContent(t.Context(), field); err != nil {
			t.Fatal(err)
		}
		res, err := steps.Run(t.Context(), page, script, steps.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if covered(t, res.Screenshots[0].Bytes) != want {
			t.Errorf("%s: want a cover: %v", field, want)
		}
		if err := page.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// covered looks for the pink of a mask.
func covered(t *testing.T, png []byte) bool {
	t.Helper()
	picture, _, err := image.Decode(bytes.NewReader(png))
	if err != nil {
		t.Fatal(err)
	}
	for y := picture.Bounds().Min.Y; y < picture.Bounds().Max.Y; y++ {
		for x := picture.Bounds().Min.X; x < picture.Bounds().Max.X; x++ {
			if r, g, b, _ := picture.At(x, y).RGBA(); r>>8 > 200 && g>>8 < 60 && b>>8 > 200 {
				return true
			}
		}
	}
	return false
}

func TestFailuresSayWhy(t *testing.T) {
	browser, base := launch(t), serve(t)
	for _, tt := range []struct {
		name, list string
		kind       error
		text       string
	}{
		{"missing", "\n  - goto: /account.html\n  - click: button \"Pay\"\n    timeout_ms: 400\n", saltimbanque.ErrNotFound, "gave up after 400ms, the timeout_ms of this step"},
		{"ambiguous", "\n  - goto: /account.html\n  - click: button \"Delete\"\n    timeout_ms: 5000\n", saltimbanque.ErrAmbiguous, ""},
		{"wrong text", "\n  - goto: /account.html\n  - expect: heading\n    text: Settings\n    timeout_ms: 300\n", saltimbanque.ErrExpectation, "Account"},
		{"wrong page", "\n  - goto: /account.html\n  - expect: page\n    url: /login\n    timeout_ms: 300\n", saltimbanque.ErrExpectation, "account.html"},
		{"no popup", "\n  - goto: /account.html\n  - click: heading\n    opens: a\n    timeout_ms: 400\n", nil, "gave up after 400ms"},
		{"no dialog", "\n  - goto: /account.html\n  - click: heading\n    dialog: accept\n    timeout_ms: 2000\n", saltimbanque.ErrExpectation, "the click opened no dialog"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result, err := runScript(t, browser, base, tt.list)
			if err == nil {
				t.Fatal("no error")
			}
			t.Log(err)
			if tt.kind != nil && !errors.Is(err, tt.kind) {
				t.Errorf("want %v", tt.kind)
			}
			if !strings.Contains(err.Error(), tt.text) {
				t.Errorf("want %q in the text", tt.text)
			}
			if len(result.Screenshots) != 1 || result.Screenshots[0].Name != "failure" {
				t.Errorf("no picture of the failure: %q", result.Steps[1].Warnings)
			}
		})
	}
}

func TestPageThatShowsASecret(t *testing.T) {
	browser, base := launch(t), serve(t)
	result, err := runScript(t, browser, base, `
  - goto: /greeting.html?key={{password}}
  - press: Control+A
  - screenshot: greeting
  - goto: /missing.html
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Dialogs) != 1 || result.Dialogs[0].Message != "Your key is ***" || result.Dialogs[0].Answer != "dismissed" {
		t.Errorf("dialogs: %+v", result.Dialogs)
	}
	if !covered(t, result.Screenshots[0].Bytes) {
		t.Error("the text with the secret is not covered")
	}
	if got := result.Steps[0].Target; got != "/greeting.html?key=***" {
		t.Errorf("target: %s", got)
	}
	if got := result.Steps[3].Warnings; len(got) != 1 || got[0] != "the server answered with status 404" {
		t.Errorf("warnings: %q", got)
	}
}

func TestContextOptions(t *testing.T) {
	script, err := steps.Parse([]byte("device: Pixel 7\nviewport: 400x700\nlocale: fr-CA\ntimezone: Asia/Tokyo\ncolor_scheme: dark\n" +
		"geolocation: {latitude: 48.85, longitude: 2.35}\npermissions: [notifications]\nsteps:\n  - goto: https://shop.example\n"))
	if err != nil {
		t.Fatal(err)
	}
	page, err := launch(t).NewPage(t.Context(), script.ContextOptions()...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Goto(t.Context(), serve(t)+"/wiki.html"); err != nil {
		t.Fatal(err)
	}
	if err := page.SetContent(t.Context(), `<meta name="viewport" content="width=device-width">`); err != nil {
		t.Fatal(err)
	}
	var got string
	err = page.Evaluate(t.Context(), `new Promise((f, r) => navigator.geolocation.getCurrentPosition(f, r)).then(async position =>
		[position.coords.latitude, position.coords.longitude, (await navigator.permissions.query({ name: 'notifications' })).state, innerWidth, innerHeight, screen.width, devicePixelRatio, navigator.userAgent.includes('Pixel 7'), navigator.language,
		Intl.DateTimeFormat().resolvedOptions().timeZone, matchMedia('(prefers-color-scheme: dark)').matches].join(' '))`, &got)
	if want := "48.85 2.35 granted 400 700 412 2.625 true fr-CA Asia/Tokyo true"; err != nil || got != want {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
}
