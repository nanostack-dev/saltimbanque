package saltimbanque

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// exportLimit bounds a conversion when ctx has no deadline.
const exportLimit = 10 * time.Minute

type exportConfig struct {
	speed    float64
	from, to time.Duration
	width    int
}

// ExportOption changes what Export writes.
type ExportOption interface{ applyExport(*exportConfig) }

type exportOption func(*exportConfig)

func (o exportOption) applyExport(c *exportConfig) { o(c) }

// ExportSpeed plays the video faster: 2 is twice as fast, and 0.5 takes twice as long.
func ExportSpeed(factor float64) ExportOption {
	return exportOption(func(c *exportConfig) { c.speed = factor })
}

// ExportRange takes a part of the recording. 0 for to is its end.
func ExportRange(from, to time.Duration) ExportOption {
	return exportOption(func(c *exportConfig) { c.from, c.to = from, to })
}

// ExportWidth changes the width of the picture. The height follows.
func ExportWidth(pixels int) ExportOption {
	return exportOption(func(c *exportConfig) { c.width = pixels })
}

func (c *exportConfig) check() error {
	switch {
	case !(c.speed >= 0.1 && c.speed <= 100): // nor is it NaN
		return fmt.Errorf("%w: ExportSpeed of %v: use 0.1 to 100", ErrInvalid, c.speed)
	case c.from < 0 || c.to != 0 && c.to <= c.from:
		return fmt.Errorf("%w: ExportRange from %v to %v", ErrInvalid, c.from, c.to)
	case c.width != 0 && (c.width < 16 || c.width > maxVideoSide):
		return fmt.Errorf("%w: ExportWidth of %d: use 16 to %d", ErrInvalid, c.width, maxVideoSide)
	}
	return nil
}

// Export waits until the page is closed and writes the video as another kind of file, which
// the extension of path names: ".mp4" is H.264, which plays everywhere, ".webm" is VP9, and
// ".gif" is for a pull request or a chat. The recording itself stays as it is.
//
//	err := page.Video().Export(ctx, "checkout.gif", saltimbanque.ExportSpeed(2), saltimbanque.ExportWidth(800))
//
// It needs the program ffmpeg, in PATH or at the path in the variable SALTIMBANQUE_FFMPEG.
// Without it the error matches exec.ErrNotFound. One conversion runs at a time. ErrVideoCut means
// the same as for SaveAs.
func (v *Video) Export(ctx context.Context, path string, opts ...ExportOption) error {
	const op = "export the video"
	cfg := exportConfig{speed: 1}
	for _, o := range opts {
		o.applyExport(&cfg)
	}
	if err := cfg.check(); err != nil {
		return v.fail(op, err)
	}
	kind := strings.ToLower(filepath.Ext(path))
	if encoders[kind] == nil {
		return v.fail(op, fmt.Errorf("%w: Export writes .mp4, .webm and .gif, and the path ends in %q", ErrInvalid, filepath.Ext(path)))
	}
	program, err := findFFmpeg(kind)
	if err == nil {
		err = writeFile(path, func(to io.Writer) error { return v.export(ctx, program, to, kind, cfg) })
	}
	if err == nil && cfg.to == 0 {
		err = v.cut
	}
	if err != nil {
		return v.fail(op, err)
	}
	return nil
}

// export writes the recording as another kind of file.
func (v *Video) export(ctx context.Context, program string, to io.Writer, kind string, cfg exportConfig) error {
	if err := v.wait(ctx); err != nil {
		return err
	}
	if err := v.turn.take(ctx); err != nil {
		return err
	}
	defer v.turn.give()
	if v.deleted {
		return errVideoGone
	}
	made := v.path + ".export" + kind
	if err := v.convert(ctx, program, made, kind, cfg); err != nil {
		return err
	}
	in, err := os.Open(made)
	if err != nil {
		return err
	}
	_, err = io.Copy(to, in)
	return errors.Join(err, in.Close(), os.Remove(made))
}

// findFFmpeg returns the program that makes files of this kind, such as ".webm".
func findFFmpeg(kind string) (string, error) {
	program, err := exec.LookPath(cmp.Or(os.Getenv("SALTIMBANQUE_FFMPEG"), "ffmpeg"))
	if err == nil {
		return filepath.Abs(program)
	}
	if !errors.Is(err, exec.ErrNotFound) {
		err = fmt.Errorf("%w: %w", exec.ErrNotFound, err)
	}
	return "", fmt.Errorf("%s needs ffmpeg: install it, or set SALTIMBANQUE_FFMPEG to its path. The browser makes mp4 with AV1 without it, see RecordVideo: %w", kind[1:], err)
}

// encoders have the arguments for each kind of file. A picture of the filter has even sides.
var encoders = map[string][]string{
	".mp4":  {"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p", "-movflags", "+faststart", "-f", "mp4"},
	".webm": {"-c:v", "libvpx-vp9", "-crf", "31", "-b:v", "0", "-deadline", "realtime", "-cpu-used", "6", "-row-mt", "1", "-pix_fmt", "yuv420p", "-f", "webm"},
	".gif":  {"-f", "gif"},
}

// gifRate is how many pictures a second a GIF has at most. The format counts in hundredths.
const gifRate = 10

func ffmpegArgs(from, to, kind string, rate int, cfg exportConfig) []string {
	args := []string{
		"-nostdin", "-hide_banner", "-nostats", "-loglevel", "error", "-progress", "pipe:1", "-y",
		"-threads", "2", "-filter_threads", "2", "-protocol_whitelist", "file,pipe", "-f", "mov",
	}
	if cfg.from > 0 {
		args = append(args, "-ss", secondsOf(cfg.from))
	}
	if cfg.to > 0 {
		args = append(args, "-to", secondsOf(cfg.to))
	}
	if kind == ".gif" {
		rate = min(rate, gifRate)
	}
	// eof_action keeps the picture of a video that is shorter than one.
	filter := fmt.Sprintf("setpts=PTS/%s,fps=%d:eof_action=pass", strconv.FormatFloat(cfg.speed, 'f', -1, 64), rate)
	if cfg.width > 0 {
		filter += fmt.Sprintf(",scale=%d:-2:flags=lanczos", cfg.width&^1)
	}
	if kind == ".gif" {
		filter += ",split[a][b];[a]palettegen=stats_mode=diff[p];[b][p]paletteuse=dither=bayer:bayer_scale=4:diff_mode=rectangle"
	}
	return append(slices.Concat(args, []string{"-i", from, "-an", "-filter_complex", filter, "-threads", "2"}, encoders[kind]), to)
}

func secondsOf(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', 3, 64) }

var converting = newTurn() // one at a time: each takes two processors

// convert makes the file to of the recording. The caller has v.turn.
func (v *Video) convert(ctx context.Context, program, to, kind string, cfg exportConfig) error {
	err := runFFmpeg(ctx, program, v.path, to, kind, v.cfg.rate, cfg)
	if err != nil {
		return errors.Join(err, removeIfThere(to))
	}
	return nil
}

// played returns the file for SaveAs and Open. It makes the one of VideoFormat when somebody asks
// for it the first time. The caller has v.turn.
func (v *Video) played(ctx context.Context) (string, error) {
	if v.Ext() == videoExt || v.made != "" {
		return cmp.Or(v.made, v.path), nil
	}
	program, err := findFFmpeg(v.Ext())
	if err != nil {
		return "", err
	}
	to := strings.TrimSuffix(v.path, videoExt) + v.Ext()
	if err := v.convert(ctx, program, to, v.Ext(), exportConfig{speed: 1}); err != nil {
		return "", err
	}
	v.made = to
	return to, nil
}

// runFFmpeg gives ffmpeg our file and nothing else.
func runFFmpeg(ctx context.Context, program, from, to, kind string, rate int, cfg exportConfig) error {
	ctx, cancel := withDefaultTimeout(ctx, exportLimit)
	defer cancel()
	if err := converting.take(ctx); err != nil {
		return err
	}
	defer converting.give()
	from, err := filepath.Abs(from) // a name can look like an argument
	if err == nil {
		to, err = filepath.Abs(to)
	}
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, program, ffmpegArgs(from, to, kind, rate, cfg)...) //nolint:gosec // the user has installed it
	cmd.Env, cmd.WaitDelay = []string{}, time.Second
	var progress, complaints strings.Builder
	cmd.Stdout, cmd.Stderr = &progress, &complaints
	err = cmd.Run()
	// Without a picture, ffmpeg fails for a GIF and writes an empty file for the others.
	isEmpty := strings.Contains(progress.String(), "progress=end") && !hasPictures(progress.String())
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case isEmpty && cfg.from > 0:
		return fmt.Errorf("%w: ExportRange begins at %v, after the end of the video", ErrInvalid, cfg.from)
	case err != nil:
		return fmt.Errorf("ffmpeg: %w: %s", err, cutText(strings.TrimSpace(complaints.String())))
	case isEmpty:
		return errors.New("ffmpeg found no picture in the video")
	}
	return nil
}

// hasPictures reads the last count of ffmpeg.
func hasPictures(progress string) bool {
	last := progress[strings.LastIndex(progress, "frame=")+len("frame="):]
	count, _, _ := strings.Cut(last, "\n")
	return strings.TrimSpace(count) != "0"
}

func removeIfThere(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
