package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
	"github.com/nanostack-dev/saltimbanque/steps"
)

type outcome struct {
	code     int
	out, err string
}

func command(t *testing.T, env map[string]string, stdin string, args ...string) outcome {
	t.Helper()
	var out, errs bytes.Buffer
	a := &app{
		in: strings.NewReader(stdin), out: &out, err: &errs,
		getenv: func(name string) (string, bool) { v, ok := env[name]; return v, ok },
	}
	code := a.run(t.Context(), args)
	return outcome{code, out.String(), errs.String()}
}

func write(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "steps.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const tiny = "steps:\n  - goto: \"{{url}}\"\n"

func TestMisuse(t *testing.T) {
	file := write(t, tiny)
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "saltimbanque run FILE"},
		{[]string{"fly"}, `unknown command "fly"`},
		{[]string{"run"}, "one step file"},
		{[]string{"run", file, file}, "one step file"},
		{[]string{"run", file, "--fast"}, "-fast"},
		{[]string{"run", file, "--input", "url"}, "NAME=VALUE"},
		{[]string{"run", file, "--input", "url=1", "--input", "url=2"}, "two values"},
		{[]string{"run", file, "--secret-env", "url"}, "variable url is not set"},
		{[]string{"run", file, "--input", "url=1", "--input", "ulr=2"}, "does not use ulr"},
		{[]string{"run", file + ".gone"}, "no such file"},
		{[]string{"check"}, "needs a step file"},
		{[]string{"install", "now"}, "no arguments"},
	} {
		got := command(t, nil, "", c.args...)
		if got.code != exitCannot || !strings.Contains(got.err, c.want) || got.out != "" {
			t.Errorf("%q: %+v, want %q", c.args, got, c.want)
		}
	}
	if got := command(t, nil, "", "run", "--help"); got.code != exitPassed || got.out != usage {
		t.Errorf("help: %+v", got)
	}
	if got := command(t, nil, "", "version"); got.code != exitPassed || !strings.Contains(got.out, "Chromium 161.") {
		t.Errorf("version: %+v", got)
	}
}

func TestCheck(t *testing.T) {
	good, bad := write(t, tiny), write(t, "steps:\n  - tap: button\n  - click: Sign in\n")
	if got := command(t, nil, "", "check", good); got.code != exitPassed || got.out != good+": ok, 1 step\n" {
		t.Errorf("%+v", got)
	}
	got := command(t, nil, "", "check", good, bad)
	if got.code != exitFailed || !strings.Contains(got.err, bad+":2:5: ") || !strings.Contains(got.err, bad+":3:") {
		t.Errorf("%+v", got)
	}
	trap := write(t, "steps:\n  - goto: https://shop.example\n  - expect: {text: Not found}\n    count: 0\n")
	if got := command(t, nil, "", "check", trap); got.code != exitPassed || got.out != trap+": ok, 2 steps\n" || !strings.HasPrefix(got.err, trap+":4:12: warning: this also passes") {
		t.Errorf("%+v", got)
	}
	if got := command(t, nil, tiny, "check", "-"); got.code != exitPassed {
		t.Errorf("%+v", got)
	}
	if got := command(t, nil, "", "run", bad, "--json"); got.code != exitCannot || !json.Valid([]byte(got.out)) || !strings.Contains(got.out, `"line": 2`) {
		t.Errorf("%+v", got)
	}
}

const shop = `<!doctype html><title>Shop</title>
<label>Password <input id=p type=password></label>
<button onclick="out.textContent = p.value.length + ' characters\x1b[31m'">Sign in</button>
<p role=status id=out></p>
<label>Photo <input type=file onchange="files[0].text().then(t => out.textContent = t)"></label>
<a href=/report download>Report</a>`

const visit = `
name: Visit the shop
steps:
  - goto: "{{url}}"
  - fill: {label: Password}
    value: "{{password}}"
  - click: button "Sign in"
  - read: status
    save_as: answer
  - upload: {label: Photo}
    files: [photo]
  - expect: status
    text: a photo
  - click: link "Report"
    downloads: report
  - screenshot: end
`

func site(t *testing.T) string {
	t.Helper()
	testserver.Browser(t)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/report" {
			w.Header().Set("Content-Disposition", `attachment; filename="sales.csv"`)
			io.WriteString(w, "a,b\n")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/files" {
			io.WriteString(w, `<label>Key <input id=k></label><button onclick="a.download = 'export-' + k.value + '.csv'; a.click()">Export</button>
				<a id=a href="data:,a"></a><a download="session-77.txt" href="data:,b">Session</a><p role=status>session-77</p>`)
			return
		}
		io.WriteString(w, shop)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func TestRunPasses(t *testing.T) {
	url, dir := site(t), filepath.Join(t.TempDir(), "out")
	photo := filepath.Join(t.TempDir(), "photo.txt")
	if err := os.WriteFile(photo, []byte("a photo"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"SHOP_PASSWORD": "correct horse"}
	args := []string{"run", write(t, visit), "--input", "url=" + url, "--secret-env", "password=SHOP_PASSWORD", "--file", "photo=" + photo, "--out", dir}
	trace := filepath.Join(dir, "traces", "visit.zip")
	args = append(args, "--trace", trace)

	got := command(t, env, "", args...)
	t.Log("\n" + got.out)
	if got.code != exitPassed || got.err != "" {
		t.Fatalf("%+v", got)
	}
	for _, want := range []string{"Visit the shop\n", "  ok     1  goto ", "answer = 13 characters", "show-trace " + trace, "PASSED: 8 of 8 steps passed"} {
		if !strings.Contains(got.out, want) {
			t.Errorf("no %q", want)
		}
	}
	if strings.Contains(got.out, "horse") || strings.Contains(got.out, "\x1b") {
		t.Error("the output has a secret or a control code")
	}
	if data, err := os.ReadFile(filepath.Join(dir, "07-report-sales.csv")); string(data) != "a,b\n" {
		t.Errorf("download: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "08-end.png")); !bytes.HasPrefix(data, []byte("\x89PNG")) {
		t.Errorf("picture: %v", err)
	}

	if z, err := zip.OpenReader(trace); err != nil {
		t.Error(err)
	} else {
		z.Close()
	}

	for _, name := range []string{"07-report-sales.csv", "08-end.png", "traces/visit.zip"} { // cookies and private pages
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", name, info, err)
		}
	}

	got = command(t, env, "", append(args, "--json")...)
	var report struct {
		Status      string
		Steps       []struct{ Status string }
		Screenshots []savedPicture
		Downloads   []savedDownload
		Values      map[string]struct{ Text string }
		Trace       string
	}
	if err := json.Unmarshal([]byte(got.out), &report); err != nil || got.code != exitPassed {
		t.Fatalf("%v: %+v", err, got)
	}
	if report.Status != "passed" || len(report.Steps) != 8 || len(report.Screenshots) != 1 || report.Screenshots[0].Path == "" || report.Trace != trace ||
		len(report.Downloads) != 1 || report.Downloads[0].Bytes != 4 || strings.Contains(got.out, `"bytes": "`) || strings.Contains(got.out, "horse") {
		t.Errorf("%s", got.out)
	}
}

// The page puts secrets in the names of its files. One is known before the download,
// the other is read after it.
func TestDownloadNamesHideSecrets(t *testing.T) {
	url := site(t)
	const list = `steps:
  - goto: "{{url}}/files"
  - fill: {label: Key}
    value: "{{key}}"
  - click: button "Export"
    downloads: first
  - click: link "Session"
    downloads: second
  - read: status
    save_as: session
    secret: true
`
	for _, flag := range []string{"--json", "--headed=false"} {
		dir := t.TempDir()
		got := command(t, map[string]string{"KEY": "sk_live_9f8e7d6c"}, "", "run", write(t, list), "--input", "url="+url, "--secret-env", "key=KEY", "--out", dir, flag)
		if got.code != exitPassed {
			t.Fatalf("%+v", got)
		}
		files, _ := filepath.Glob(filepath.Join(dir, "*"))
		all := got.out + got.err + strings.Join(files, " ")
		if strings.Contains(all, "sk_live") || strings.Contains(all, "session-77") {
			t.Errorf("a secret is in %s", all)
		}
		for _, name := range []string{"03-first-export-___.csv", "04-second-___.txt"} {
			if !strings.Contains(got.out, name) || !strings.Contains(strings.Join(files, " "), name) {
				t.Errorf("no %s in %s", name, all)
			}
		}
	}
}

func TestRunFilms(t *testing.T) {
	url, path := site(t), filepath.Join(t.TempDir(), "videos", "visit.mp4")
	script := tiny + "  - fill: {label: Password}\n    value: \"{{password}}\"\n"
	run := []string{"run", write(t, script), "--input", "url=" + url, "--secret-env", "password=PW", "--video", path}
	env := map[string]string{"PW": "correct horse"}
	if got := command(t, env, "", run...); got.code != exitCannot || !strings.Contains(got.err, "cannot cover the secret password: add --video-with-secrets") {
		t.Errorf("%+v", got)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("a run that did not start left a video")
	}
	got := command(t, env, "", append(run, "--video-with-secrets")...)
	if data, err := os.ReadFile(path); got.code != exitPassed || !strings.Contains(got.out, "  video: "+path) || !bytes.Contains(data, []byte("av01")) {
		t.Errorf("%+v, %d bytes, %v", got, len(data), err)
	}
	if got := command(t, nil, "", "run", write(t, tiny), "--input", "url="+url, "--video", "a.avi"); got.code != exitCannot || !strings.Contains(got.err, "end a.avi in .mp4") {
		t.Errorf("%+v", got)
	}
	gif := filepath.Join(filepath.Dir(path), "visit.gif")
	tour := []string{"run", write(t, tiny), "--input", "url=" + url, "--video", gif}
	if _, err := exec.LookPath("ffmpeg"); err == nil {
		got := command(t, nil, "", tour...)
		if data, err := os.ReadFile(gif); got.code != exitPassed || !bytes.HasPrefix(data, []byte("GIF89a")) {
			t.Errorf("%+v, %d bytes, %v", got, len(data), err)
		}
	}
	t.Setenv("SALTIMBANQUE_FFMPEG", filepath.Join(t.TempDir(), "none"))
	if got := command(t, nil, "", tour...); got.code != exitCannot || !strings.Contains(got.err, "gif needs ffmpeg") {
		t.Errorf("%+v", got)
	}
	// A failure is on the video too.
	got = command(t, nil, "", "run", write(t, tiny+"  - click: button \"Buy\"\n    timeout_ms: 300\n"), "--input", "url="+url, "--video", path, "--json")
	if got.code != exitFailed || !strings.Contains(got.out, `"video": "`) {
		t.Errorf("%+v", got)
	}
}

// The file asks for the video, and a video that cannot be made does not stop the run.
func TestRunFilmsWhatTheFileAsksFor(t *testing.T) {
	url, dir := site(t), t.TempDir()
	script := "video: {size: 640x400, show_actions: true}\n" + tiny + "  - fill: {label: Password}\n    value: \"{{password}}\"\n"
	env := map[string]string{"PW": "correct horse"}
	run := func(script string, more ...string) outcome {
		return command(t, env, "", append([]string{"run", write(t, script), "--input", "url=" + url, "--secret-env", "password=PW"}, more...)...)
	}
	path := filepath.Join(dir, "video.mp4")
	got := run(script, "--out", dir)
	if _, err := os.Stat(path); err == nil || got.code != exitPassed || !strings.Contains(got.out, "  no video: a video cannot cover the secret {{password}}: ") {
		t.Errorf("%v, %+v", err, got)
	}
	got = run(script)
	if got.code != exitPassed || !strings.Contains(got.err, "add --out DIRECTORY or --video FILE") {
		t.Errorf("%+v", got)
	}
	got = run(strings.Replace(script, "true", "true, with_secrets: true", 1), "--out", dir, "--json")
	var report struct {
		Video string
		File  steps.VideoFile `json:"video_file"`
	}
	if err := json.Unmarshal([]byte(got.out), &report); err != nil {
		t.Fatalf("%v: %+v", err, got)
	}
	info, err := os.Stat(path)
	if err != nil || got.code != exitPassed || report.Video != path || report.File.Bytes != info.Size() || report.File.Width != 640 || report.File.Height != 360 || report.File.ContentType != "video/mp4" || report.File.DurationMS < 500 {
		t.Errorf("%v, %+v, %+v", err, got, report)
	}
}

// A warning that comes after the end of its step is not lost, and none comes twice.
func TestLateWarnings(t *testing.T) {
	var out strings.Builder
	printLateWarnings(&out, []steps.StepResult{{}, {Warnings: []string{"early", "the end\x1b can be missing"}}}, []int{0, 1})
	if got := out.String(); got != "  warning in step 2: the end  can be missing\n" {
		t.Errorf("%q", got)
	}
}

func TestRunFails(t *testing.T) {
	url, dir := site(t), t.TempDir()
	file := write(t, tiny+"  - click: button \"Buy\"\n    timeout_ms: 300\n  - click: button \"Sign in\"\n")
	got := command(t, nil, "", "run", "--input", "url="+url, "--out", dir, file)
	t.Log("\n" + got.out)
	if got.code != exitFailed || !strings.Contains(got.out, `  FAIL   2  click button "Buy"`) || !strings.Contains(got.out, "FAILED: 1 of 3 steps passed, 1 not run") {
		t.Errorf("%+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "02-failure.png")); err != nil {
		t.Error(err)
	}
	if got := command(t, nil, "", "run", file); got.code != exitCannot || !strings.Contains(got.err, "--input url=") {
		t.Errorf("%+v", got)
	}
	other := write(t, "browser: firefox\n"+tiny)
	for want, args := range map[string][]string{
		`cannot drive "firefox"`: {other},
		`cannot drive "opera"`:   {file, "--browser", "opera", "--trace", filepath.Join(dir, "none.zip")},
		"the script asks for firefox, but the page is in chromium": {other, "--browser", "chromium"},
	} {
		if got := command(t, nil, "", append([]string{"run", "--input", "url=" + url}, args...)...); got.code != exitCannot || !strings.Contains(got.err, want) {
			t.Errorf("%+v, want %s", got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "none.zip")); err == nil {
		t.Error("a run that did not start left a trace")
	}
	t.Setenv("SALTIMBANQUE_CHROMIUM", "/no/such/browser")
	if got := command(t, nil, "", "run", file, "--input", "url="+url, "--json"); got.code != exitCannot || !strings.Contains(got.out, "/no/such/browser") {
		t.Errorf("%+v", got)
	}
}

func TestFileNames(t *testing.T) {
	s := &store{dir: "out"}
	for name, want := range map[string]string{
		"-../../etc/passwd":                     "02-x-.._.._etc_passwd",
		`-..\a:b.txt`:                           "02-x-.._a_b.txt",
		"-" + strings.Repeat("é", 300) + ".pdf": "",
	} {
		got := s.path(1, "x", name)
		if filepath.Dir(got) != "out" || len(got) > 180 || want != "" && filepath.Base(got) != want {
			t.Errorf("%q became %q", name, got)
		}
	}
}
