package steps_test

import (
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/steps"
)

func TestOverlays(t *testing.T) {
	browser := launch(t)
	const banner = `<div id=banner role=dialog aria-label=Cookies style="position: fixed; inset: 0; background: white" hidden>
		<button onclick="banner.remove(); parent.postMessage('close', '*')">Reject all</button><button>More</button></div>`
	const page = `<button onclick="this.textContent = 'Started'">Start</button><a href=/next target=_blank>Next</a>`
	const soon = `<script>setTimeout(() => { banner.hidden = false; }, 100)</script>`
	base := servePages(t, map[string]string{
		"/":      page + banner + soon,
		"/next":  page + banner + soon,
		"/frame": banner + `<script>banner.hidden = false</script>`,
		"/framed": page + `<iframe title=Consent src=/frame style="position: fixed; inset: 0; width: 100%; height: 100%; background: white"></iframe>
			<script>onmessage = () => document.querySelector('iframe').remove()</script>`,
	})
	play := func(overlay, list string) (*steps.Result, error) {
		return runScript(t, browser, base, list+"overlays:\n"+overlay)
	}
	const reject = "  - when: dialog \"Cookies\"\n    click: button \"Reject all\"\n"
	for name, tt := range map[string][2]string{
		"a click":   {reject, "  - goto: /\n  - expect: dialog \"Cookies\"\n    state: hidden\n  - click: button \"Start\"\n  - expect: button \"Started\"\n"},
		"a popup":   {reject, "  - goto: /\n  - click: link \"Next\"\n    opens: next\n  - click: button \"Start\"\n    page: next\n"},
		"an iframe": {"  - when: button \"Reject all\"\n    click: button \"Reject all\"\n    frame: {title: Consent}\n", "  - goto: /framed\n  - click: button \"Start\"\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := play(tt[0], "\n"+tt[1]); err != nil {
				t.Fatal(err)
			}
		})
	}
	for name, tt := range map[string][2]string{
		"the wrong button": {"  - when: dialog \"Cookies\"\n    click: button \"More\"\n", "is still visible after it was closed"},
		"no such button":   {"  - when: dialog \"Cookies\"\n    click: button \"None\"\n", "closing the overlay"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := play(tt[0], "\n  - goto: /framed\n  - goto: /\n  - expect: page\n    url: /\n  - hover: button \"Reject all\"\n    timeout_ms: 1500\n")
			if err == nil || !strings.Contains(err.Error(), tt[1]) {
				t.Errorf("got %v", err)
			}
		})
	}
}
