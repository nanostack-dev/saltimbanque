package saltimbanque

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"
)

type probed struct {
	Streams []struct {
		Codec  string `json:"codec_name"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func (p *probed) seconds(t *testing.T) float64 {
	t.Helper()
	n, err := strconv.ParseFloat(p.Format.Duration, 64)
	do(t, err)
	return n
}

// probe reads what a player gets to know of a file.
func probe(t *testing.T, path string) *probed {
	t.Helper()
	out, err := exec.CommandContext(testContext(t), "ffprobe", "-v", "error", "-show_streams", "-show_format", "-of", "json", path).Output() //nolint:gosec // our file
	do(t, err)
	var p probed
	do(t, json.Unmarshal(out, &p))
	if len(p.Streams) != 1 {
		t.Fatalf("%s", out)
	}
	return &p
}

func needFFmpeg(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(err)
		}
	}
}

func TestVideoExport(t *testing.T) {
	needFFmpeg(t)
	p := pageOf(t, launchBrowser(t), Viewport(640, 360), RecordVideo())
	ctx, dir := testContext(t), t.TempDir()
	content(t, p, "<style>@keyframes a { to { margin-left: 400px } } div { animation: a 2s; width: 90px; height: 90px; background: red }</style><div></div>")
	do(t, p.Locator("div").Evaluate(ctx, "e => Promise.all(e.getAnimations().map(a => a.finished)).then(() => {})", nil))
	do(t, p.Close())
	v := p.Video()
	do(t, v.SaveAs(ctx, filepath.Join(dir, "own.mp4")))
	own := probe(t, filepath.Join(dir, "own.mp4")).seconds(t)
	if own < 1.5 {
		t.Fatalf("the recording has %v seconds", own)
	}
	for name, c := range map[string]struct {
		opts          []ExportOption
		codec         string
		width, height int
		seconds       float64
	}{
		"a.mp4":     {nil, "h264", 640, 360, own},
		"b.webm":    {nil, "vp9", 640, 360, own},
		"c.gif":     {nil, "gif", 640, 360, own},
		"sub/d.MP4": {[]ExportOption{ExportSpeed(2)}, "h264", 640, 360, own / 2},
		"e.webm":    {[]ExportOption{ExportRange(500*time.Millisecond, 1500*time.Millisecond), ExportWidth(321)}, "vp9", 320, 180, 1},
		"f.gif":     {[]ExportOption{ExportRange(time.Second, 0), ExportSpeed(0.5), ExportWidth(200)}, "gif", 200, 112, (own - 1) * 2},
		"g.gif":     {[]ExportOption{ExportSpeed(100)}, "gif", 640, 360, own / 100}, // less than one picture
		"h.webm":    {[]ExportOption{ExportSpeed(100)}, "vp9", 640, 360, own / 100},
	} {
		path := filepath.Join(dir, name)
		do(t, v.Export(ctx, path, c.opts...))
		got := probe(t, path)
		if s := got.Streams[0]; s.Codec != c.codec || s.Width != c.width || s.Height != c.height || got.seconds(t) < c.seconds-0.25 || got.seconds(t) > c.seconds+0.25 {
			t.Errorf("%s: %+v, want %+v", name, got, c)
		}
	}
	failsWith(t, v.Export(ctx, filepath.Join(dir, "late.gif"), ExportRange(time.Hour, 0)), ErrInvalid, "after the end")
	failsWith(t, v.Export(ctx, filepath.Join(dir, "late.mp4"), ExportRange(time.Hour, 0)), ErrInvalid, "after the end")
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	failsWith(t, v.Export(stopped, filepath.Join(dir, "none.mp4")), context.Canceled)
	left, err := filepath.Glob(filepath.Join(dir, "*.mp4"))
	do(t, err)
	equal(t, "files", len(left), 2)
	left, err = filepath.Glob(filepath.Join(filepath.Dir(v.path), "*export*"))
	do(t, err)
	equal(t, "files that are left", len(left), 0)
	do(t, v.Delete(ctx))
	errorHas(t, v.Export(ctx, filepath.Join(dir, "none.mp4")), "deleted")
}

func TestVideoFormatWebm(t *testing.T) {
	needFFmpeg(t)
	ctx, dir := testContext(t), t.TempDir()
	p := pageOf(t, launchBrowser(t), Viewport(320, 240), RecordVideo(VideoFormat("webm")))
	content(t, p, "<body style='background: blue'>")
	do(t, p.Screencast().Start(ctx, VideoFile(filepath.Join(dir, "part.webm"))))
	content(t, p, "<body style='background: red'>")
	do(t, p.Screencast().Stop(ctx))
	equal(t, "codec of the part", probe(t, filepath.Join(dir, "part.webm")).Streams[0].Codec, "vp9")
	do(t, p.Close())
	v := p.Video()
	equal(t, "extension", v.Ext(), ".webm")
	failsWith(t, v.SaveAs(ctx, filepath.Join(dir, "a.mp4")), ErrInvalid, ".webm")
	do(t, v.SaveAs(ctx, filepath.Join(dir, "a.webm")))
	equal(t, "codec", probe(t, filepath.Join(dir, "a.webm")).Streams[0].Codec, "vp9")
	in, err := v.Open(ctx)
	do(t, err)
	start := make([]byte, 4)
	_, err = io.ReadFull(in, start)
	do(t, errors.Join(err, in.Close()))
	if !bytes.Equal(start, []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		t.Errorf("it begins with %x", start)
	}
	do(t, v.Delete(ctx))
	for _, path := range []string{v.path, v.made} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestVideoWithoutFFmpeg(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	b, ctx := launchBrowser(t), testContext(t)
	p := pageOf(t, b, RecordVideo())
	do(t, p.Close())
	for _, variable := range []string{"", filepath.Join(t.TempDir(), "none")} {
		t.Setenv("SALTIMBANQUE_FFMPEG", variable)
		_, err := b.NewPage(ctx, RecordVideo(VideoFormat("webm")))
		failsWith(t, err, exec.ErrNotFound, "webm needs ffmpeg", "SALTIMBANQUE_FFMPEG", "mp4")
		if errors.Is(err, ErrUnsupported) {
			t.Error(err)
		}
		dir := t.TempDir()
		failsWith(t, p.Video().Export(ctx, filepath.Join(dir, "sub", "a.gif")), exec.ErrNotFound, "gif needs ffmpeg")
		if _, err := os.Stat(filepath.Join(dir, "sub")); err == nil {
			t.Error("the directory was made")
		}
	}
	open := pageOf(t, b)
	failsWith(t, open.Screencast().Start(ctx, VideoFile("a.webm")), exec.ErrNotFound, "webm needs ffmpeg")
	for want, option := range map[string]ExportOption{
		"ExportSpeed of 0": ExportSpeed(0), "ExportRange from 2s to 1s": ExportRange(2*time.Second, time.Second), "ExportWidth of 5": ExportWidth(5),
	} {
		failsWith(t, p.Video().Export(ctx, "a.gif", option), ErrInvalid, want)
	}
	failsWith(t, p.Video().Export(ctx, "a.avi"), ErrInvalid, ".avi")
	_, err := b.NewPage(ctx, RecordVideo(VideoFormat("gif")))
	failsWith(t, err, ErrInvalid, "Video.Export")
	failsWith(t, open.Screencast().Start(ctx, VideoFile("a.webm"), VideoFormat("mp4")), ErrInvalid, "the video is mp4")
}

// What ffmpeg says is in the error, and it gets nothing of our environment.
func TestFFmpegThatFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("it has no shell scripts")
	}
	program := filepath.Join(t.TempDir(), "ffmpeg")
	do(t, os.WriteFile(program, []byte("#!/bin/sh\necho \"Unknown encoder, HOME=$HOME\" >&2\nexit 1\n"), 0o700)) //nolint:gosec // it has to run
	t.Setenv("SALTIMBANQUE_FFMPEG", program)
	p := pageOf(t, launchBrowser(t), RecordVideo())
	do(t, p.Close())
	path := filepath.Join(t.TempDir(), "a.mp4")
	err := p.Video().Export(testContext(t), path)
	errorHas(t, err, "exit status 1", "Unknown encoder, HOME=")
	if home, _ := os.UserHomeDir(); home != "" && bytes.Contains([]byte(err.Error()), []byte(home)) {
		t.Error(err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("there is a file")
	}
}
