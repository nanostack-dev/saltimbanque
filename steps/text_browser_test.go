package steps_test

import (
	"fmt"
	"testing"
)

// A text without an element of its own has the style of the slot that shows it.
func TestTextInASlot(t *testing.T) {
	base := servePages(t, map[string]string{"/": `<main><x-tab>shop</x-tab> <x-tab>paid</x-tab></main><script>
		const [shown, hidden] = document.querySelectorAll('x-tab');
		shown.attachShadow({ mode: 'open' }).innerHTML = '<b style="text-transform:uppercase"><slot></slot></b>';
		hidden.attachShadow({ mode: 'open' }).innerHTML = '<b style="visibility:hidden"><slot></slot></b>';
	</script>`})
	if _, err := play(t, launch(t), base, "", "  - goto: /\n  - expect: main\n    text: SHOP\n    timeout_ms: 500\n"); err != nil {
		t.Error(err)
	}
}

// The text of an element must not depend on a web component somewhere in it, so each case
// runs with one and without.
func TestTextIsWhatAPersonSees(t *testing.T) {
	browser := launch(t)
	const hide = "style='visibility:hidden'"
	for name, tt := range map[string]struct{ html, want string }{
		"closed details":     {`<main>Shop<details><summary>Errors</summary><p>Payment done</p>Paid</details></main>`, "Shop Errors"},
		"open details":       {`<main><details open><summary>Errors</summary><p>Payment done</p></details></main>`, "Errors Payment done"},
		"skipped content":    {`<main>Shop<div style="content-visibility:hidden">a<p>b</p></div><p hidden=until-found>c</p></main>`, "Shop"},
		"below the screen":   {`<main>Shop<p style="margin:4000px 0 0;content-visibility:auto">Imprint</p></main>`, "Shop Imprint"},
		"for old browsers":   {`<main>Shop<noscript>a</noscript><video>b<p>c</p></video><iframe>d</iframe><canvas>e</canvas><progress>f</progress></main>`, "Shop"},
		"hidden parts":       {`<main>Shop<i hidden>a</i><i ` + hide + `>b</i><input type=submit value=c ` + hide + `></main>`, "Shop"},
		"dots":               {`<main>Card <i style="-webkit-text-security:disc">4242</i></main>`, "Card"},
		"button":             {`<main><input type=button value="Pay $5"> now</main>`, "Pay $5 now"},
		"field":              {`<main>Name <input value=Ada><textarea>Lovelace</textarea></main>`, "Name"},
		"list":               {`<main>42 <select><option>Open<option selected label="Is paid">Paid</select></main>`, "42 Is paid"},
		"nothing chosen yet": {`<main><select><option disabled selected hidden>Choose</option><option>Paid</select></main>`, "Choose"},
		"long list":          {`<main><select size=3><option>Open<option selected>Paid<option hidden>Lost</select></main>`, "Open Paid"},
		"list itself":        {`<select id=main><option>Open<option selected>Paid</select>`, "Paid"},
		"entry itself":       {`<select><option>Open<option id=main>Paid</select>`, "Paid"},
		"drawing":            {`<svg id=main><title>a</title><text style="display:none">b</text><text>Total</text><text>5</text></svg>`, "Total 5"},
		"capitals":           {`<main style="text-transform:capitalize"><mark>ja</mark>ne o'neil-smith</main>`, "Jane O'neil-Smith"},
		"capitals in Greek":  {`<main lang=el style="text-transform:uppercase">Αθήνα</main>`, "ΑΘΗΝΑ"},
		"first letter":       {`<main><style>p::first-letter, span::first-letter { text-transform: uppercase }</style><p>"ada</p><p style="display:flex">bob</p><span>cy</span></main>`, `"Ada bob cy`},
		"not in capitals":    {`<main style="text-transform:uppercase"><span style="text-transform:none">ada</span></main>`, "ada"},
		"buttons":            {`<main><button> <p>Save</p></button><button><p>Cancel</p></button><button>New</button> <button> Old </button></main>`, "Save Cancel New Old"},
		"list of several":    {`<main><select multiple size=1><option>Open<option selected>Paid</select></main>`, "Paid"},
		"form":               {`<main><form style="text-transform:uppercase">Shop<input name=childNodes><input name=nodeType><input name=matches><input name=shadowRoot></form></main>`, "SHOP"},
		"no box":             {`<main style="display:contents">Shop <i hidden>a</i></main>`, "Shop"},
		"blocks":             {`<main><ul><li>a<li>b</ul>c<br>d<b style="display:inline-block"> e </b>f<ruby>g<rt>h</ruby></main>`, "a b c defgh"},

		"itself invisible":     {`<div ` + hide + `><main>two <b>items</b></main></div>`, "two items"},
		"itself not there":     {`<main hidden>two <b>items</b><p>left</p><i hidden>a</i></main>`, "two items left"},
		"itself in details":    {`<details><main>two items</main></details>`, "two items"},
		"itself skipped":       {`<main hidden=until-found>two items</main>`, "two items"},
		"hidden twice":         {`<main hidden>two<i ` + hide + `>a</i><details><summary>items</summary>b</details><noscript>c</noscript><i style="-webkit-text-security:disc">d</i></main>`, "two items"},
		"itself data":          {`<script id=main type=application/json>{"items": 2}</script>`, `{"items": 2}`},
		"no box and not there": {`<div hidden><main style="display:contents">two items</main></div>`, "two items"},
	} {
		t.Run(name, func(t *testing.T) {
			base := servePages(t, map[string]string{"/": tt.html, "/component": tt.html + `<script>
				const badge = document.createElement('x-badge');
				badge.attachShadow({ mode: 'open' }).innerHTML = '<slot></slot>';
				if (!document.querySelector('select#main, option#main, svg, script#main')) document.querySelector('main').append(badge);
			</script>`})
			for _, path := range []string{"/", "/component"} {
				list := fmt.Sprintf("  - goto: %s\n  - read: {css: 'main, #main'}\n    save_as: x\n  - expect: {css: 'main, #main'}\n    text: '{{steps.x}}'\n    timeout_ms: 500\n", path)
				result, err := play(t, browser, base, "", list)
				if err != nil {
					t.Fatal(err)
				}
				if got := result.Values["x"].Reveal(); got != tt.want {
					t.Errorf("%s: read %q, want %q", path, got, tt.want)
				}
			}
		})
	}
}
