package steps

import (
	"testing"

	"github.com/nanostack-dev/saltimbanque"
)

func TestTargetsBecomeLocators(t *testing.T) {
	for source, want := range map[string]string{
		`button "Save"`:                                  `getByRole("button", Name("Save"), Exact())`,
		`status`:                                         `getByRole("status")`,
		`{role: link, name: a, exact: false}`:            `getByRole("link", Name("a"))`,
		`{role: link, name: {matches: "^a/b"}}`:          `getByRole("link", Name(RE("^a/b")))`,
		`{label: Mail}`:                                  `getByLabel("Mail", Exact())`,
		`{placeholder: Mail, exact: false}`:              `getByPlaceholder("Mail")`,
		`{text: Hi, nth: -1}`:                            `getByText("Hi", Exact()).last()`,
		`{alt: Logo, nth: 0}`:                            `getByAltText("Logo", Exact()).first()`,
		`{title: Tip, nth: 2}`:                           `getByTitle("Tip", Exact()).nth(2)`,
		`{testid: total}`:                                `getByTestID("total")`,
		`{css: "a > b"}`:                                 `locator("css=a > b")`,
		`{role: row, has_text: Ada}`:                     `getByRole("row").filter(HasText("Ada"))`,
		"button \"Edit\"\n    within: row \"Ada\"":       `getByRole("row", Name("Ada"), Exact()).getByRole("button", Name("Edit"), Exact())`,
		"button\n    frame: [{title: a}, {css: iframe}]": `getByTitle("a", Exact()).contentFrame().frameLocator("css=iframe").getByRole("button")`,
	} {
		script := mustParse(t, "steps:\n  - click: "+source+"\n")
		found := enginePage{&saltimbanque.Page{}}.find(pathTo(&script.Steps[0])).(engineElement)
		if got := found.l.String(); got != want {
			t.Errorf("%s\n got %s\nwant %s", source, got, want)
		}
	}
}
