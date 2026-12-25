package steps_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/png"
	"net/http"
	"net/http/httptest"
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
	browser, err := saltimbanque.Launch(t.Context())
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
		{"no dialog", "\n  - goto: /account.html\n  - click: heading\n    dialog: accept\n    timeout_ms: 400\n", saltimbanque.ErrExpectation, "the click opened no dialog"},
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
