package steps_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
	"github.com/nanostack-dev/saltimbanque/steps"
)

// played is what a player says of a video, see play.js.
type played struct {
	Width, Height int
	Seconds       float64
	Colors        []string // in the middle, without repeats
	End           string
}

func watch(t *testing.T, b *saltimbanque.Browser, video []byte) (got played) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "run.mp4")
	js, err := testserver.Asset("play.js")
	if err == nil {
		err = os.WriteFile(path, video, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	page, err := b.NewPage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	if err := page.SetContent(t.Context(), "<input type=file>"); err != nil {
		t.Fatal(err)
	}
	input := page.Locator("input")
	if err := input.SetInputFiles(t.Context(), saltimbanque.File{Path: path}); err != nil {
		t.Fatal(err)
	}
	if err := input.Evaluate(t.Context(), string(js), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// The outline of the button goes through the middle of the picture.
const payPage = `<!doctype html><title>Pay</title><body style="margin:0;background:white">
<button style="position:absolute;left:203px;top:50px;width:150px;height:200px;border:0;background:white">Pay</button>
<div style="position:absolute;left:0;top:0;width:190px"><p role=status>Open</p><label>Name<input></label></div>
<script>document.querySelector('button').onclick = () => {
	document.querySelector('p').textContent = 'Paid';
	document.body.style.background = document.querySelector('button').style.background = 'lime';
}</script>`

func filmed(t *testing.T, b *saltimbanque.Browser, setting, last string, options steps.Options) (*steps.Result, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, payPage) }))
	defer server.Close()
	// 300 ms are less than an action is shown for.
	script, err := steps.Parse([]byte("base_url: " + server.URL + "\nviewport: 400x300\n" + setting + `
steps:
  - goto: /
  - click: button "Pay"
    timeout_ms: 300
  - expect: status
    text: Paid
  - fill: {label: Name}
    value: Ada
    timeout_ms: 300
  - screenshot: paid
` + last))
	if err != nil {
		t.Fatal(err)
	}
	page, err := b.NewPage(t.Context(), script.ContextOptions()...)
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	return steps.Run(t.Context(), page, script, options)
}

// The actions are in the video, and the steps do and prove the same with it.
func TestVideoThatShowsTheActions(t *testing.T) {
	b := launch(t)
	plain, err := filmed(t, b, "", "", steps.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res, err := filmed(t, b, "video: {show_actions: true}", "", steps.Options{Video: &out, VideoMayFail: true})
	if err != nil || res.Video == nil || res.Video.Err != nil || res.Video.Bytes != int64(out.Len()) || res.Video.Width != 400 || res.Video.Height != 300 {
		t.Fatalf("%v, %+v", err, res.Video)
	}
	if !bytes.Equal(res.Screenshots[0].Bytes, plain.Screenshots[0].Bytes) {
		t.Error("the picture of a step shows something of the video")
	}
	got := watch(t, b, out.Bytes())
	hasOutline := slices.ContainsFunc(got.Colors, func(c string) bool { return strings.HasPrefix(c, "21") }) // orange, or beside white
	if !hasOutline || got.End != "020" && got.End != "green" || got.Seconds < 1 {
		t.Errorf("the video shows %+v", got)
	}
	if took := res.Steps[1].DurationMS; took < 500 {
		t.Errorf("the click was shown for %d ms", took)
	}
}

func TestVideoOfAFailure(t *testing.T) {
	b := launch(t)
	var out bytes.Buffer
	res, err := filmed(t, b, "video: true", "  - click: button \"Print\"\n    timeout_ms: 300\n", steps.Options{Video: &out, VideoMayFail: true, ScreenshotOnFailure: true})
	if err == nil || res.Status != steps.Failed || res.Video == nil || res.Video.Err != nil {
		t.Fatalf("%v, %+v", err, res.Video)
	}
	if got := watch(t, b, out.Bytes()); got.End != "020" && got.End != "green" {
		t.Errorf("the video ends with %+v", got)
	}
}

func TestVideoAsAGIF(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip(err)
	}
	var out bytes.Buffer
	res, err := filmed(t, launch(t), "video: {format: gif, size: 200x200, quality: low}", "", steps.Options{Video: &out})
	if err != nil || !bytes.HasPrefix(out.Bytes(), []byte("GIF89a\xc8\x00\x96\x00")) { // 200 by 150
		t.Fatalf("%v, %.20q", err, out.String())
	}
	if v := res.Video; v.ContentType != "image/gif" || v.Width != 200 || v.Height != 150 || v.Bytes != int64(out.Len()) {
		t.Errorf("%+v", v)
	}
}

func TestVideoOfLowQualityPlays(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip(err)
	}
	b := launch(t)
	var out bytes.Buffer
	res, err := filmed(t, b, "video: {quality: low, size: 200x200, fps: 10}", "", steps.Options{Video: &out})
	if err != nil {
		t.Fatal(err)
	}
	if got := watch(t, b, out.Bytes()); got.Width != 200 || got.Height != 150 || got.End != "green" {
		t.Errorf("%+v, %+v", got, res.Video)
	}
}

// The recording stops at the limit, and the steps go on.
func TestVideoOverTheLimit(t *testing.T) {
	var out bytes.Buffer
	res, err := filmed(t, launch(t), "video: true", "", steps.Options{Video: &out, VideoMayFail: true, MaxVideoBytes: 100})
	if err != nil || res.Status != steps.Passed || res.Video.Err == nil || !strings.Contains(res.Video.Error, "too large") || out.Len() > 0 {
		t.Errorf("%v, %+v, %d bytes", err, res.Video, out.Len())
	}
	if res, err = filmed(t, launch(t), "video: true", "", steps.Options{Video: io.Discard, MaxVideoBytes: 100}); err == nil || res.Status != steps.Failed {
		t.Errorf("%v, %s", err, res.Status)
	}
}

func TestDurationWithoutTheVideo(t *testing.T) {
	began := time.Now()
	res, err := filmed(t, launch(t), "video: true", "", steps.Options{Video: slow{}})
	if err != nil || time.Since(began) < time.Second || res.DurationMS > time.Since(began).Milliseconds()-1000 {
		t.Errorf("%v, %d ms", err, res.DurationMS)
	}
}

type slow struct{}

func (slow) Write(p []byte) (int, error) { time.Sleep(time.Second); return len(p), nil }

// A banner is closed by no step, and in the time of a step.
func TestVideoThatShowsTheActionsBesideABanner(t *testing.T) {
	b := launch(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, payPage+`<dialog open style="position:fixed;inset:0;width:100%;height:100%"><button onclick="this.parentNode.remove()">Got it</button></dialog>`)
	}))
	defer server.Close()
	script, err := steps.Parse([]byte("base_url: " + server.URL + `
video: {show_actions: true}
overlays:
  - when: button "Got it"
    click: button "Got it"
steps:
  - goto: /
  - click: button "Pay"
    timeout_ms: 450
`))
	if err != nil {
		t.Fatal(err)
	}
	page, err := b.NewPage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	if _, err := steps.Run(t.Context(), page, script, steps.Options{Video: io.Discard}); err != nil {
		t.Error(err)
	}
}

// What a step waits for counts, and it has all of its time for that.
func TestLimitsOfStepsThatAreShown(t *testing.T) {
	b := launch(t)
	const page = `<!doctype html><title>Late</title><div role=textbox aria-label=Notes contenteditable></div>
<div role=checkbox aria-checked=false aria-label=Gift>Gift</div>
<script>
const editor = document.querySelector('[role=textbox]'), box = document.querySelector('[role=checkbox]');
editor.addEventListener('beforeinput', e => { e.preventDefault(); setTimeout(() => editor.textContent = e.data, 500); });
box.onclick = () => setTimeout(() => box.setAttribute('aria-checked', 'true'), 500);
</script>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, page) }))
	defer server.Close()
	for name, c := range map[string]struct{ step, want string }{
		"an editor that is slow":   {"fill: {label: Notes}\n    value: Tea\n    timeout_ms: 900", ""},
		"a checkbox that is slow":  {"check: {label: Gift}\n    timeout_ms: 900", ""},
		"a field that never comes": {"fill: {label: Name}\n    value: Ada\n    timeout_ms: 300", "gave up after 300ms, the timeout_ms of this step"},
	} {
		for _, shows := range []string{"false", "true"} {
			script, err := steps.Parse([]byte("base_url: " + server.URL + "\nvideo: {show_actions: " + shows + "}\nsteps:\n  - goto: /\n  - " + c.step + "\n"))
			if err != nil {
				t.Fatal(err)
			}
			page, err := b.NewPage(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			_, err = steps.Run(ctx, page, script, steps.Options{Video: io.Discard})
			cancel()
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("%s, show_actions %s: %v", name, shows, err)
			}
			if err := page.Close(); err != nil {
				t.Error(err)
			}
		}
	}
}
