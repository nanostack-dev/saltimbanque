package steps_test

import (
	"strings"
	"testing"
)

func TestUpload(t *testing.T) {
	browser := launch(t)
	base := servePages(t, map[string]string{"/": `
		<label>Field <input type=file></label>
		<label id=label>Label <input type=file hidden></label>
		<button onclick="const i = document.createElement('input'); i.type = 'file'; i.onchange = () => document.querySelector('output').textContent = i.files[0].name; i.click()">Add a photo</button>
		<output></output>
		<button>Nothing</button>
		<script>onchange = e => document.querySelector('output').textContent = e.target.parentNode.innerText.trim() + ': ' + e.target.files[0].name</script>`})
	_, err := runScript(t, browser, base, `
  - goto: /
  - upload: {label: Field}
    files: [logo]
  - expect: status
    text: "Field: logo.txt"
  - upload: {css: "#label"}
    files: [logo]
  - expect: status
    text: "Label: logo.txt"
  - upload: button "Add a photo"
    files: [logo]
  - expect: status
    text: logo.txt
`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = runScript(t, browser, base, `
  - goto: /
  - upload: button "Nothing"
    files: [logo]
    timeout_ms: 700
`)
	if err == nil || !strings.Contains(err.Error(), "did not start a file chooser") {
		t.Error(err)
	}
}
