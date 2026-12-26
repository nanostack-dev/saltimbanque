package saltimbanquetest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/bridge"
)

// artifacts says which files the tests keep.
type artifacts struct {
	screenshot, trace, video Keep
	traceOptions             []saltimbanque.TraceOption
}

func chosenArtifacts() (a artifacts, err error) {
	shared.mu.Lock()
	c := shared.config
	shared.mu.Unlock()
	a.traceOptions = c.TraceOptions
	if a.screenshot, err = keeps("SALTIMBANQUE_SCREENSHOT", "Screenshot", c.Screenshot, KeepOnFailure); err != nil {
		return a, err
	}
	if a.trace, err = keeps("SALTIMBANQUE_TRACE", "Trace", c.Trace, KeepNever); err != nil {
		return a, err
	}
	a.video, err = keeps("SALTIMBANQUE_VIDEO", "Video", c.Video, KeepNever)
	return a, err
}

// wants reports whether a file of a test that has ended is kept.
func (k Keep) wants(failed bool) bool { return k == KeepAlways || k == KeepOnFailure && failed }

// traceLimit bounds the start and the end of the trace of a test. A long one takes a while to
// write.
const traceLimit = 2 * time.Minute

// startTrace records the whole test.
func (s *scope) startTrace() error {
	if s.keep.trace == KeepNever {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), traceLimit)
	defer cancel()
	opts := append([]saltimbanque.TraceOption{saltimbanque.TraceTitle(s.Name())}, s.keep.traceOptions...)
	tracing := s.page.Context().Tracing()
	if err := tracing.Start(ctx, opts...); err != nil {
		return err
	}
	dir, remove, err := bridge.TempDir(s.page.Context())
	if err != nil {
		return err
	}
	bridge.SaveTrace(tracing, filepath.Join(dir, traceFile)) // the test can close its context
	s.mu.Lock()
	defer s.mu.Unlock()
	s.traces[tracing] = &ownTrace{dir, remove}
	return nil
}

const traceFile = "trace.zip"

// ownTrace is a recording of startTrace.
type ownTrace struct {
	dir    string // for the file that the end of the context writes
	remove func() error
}

// takeTrace returns a recording of startTrace, or nil for another one. Nobody else ends it then.
func (t *test) takeTrace(tracing *saltimbanque.Tracing) *ownTrace {
	t.mu.Lock()
	defer t.mu.Unlock()
	own := t.traces[tracing]
	delete(t.traces, tracing)
	return own
}

// endTrace writes the trace if somebody wants to see it.
func (s *scope) endTrace() {
	s.Helper()
	tracing := s.page.Context().Tracing()
	own := s.takeTrace(tracing)
	if own == nil {
		return
	}
	defer func() { _ = own.remove() }() // the next browser tries again
	ctx, cancel := context.WithTimeout(context.Background(), traceLimit)
	defer cancel()
	if !s.keep.trace.wants(s.Failed()) {
		_ = tracing.Stop(ctx, "") // the directory goes with the browser at the latest
		return
	}
	path, err := s.newFile("trace-*.zip")
	if err == nil {
		err = tracing.Stop(ctx, path)
	}
	if errors.Is(err, saltimbanque.ErrClosed) {
		var written []byte
		if written, err = os.ReadFile(filepath.Join(own.dir, traceFile)); err == nil {
			err = os.WriteFile(path, written, 0o600)
		}
	}
	if err != nil {
		_ = os.Remove(path) // it is empty
		s.Log(fmt.Sprintf("no trace: %v", err))
		return
	}
	s.Log("trace: " + path + s.fate() + "\nopen it with: npx playwright show-trace " + path)
}

// saveVideos copies the videos of a context that is closed, if somebody wants to see them.
func (s *scope) saveVideos() {
	s.Helper()
	if !s.keep.video.wants(s.Failed()) {
		return
	}
	for _, v := range bridge.Videos(s.page.Context()).([]*saltimbanque.Video) {
		path, err := s.newFile("video-*" + v.Ext())
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), screenshotLimit)
			err = v.SaveAs(ctx, path)
			cancel()
		}
		switch {
		case errors.Is(err, saltimbanque.ErrVideoCut):
			s.Log(err)
		case err != nil:
			_ = os.Remove(path) // it is empty
			s.Log(fmt.Sprintf("no video: %v", err))
			continue
		}
		s.Log("video: " + path + s.fate())
	}
}

// newFile makes an empty file for an artifact. pattern is that of os.CreateTemp.
func (s *scope) newFile(pattern string) (path string, err error) {
	f, err := os.CreateTemp(s.ArtifactDir(), pattern)
	if err != nil {
		return "", err
	}
	return filepath.Clean(f.Name()), f.Close()
}

// Start is that of saltimbanque.Tracing. A test that records a trace itself gets that one in
// place of the trace of Config.Trace.
func (t *Tracing) Start(opts ...saltimbanque.TraceOption) {
	t.s.Helper()
	ctx, cancel := t.s.call()
	defer cancel()
	var err error
	if own := t.s.takeTrace(t.raw); own != nil {
		err = errors.Join(t.raw.Stop(ctx, ""), own.remove())
	}
	t.s.check(errors.Join(err, t.raw.Start(ctx, opts...)))
}
