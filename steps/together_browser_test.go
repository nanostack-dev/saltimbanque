package steps_test

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/steps"
)

const orderPage = `<!doctype html><meta name=viewport content="width=device-width">
<div id=banner hidden style="position: fixed; inset: 0; background: white">Cookies <button onclick="banner.hidden = true">Reject all</button></div>
<ul><li draggable=true ondragstart="event.dataTransfer.setData('text/plain', 'tea')">Tea</li></ul>
<div role=region aria-label=Cart style="height: 80px" ondragover="event.preventDefault()" ondrop="save('/api/cart', 'In the cart')">Cart</div>
<button onclick="if (confirm('Pay now?')) save('/api/pay', 'Paid')">Pay</button><p role=status></p>
<script>
	const say = text => document.querySelector('[role=status]').textContent = text;
	const save = async (at, text) => { const r = await fetch(at, { method: 'POST' }); say(text + ' ' + r.status + ' at ' + new Date().toISOString().slice(11, 16)); };
	setTimeout(() => banner.hidden = false, 60000);
</script>`

// A login, a phone, the clock, a mock and an overlay hold for each step, also for one that
// opens a dialog and waits for an answer, while a trace, a video and a HAR file are recorded.
func TestFeaturesTogether(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, password, _ := r.BasicAuth(); password != "swordfish" {
			w.Header().Set("WWW-Authenticate", "Basic")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, orderPage)
	}))
	t.Cleanup(server.Close)
	script, err := steps.Parse([]byte("base_url: " + server.URL + `
device: Pixel 7
timezone: UTC
clock: 2026-12-24T09:00:00Z
http_credentials: {username: ada, password: "{{password}}"}
overlays:
  - when: {text: Cookies, exact: false}
    click: button "Reject all"
mocks:
  - {url: "**/api/pay", method: POST, status: 201}
steps:
  - goto: /
  - drag: {text: Tea}
    to: region "Cart"
    responds: {url: "**/api/cart", method: POST, status: 200}
  - expect: status
    contains: In the cart 200 at 09:00
  - clock: {pause_at: "2026-12-24T09:30:00Z"}
  - click: button "Pay"
    dialog: accept
    responds: {url: "**/api/pay", status: 201}
  - expect: status
    text: Paid 201 at 09:30
  - expect: button "Pay"
    aria: '- button "Pay"'
`))
	if err != nil {
		t.Fatal(err)
	}
	page, err := launch(t).NewPage(t.Context(), script.ContextOptions()...)
	if err != nil {
		t.Fatal(err)
	}
	var recording, video, requests bytes.Buffer
	res, err := steps.Run(t.Context(), page, script, steps.Options{
		Resolve: func(string) (string, bool, error) { return "swordfish", true, nil },
		HAR:     &requests, Trace: &recording, Video: &video, VideoWithSecrets: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range res.Steps {
		if len(s.Warnings) > 0 {
			t.Errorf("%s: %q", s.Target, s.Warnings)
		}
	}
	if !bytes.Contains(video.Bytes()[:min(64, video.Len())], []byte("ftyp")) {
		t.Errorf("%d bytes are no video", video.Len())
	}
	archive, err := zip.NewReader(bytes.NewReader(recording.Bytes()), int64(recording.Len()))
	if err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{"the HAR file": requests.String()}
	for _, f := range archive.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		texts[f.Name] = string(text)
	}
	for name, text := range texts {
		if strings.Contains(text, "swordfish") || strings.Contains(text, "YWRhOnN3b3JkZmlzaA==") {
			t.Errorf("%s holds the password", name)
		}
	}
	for _, want := range []string{`"title":"drag `, `"title":"click button`, "Paid 201 at"} {
		if !strings.Contains(texts["trace.trace"], want) {
			t.Errorf("the trace has no %s", want)
		}
	}
	if !strings.Contains(texts["the HAR file"], "/api/cart") {
		t.Error("the HAR file has no request of the drag")
	}
}
