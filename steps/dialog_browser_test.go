package steps_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/steps"
)

// A page with a text that is not saved asks whether to leave it.
func TestLeaveThisPage(t *testing.T) {
	browser, base := launch(t), serve(t)
	const start = "\n  - goto: /draft.html\n  - fill: textbox \"Text\"\n    value: a\n"
	stays := "  - expect: textbox \"Text\"\n    value: a\n  - expect: page\n    url: /draft.html\n"
	leaves := "  - expect: page\n    url: /history.html\n"
	for _, tt := range []struct{ name, step, end, dialogs string }{
		{"click, stay", "  - click: link \"History\"\n    dialog: dismiss\n", stays, ""},
		{"press, stay", "  - press: Enter\n    on: link \"History\"\n    dialog: dismiss\n", stays, ""},
		{"goto, stay", "  - goto: /history.html\n    dialog: dismiss\n", stays, ""},
		{"load again, stay", "  - goto: /draft.html\n    dialog: dismiss\n", stays, ""},
		{"twice", "  - goto: /history.html\n    dialog: dismiss\n  - click: link \"History\"\n    dialog: dismiss\n", stays, ""},
		{"stay, then leave", "  - goto: /history.html\n    dialog: dismiss\n  - goto: /history.html\n", leaves, "beforeunload accepted"},
		{"click, leave", "  - click: link \"History\"\n    dialog: accept\n", leaves, ""},
		{"goto, leave", "  - goto: /history.html\n    dialog: accept\n", leaves, ""},
		{"nothing said", "  - click: link \"History\"\n", leaves, "beforeunload accepted"},
		{"another dialog first", "  - click: button \"Discard\"\n    dialog: accept\n", leaves, ""},
		{"no to both", "  - click: button \"Discard\"\n    dialog: dismiss\n", stays, "beforeunload dismissed"},
		{"a key", "  - press: Escape\n    dialog: accept\n  - expect: status\n    text: closed\n", stays, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result, err := runScript(t, browser, base, start+tt.step+tt.end)
			if err != nil {
				t.Fatal(err)
			}
			var seen []string
			for _, d := range result.Dialogs {
				seen = append(seen, d.Type+" "+d.Answer)
			}
			if got := strings.Join(seen, ", "); got != tt.dialogs {
				t.Errorf("dialogs that no step declares: %q, want %q", got, tt.dialogs)
			}
			if warned := result.Steps[2].Warnings; tt.name == "nothing said" && (len(warned) != 1 || !strings.HasSuffix(warned[0], "; to answer it, add dialog to the click")) {
				t.Errorf("warnings %q", warned)
			}
		})
	}
	// Nobody typed, so the page does not ask.
	for verb, step := range map[string]string{"goto": "goto: /history.html", "press": "press: Tab", "click": "click: heading"} {
		result, err := runScript(t, browser, base, fmt.Sprintf("\n  - goto: /draft.html\n  - %s\n    dialog: dismiss\n    timeout_ms: 700\n", step))
		if !errors.Is(err, saltimbanque.ErrExpectation) || !strings.Contains(err.Error(), "the "+verb+" opened no dialog") || result.Steps[1].Status != steps.Failed {
			t.Errorf("%s: %v", step, err)
		}
	}
}
