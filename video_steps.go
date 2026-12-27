package saltimbanque

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/nanostack-dev/saltimbanque/internal/bridge"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

const (
	// rawPerFile is how many times the limit of a file a recording may have that is made smaller
	// afterwards.
	rawPerFile = 3
	// maxGIF is the limit of a GIF without another one. A page that scrolls all the time fills it
	// in two minutes.
	maxGIF = 100 << 20
)

// stepsStyle shows the actions of a file of steps.
var stepsStyle = ActionStyle{Highlight: "outline: 3px solid #f97316; outline-offset: 2px; border-radius: 2px"}

// recordVideo films a page for a file of steps, and one that is open already.
func recordVideo(ctx context.Context, p *Page, want bridge.Video) (stop func(context.Context, io.Writer) (bridge.VideoFile, error), err error) {
	kind := "." + want.Format
	if encoders[kind] == nil {
		return nil, fmt.Errorf("%w: a video is mp4, webm or gif, not %q", ErrInvalid, want.Format)
	}
	cfg := newVideoConfig(nil)
	cfg.rate, cfg.withSecrets, cfg.most = want.FPS, want.WithSecrets, want.MaxBytes
	cfg.size = driver.Size{Width: want.Width, Height: want.Height}
	if err := cfg.check(); err != nil {
		return nil, err
	}
	to := exportConfig{speed: 1, quality: want.Quality, rate: want.FPS, threads: 1, most: want.MaxBytes}
	isSmaller := kind == videoExt && (want.Quality == "low" || want.Quality == "medium")
	program := ""
	if kind != videoExt || isSmaller {
		need := kind
		if isSmaller {
			need = " quality " + want.Quality
		}
		if program, err = findFFmpeg(need); err != nil {
			return nil, err
		}
		cfg.most *= rawPerFile
	}
	if isSmaller {
		if to.encoder, err = findSmaller(ctx, program); err != nil {
			return nil, err
		}
	}
	if kind == ".gif" && to.most == 0 {
		to.most = maxGIF
	}

	p.browser.mu.Lock()
	v := p.startVideo(cfg)
	p.browser.mu.Unlock()
	if isClosed(v.over) { // it cannot begin
		return nil, v.err
	}
	stopMarks := func() {}
	if want.ShowActions {
		p.browser.mu.Lock()
		stopMarks = p.markActions(&stepsStyle)
		p.browser.mu.Unlock()
		p.context.watchMarks()
	}
	return func(ctx context.Context, out io.Writer) (file bridge.VideoFile, err error) {
		stopMarks()
		v.end()
		defer func() { err = errors.Join(err, v.forget(context.WithoutCancel(ctx))) }()
		if err := v.wait(ctx); err != nil {
			return file, err
		}
		file.Width, file.Height, file.Duration = v.file.Width, v.file.Height, v.file.Duration
		path, note, err := v.pathFor(ctx, program, kind, to, want.Cancelled)
		if err != nil {
			return file, err
		}
		file.Note = note
		in, err := os.Open(path)
		if err != nil {
			return file, err
		}
		file.Bytes, err = io.Copy(out, in)
		if err = errors.Join(err, in.Close()); err != nil {
			return file, err
		}
		return file, v.cut
	}, nil
}

// pathFor returns the file for a program that wants this kind. The recording itself takes the place
// of a smaller file that did not come, or that is not smaller. note says so when that matters.
func (v *Video) pathFor(ctx context.Context, program, kind string, cfg exportConfig, cancelled <-chan struct{}) (path, note string, err error) {
	if program == "" {
		return v.path, "", nil
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	over := make(chan struct{})
	defer close(over)
	go func() {
		select {
		case <-cancelled:
			cancel(errAbandoned)
		case <-over:
		}
	}()
	v.made = v.path + ".made" + kind // forget removes it
	err = v.convert(ctx, program, v.made, kind, cfg)
	if err != nil && errors.Is(context.Cause(ctx), errAbandoned) {
		err = errAbandoned
	}
	if cfg.encoder == "" {
		return v.made, "", err
	}
	own, statErr := os.Stat(v.path)
	if statErr != nil {
		return "", "", statErr
	}
	if err == nil {
		made, err := os.Stat(v.made)
		if err != nil {
			return "", "", err
		}
		if made.Size() < own.Size() {
			return v.made, "", nil
		}
		return v.path, "", nil
	}
	if cfg.most > 0 && own.Size() > cfg.most {
		return "", "", err
	}
	reason := err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		reason = "that took too long"
	}
	return v.path, fmt.Sprintf("the video has the quality high, not %s: %s", cmp.Or(cfg.quality, "high"), reason), nil
}

var errAbandoned = fmt.Errorf("the run was cancelled before the video was converted: %w", context.Canceled)

// withoutMarks calls fn while the page shows no cursor and no mark, so that a picture has only the
// page. An action that is shown at the same time comes again afterwards.
func (p *Page) withoutMarks(ctx context.Context, fn func() error) error {
	p.browser.mu.Lock()
	isClean := len(p.scene.styles) == 0 || p.scene.cursor == nil && p.scene.mark == nil
	p.scene.plain = !isClean
	p.browser.mu.Unlock()
	if isClean {
		return fn()
	}
	defer p.changeScene(func(s *scene) { s.plain = false })
	drawn, cancel := context.WithTimeout(ctx, sceneLimit)
	err := p.drawScene(drawn)
	cancel()
	if err != nil && ctx.Err() == nil {
		err = nil // the picture says itself what is wrong with the page
	}
	if err != nil {
		return err
	}
	return fn()
}
