package steps_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
	"github.com/nanostack-dev/saltimbanque/steps"
)

var teaPages = map[string]string{
	"/":      `<h1>All teas</h1><a href="/green">Green tea</a><a href="/gone">Old tea</a>`,
	"/green": `<h1>Green tea</h1><a href="/">All teas</a>`,
	"/gone":  `<h1>Gone</h1><a href="/">All teas</a>`,
	// An app that draws its pages by itself.
	"/app": `<h1></h1><button onclick="history.pushState(0, '', '/app/two'); draw()">Next</button><button onclick="history.pushState(0, '', location.href); held = true">Menu</button>
		<script>
			let held = false;
			const draw = () => document.querySelector('h1').textContent = held ? 'Menu closed' : location.pathname;
			addEventListener('popstate', () => setTimeout(() => { draw(); held = false }, 50));
			draw();
		</script>`,
	"/form":  `<h1>Form</h1><textarea aria-label=Text></textarea><script>onbeforeunload = e => { if (document.querySelector('textarea').value) e.preventDefault(); }</script>`,
	"/outer": `<h1>Outer</h1><iframe title=Help src="/"></iframe>`,
}

func serveTeas(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "max-age=60")
		if r.URL.Path == "/gone" {
			w.WriteHeader(http.StatusGone)
		}
		_, _ = io.WriteString(w, "<!doctype html>"+teaPages[r.URL.Path])
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestGoBackAndForward(t *testing.T) {
	headless := launch(t)
	browsers := map[string]*saltimbanque.Browser{"": headless}
	// Only the full browser has a back-forward cache.
	if program, err := testserver.Launch(func() (*saltimbanque.Browser, error) {
		return saltimbanque.Launch(t.Context(), saltimbanque.WithChromium(saltimbanque.ChromiumOptions{Channel: "chromium", DropArgs: []string{"--disable-back-forward-cache"}}))
	}); err == nil {
		t.Cleanup(func() { _ = program.Close() })
		browsers[" with a cache"] = program
	}
	base := serveTeas(t)
	const teas = "\n  - goto: /\n  - click: link \"Green tea\"\n"
	heading := func(text string) string { return "  - expect: heading\n    text: " + text + "\n" }
	at := func(path string) string { return "  - expect: page\n    url: " + path + "\n" }
	for name, list := range map[string]string{
		"documents":        teas + "  - go: back\n" + at("/") + heading("All teas") + "  - go: forward\n" + at("/green") + heading("Green tea"),
		"act after it":     teas + "  - go: back\n  - click: link \"Green tea\"\n" + heading("Green tea") + "  - go: back\n  - click: link \"Green tea\"\n" + at("/green"),
		"one document":     "\n  - goto: /app\n  - click: button \"Next\"\n" + heading("/app/two") + "  - go: back\n" + at("/app") + heading("/app") + "  - go: forward\n" + heading("/app/two"),
		"the same address": "\n  - goto: /app\n  - click: button \"Menu\"\n  - go: back\n" + at("/app") + heading("Menu closed"),
		"an iframe":        "\n  - goto: /outer\n  - click: link \"Green tea\"\n    frame: {title: Help}\n  - expect: heading \"Green tea\"\n    frame: {title: Help}\n  - go: back\n  - expect: heading \"All teas\"\n    frame: {title: Help}\n" + at("/outer"),
		"stay":             "\n  - goto: /\n  - goto: /form\n  - fill: textbox\n    value: a\n  - go: back\n    dialog: dismiss\n" + at("/form") + "  - go: back\n    dialog: accept\n" + at("/"),
		"a page by name":   "\n  - goto: /\n  - click: link \"Green tea\"\n    modifiers: [ControlOrMeta]\n    opens: other\n  - click: link \"All teas\"\n    page: other\n  - go: back\n    page: other\n  - expect: page\n    url: /green\n    page: other\n" + at("/"),
	} {
		for kind, browser := range browsers {
			t.Run(name+kind, func(t *testing.T) {
				res, err := runScript(t, browser, base, list)
				if err != nil {
					t.Fatal(err)
				}
				for _, s := range res.Steps {
					if len(s.Warnings) > 0 {
						t.Errorf("step %d: %q", s.Index+1, s.Warnings)
					}
				}
			})
		}
	}
	for name, tt := range map[string]struct{ list, want string }{
		"nothing before": {"\n  - goto: /\n  - go: back\n", "step 2 (go back): there is nothing to go back to: this is the first page of the history"},
		"no page at all": {"\n  - go: back\n", "step 1 (go back): there is nothing to go back to"},
		"nothing after":  {teas + "  - go: forward\n", "step 3 (go forward): there is nothing to go forward to: this is the last page of the history"},
		"back once more": {teas + "  - go: back\n  - go: back\n", "step 4 (go back): there is nothing to go back to"},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := runScript(t, headless, base, tt.list)
			if !errors.Is(err, saltimbanque.ErrNavigation) || !strings.HasPrefix(err.Error(), tt.want) || res.Status != steps.Failed {
				t.Errorf("got %v\nwant %s", err, tt.want)
			}
		})
	}
	t.Run("a status", func(t *testing.T) {
		res, err := runScript(t, headless, base, "\n  - goto: /\n  - click: link \"Old tea\"\n  - click: link \"All teas\"\n  - go: back\n    responds: {url: /gone}\n"+heading("Gone"))
		if err != nil || strings.Join(res.Steps[3].Warnings, "") != "the server answered with status 410" {
			t.Errorf("%v, %+v", err, res)
		}
	})
}
