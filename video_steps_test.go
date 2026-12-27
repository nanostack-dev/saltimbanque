package saltimbanque

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/bridge"
)

// lively is a page with small text that moves all the time.
const lively = `<style>@keyframes a { to { transform: translateY(-300px) } } p { font: 12px sans-serif; margin: 2px } main { animation: a 2s linear infinite alternate; background: linear-gradient(red, blue) }</style><main></main>
<script>for (let i = 0; i < 120; i++) document.querySelector('main').append(Object.assign(document.createElement('p'), { textContent: 'Order ' + i * 7919 + ' of 14 March was paid by card and sent to Montreal' }))</script>`

// filmed records a page and returns the file.
func filmed(t *testing.T, p *Page, v bridge.Video, during func()) ([]byte, bridge.VideoFile, error) {
	t.Helper()
	if v.FPS == 0 {
		v.FPS = 25
	}
	stop, err := recordVideo(testContext(t), p, v)
	do(t, err)
	during()
	var out bytes.Buffer
	file, err := stop(testContext(t), &out)
	if errors.Is(err, ErrVideoCut) { // the file is there, and a busy machine is no fault of ours
		err = nil
	}
	return out.Bytes(), file, err
}

// noFilesLeft checks that a video leaves nothing in the directory of the browser.
func noFilesLeft(t *testing.T, p *Page) {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(p.browser.host.workspace(), "video-*"))
	do(t, err)
	if len(left) > 0 {
		t.Errorf("files that are left: %v", left)
	}
}

func inFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	do(t, os.WriteFile(path, data, 0o600))
	return path
}

func TestStepsVideoFacts(t *testing.T) {
	p := pageOf(t, launchBrowser(t), Viewport(640, 360))
	content(t, p, lively)
	data, file, err := filmed(t, p, bridge.Video{Format: "mp4", Width: 320, Height: 320}, func() { time.Sleep(1500 * time.Millisecond) })
	do(t, err)
	if file.Width != 320 || file.Height != 180 || file.Bytes != int64(len(data)) || file.Duration < time.Second || file.Duration > 6*time.Second || file.Note != "" {
		t.Errorf("%+v for %d bytes", file, len(data))
	}
	got := play(t, p.browser, inFile(t, "a.mp4", data))
	if got.Width != file.Width || got.Height != file.Height || got.Seconds < file.Duration.Seconds()-0.1 || got.Seconds > file.Duration.Seconds()+0.1 {
		t.Errorf("a player says %+v, we say %+v", got, file)
	}
	noFilesLeft(t, p)
}

// Each step down in quality is a smaller file with the same pictures.
func TestStepsVideoQuality(t *testing.T) {
	needFFmpeg(t)
	p := pageOf(t, launchBrowser(t), Viewport(640, 360))
	content(t, p, lively)
	// One recording for all, so that only the quality differs.
	v := func() *Video {
		p.browser.mu.Lock()
		defer p.browser.mu.Unlock()
		return p.startVideo(newVideoConfig(nil))
	}()
	time.Sleep(3 * time.Second)
	v.end()
	ctx := testContext(t)
	do(t, v.wait(ctx))
	own, err := os.Stat(v.path)
	do(t, err)
	program, err := findFFmpeg(".gif")
	do(t, err)
	encoder, err := findSmaller(ctx, program)
	do(t, err)
	for kind, high := range map[string]int64{".mp4": own.Size(), ".gif": 0, ".webm": 0} {
		sizes := map[string]int64{"high": high}
		for _, quality := range []string{"high", "medium", "low"} {
			cfg := exportConfig{speed: 1, quality: quality, threads: 1}
			if kind == ".mp4" {
				if quality == "high" {
					continue
				}
				cfg.encoder = encoder
			}
			path := filepath.Join(t.TempDir(), quality+kind)
			do(t, v.convert(ctx, program, path, kind, cfg))
			made, err := os.Stat(path)
			do(t, err)
			sizes[quality] = made.Size()
			if kind == ".mp4" {
				equal(t, "pictures of "+quality, pictures(t, path), pictures(t, v.path))
			}
			if s := probe(t, path).seconds(t); s < v.file.Duration.Seconds()-0.4 || s > v.file.Duration.Seconds()+0.4 {
				t.Errorf("%s of quality %s takes %v s, not %v", kind, quality, s, v.file.Duration)
			}
		}
		t.Logf("%s: %v bytes with %s", kind, sizes, encoder)
		if sizes["medium"]*10 > sizes["high"]*9 || sizes["low"]*10 > sizes["medium"]*9 {
			t.Errorf("%s: %v bytes", kind, sizes)
		}
	}
}

func pictures(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.CommandContext(testContext(t), "ffprobe", "-v", "error", "-count_packets", "-show_entries", "stream=nb_read_packets", "-of", "csv=p=0", path).Output() //nolint:gosec // our file
	do(t, err)
	return strings.TrimSpace(string(out))
}

// A file that did not get smaller is no gain.
func TestStepsVideoIsNeverLargerForLessQuality(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("it has no shell scripts")
	}
	p := pageOf(t, launchBrowser(t), Viewport(320, 240))
	content(t, p, "<body style='background: red'>")
	for name, c := range map[string]struct{ convert, note string }{
		"larger":       {`i=0; while [ $i -lt 3000 ]; do echo "a lot of bytes that nobody needs"; i=$((i+1)); done > "$out"`, ""},
		"fails":        {"echo broken >&2; exit 1", "the video has the quality high, not low: ffmpeg: exit status 1: broken"},
		"at the limit": {`head -c 1000000 /dev/zero > "$out"`, ""},
	} {
		fakeFFmpeg(t, c.convert)
		data, file, err := filmed(t, p, bridge.Video{Format: "mp4", Quality: "low", MaxBytes: 1_000_000}, func() {})
		do(t, err)
		if !bytes.Contains(data, []byte("av01")) || file.Note != c.note || file.Bytes != int64(len(data)) {
			t.Errorf("%s: %+v, %d bytes", name, file, len(data))
		}
		noFilesLeft(t, p)
	}
}

// fakeFFmpeg puts a script in the place of ffmpeg. $out is the file that it has to write.
func fakeFFmpeg(t *testing.T, convert string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ffmpeg")
	script := "#!/bin/sh\nPATH=/bin:/usr/bin\nfor out; do :; done\nif [ \"$out\" = -encoders ]; then echo ' V..... libaom-av1  AV1 '; exit; fi\n" + convert + "\n"
	do(t, os.WriteFile(path, []byte(script), 0o700)) //nolint:gosec // it has to run
	t.Setenv("SALTIMBANQUE_FFMPEG", path)
}

func TestStepsVideoTooLarge(t *testing.T) {
	p := pageOf(t, launchBrowser(t), Viewport(640, 360))
	content(t, p, lively)
	ctx := testContext(t)
	stop, err := recordVideo(ctx, p, bridge.Video{Format: "mp4", FPS: 25, MaxBytes: 20_000})
	do(t, err)
	v := p.context.allVideos()[0]
	select { // the browser stops too, while the page goes on
	case <-v.over:
	case <-ctx.Done():
		t.Fatal("the recording goes on")
	}
	noFilesLeft(t, p)
	var out bytes.Buffer
	if _, err := stop(ctx, &out); !errors.Is(err, ErrVideoTooLarge) || !strings.Contains(err.Error(), "MiB") || out.Len() > 0 {
		t.Errorf("%v, %d bytes", err, out.Len())
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip(err)
	}
	_, _, err = filmed(t, p, bridge.Video{Format: "gif", FPS: 10, MaxBytes: 50_000}, func() { time.Sleep(time.Second) })
	if !errors.Is(err, ErrVideoTooLarge) {
		t.Errorf("a gif: %v", err)
	}
	noFilesLeft(t, p)
}

func TestStepsVideoWithSecret(t *testing.T) {
	p := pageOf(t, launchBrowser(t), Viewport(320, 240))
	content(t, p, "<body style='background: red'>")
	_, _, err := filmed(t, p, bridge.Video{Format: "mp4"}, func() { p.Context().AddSecrets("correct horse") })
	if !errors.Is(err, ErrVideoSecret) {
		t.Errorf("learned later: %v", err)
	}
	if _, err := recordVideo(testContext(t), p, bridge.Video{Format: "mp4", FPS: 25}); !errors.Is(err, ErrVideoSecret) {
		t.Errorf("known before: %v", err)
	}
	if _, _, err := filmed(t, p, bridge.Video{Format: "mp4", WithSecrets: true}, func() {}); err != nil {
		t.Error(err)
	}
	noFilesLeft(t, p)
}

func TestStepsVideoWithoutConverter(t *testing.T) {
	p := pageOf(t, launchBrowser(t))
	for name, c := range map[string]struct {
		v    bridge.Video
		want string
	}{
		"gif":   {bridge.Video{Format: "gif", FPS: 10}, "gif needs ffmpeg: install it"},
		"low":   {bridge.Video{Format: "mp4", Quality: "low", FPS: 25}, "quality low needs ffmpeg: install it"},
		"other": {bridge.Video{Format: "mp4", Quality: "medium", FPS: 25}, "install one with the encoder libaom-av1 or libsvtav1"},
	} {
		t.Setenv("SALTIMBANQUE_FFMPEG", filepath.Join(t.TempDir(), "none"))
		if name == "other" {
			if runtime.GOOS == "windows" {
				continue
			}
			fakeFFmpeg(t, "")
			path := os.Getenv("SALTIMBANQUE_FFMPEG")
			script, err := os.ReadFile(path)
			do(t, err)
			do(t, os.WriteFile(path, bytes.ReplaceAll(script, []byte("libaom-av1"), []byte("libx264")), 0o700)) //nolint:gosec // it has to run
		}
		if _, err := recordVideo(testContext(t), p, c.v); !errors.Is(err, exec.ErrNotFound) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	equal(t, "recordings", len(p.context.allVideos()), 0)
}

// Nobody waits for a conversion after a run was cancelled, and nothing of it is left.
func TestStepsVideoCancelled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("it has no shell scripts")
	}
	p := pageOf(t, launchBrowser(t), Viewport(320, 240))
	content(t, p, "<body style='background: red'>")
	for _, v := range []bridge.Video{{Format: "gif", FPS: 10}, {Format: "mp4", Quality: "low", FPS: 25}} {
		pid := filepath.Join(t.TempDir(), "pid")
		fakeFFmpeg(t, `echo $$ > `+pid+`.new; echo x > "$out"; mv `+pid+`.new `+pid+`; exec sleep 100`)
		cancelled := make(chan struct{})
		v.Cancelled = cancelled
		stop, err := recordVideo(testContext(t), p, v)
		do(t, err)
		done := make(chan error, 1)
		var out bytes.Buffer
		go func() {
			_, err := stop(testContext(t), &out)
			if errors.Is(err, ErrVideoCut) {
				err = nil
			}
			done <- err
		}()
		eventually(t, "the conversion runs", func() bool { _, err := os.Stat(pid); return err == nil })
		close(cancelled)
		began := time.Now()
		err = <-done
		if v.Format == "gif" && !errors.Is(err, context.Canceled) || v.Format == "mp4" && (err != nil || !bytes.Contains(out.Bytes(), []byte("av01"))) || time.Since(began) > 3*time.Second {
			t.Errorf("%s: %v after %v, %d bytes", v.Format, err, time.Since(began), out.Len())
		}
		number, err := os.ReadFile(pid)
		do(t, err)
		if out, err := exec.CommandContext(testContext(t), "ps", "-p", strings.TrimSpace(string(number)), "-o", "comm=").Output(); err == nil && len(out) > 0 { //nolint:gosec // our number
			t.Errorf("ffmpeg still runs: %s", out)
		}
		noFilesLeft(t, p)
	}
}

// ffmpeg keeps no pictures in memory while it looks for the colors of a GIF.
func TestGIFOfALongVideo(t *testing.T) {
	needFFmpeg(t)
	if runtime.GOOS == "windows" {
		t.Skip("it does not tell how much memory a process took")
	}
	long := filepath.Join(t.TempDir(), "long.mp4")
	program, err := findFFmpeg(".gif")
	do(t, err)
	ctx := testContext(t)
	do(t, exec.CommandContext(ctx, program, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=10:duration=40", "-c:v", "libx264", "-preset", "ultrafast", long).Run()) //nolint:gosec // our file
	gif, palette := long+".gif", long+".png"
	for _, to := range []string{"", gif} {
		cmd := exec.CommandContext(ctx, program, ffmpegArgs(long, to, palette, ".gif", 10, exportConfig{speed: 1, threads: 1})...) //nolint:gosec // our file
		most, err := peakMemory(cmd)
		do(t, err)
		if most < 1<<20 || most > 300<<20 { // all pictures take 1.4 GB
			t.Errorf("it took %d MiB", most>>20)
		}
	}
	if s := probe(t, gif).seconds(t); s < 39 {
		t.Errorf("%v seconds", s)
	}
}

// A picture that a step takes has nothing of what the video shows.
func TestPictureWithoutMarks(t *testing.T) {
	p, ctx := pageOf(t, launchBrowser(t), Viewport(300, 200)), testContext(t)
	content(t, p, `<body style="margin:0;background:white"><button style="position:absolute;left:100px;top:80px">x</button>`)
	stop, err := recordVideo(ctx, p, bridge.Video{Format: "mp4", FPS: 25, ShowActions: true})
	do(t, err)
	take := func() (picture []byte) {
		do(t, bridge.WithoutMarks(ctx, p, func() error { picture = shotBytes(t, p); return nil }))
		return picture
	}
	do(t, p.Mouse().Move(ctx, 20, 20))
	do(t, p.Locator("button").Blur(ctx))
	with, without := shotBytes(t, p), take()
	if bytes.Equal(with, without) {
		t.Error("no cursor in the video")
	}
	if again := shotBytes(t, p); !bytes.Equal(with, again) {
		t.Error("the cursor is gone")
	}
	_, err = stop(ctx, io.Discard)
	do(t, err)
	if clean := shotBytes(t, p); !bytes.Equal(clean, without) {
		t.Error("the picture has something of the video")
	}
}

func shotBytes(t *testing.T, p *Page) []byte {
	t.Helper()
	data, err := p.Screenshot(testContext(t))
	do(t, err)
	return data
}
