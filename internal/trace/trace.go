// Package trace writes recordings that open in Playwright's trace viewer, in version 10 of
// its format: a zip with lines of JSON in trace.trace and trace.network. Until the zip is
// written, everything is in files, so a long recording needs no memory.
package trace

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/har"
)

// version of the format. A viewer refuses files that are newer than itself.
const version = 10

// Start is what a recording says about its context.
type Start struct {
	Browser   string
	Title     string
	TestID    string // the attribute of GetByTestID
	BaseURL   string
	UserAgent string
	Width     int
	Height    int
}

// Recording takes events until Close or Remove. It is safe for concurrent use.
type Recording struct {
	dir   string
	start time.Time

	events, network *file

	mu     sync.Mutex
	err    error // the first one of a file: something is missing in the recording
	closed bool
}

type file struct {
	*bufio.Writer
	f *os.File
}

// Before is the start of an action. Call is its name in the recording, Parent that of the
// action around it. A viewer hides the groups "getter" and "configuration" at first.
type Before struct {
	Call   string   `json:"callId"`
	Time   float64  `json:"startTime"`
	Title  string   `json:"title"`
	Class  string   `json:"class"`
	Method string   `json:"method"`
	Params struct{} `json:"params"`
	Page   string   `json:"pageId,omitempty"`
	Parent string   `json:"parentId,omitempty"`
	Group  string   `json:"group,omitempty"`
}

// Input is the point of the viewport that the mouse goes to.
type Input struct {
	Call  string `json:"callId"`
	Point Point  `json:"point"`
}

// Point is a place in the viewport.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// After is the end of an action.
type After struct {
	Call  string  `json:"callId"`
	Time  float64 `json:"endTime"`
	Error *Error  `json:"error,omitempty"`
}

// Error is why an action failed.
type Error struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

// first is the time of the start of a recording: a viewer takes 0 for an unknown time.
const first = 1000

// New starts a recording in a directory of its own, which Remove deletes.
func New(dir string, s Start) (*Recording, error) {
	r := &Recording{dir: dir, start: time.Now()}
	for _, to := range []**file{&r.events, &r.network} {
		f, err := os.CreateTemp(dir, "")
		if err != nil {
			return nil, errors.Join(err, r.Remove())
		}
		*to = &file{bufio.NewWriter(f), f}
	}
	type size struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	}
	type options struct {
		BaseURL   string `json:"baseURL,omitempty"`
		UserAgent string `json:"userAgent,omitempty"`
		Viewport  size   `json:"viewport"`
	}
	r.add("context-options", struct {
		Version   int     `json:"version"`
		Origin    string  `json:"origin"`
		Browser   string  `json:"browserName"`
		Platform  string  `json:"platform"`
		Maker     string  `json:"playwrightVersion"`
		WallTime  float64 `json:"wallTime"`
		Monotonic float64 `json:"monotonicTime"`
		Title     string  `json:"title,omitempty"`
		TestID    string  `json:"testIdAttributeName"`
		Options   options `json:"options"`
	}{
		version, "library", s.Browser, runtime.GOOS, "saltimbanque", float64(r.start.UnixMicro()) / 1000, first, s.Title, s.TestID,
		options{s.BaseURL, s.UserAgent, size{s.Width, s.Height}},
	})
	return r, nil
}

// At returns a moment as the events have it.
func (r *Recording) At(t time.Time) float64 { return first + har.Millis(t.Sub(r.start)) }

func (r *Recording) Before(e Before) { r.add("before", e) }
func (r *Recording) Input(e Input)   { r.add("input", e) }
func (r *Recording) After(e After)   { r.add("after", e) }

// Page tells of a page before the first event that names it.
func (r *Recording) Page(id string, at float64) {
	type params struct {
		Page string `json:"pageId"`
	}
	r.add("event", struct {
		Time   float64 `json:"time"`
		Class  string  `json:"class"`
		Method string  `json:"method"`
		Params params  `json:"params"`
	}{at, "BrowserContext", "page", params{id}})
}

// Request adds a request that has ended.
func (r *Recording) Request(e *har.Entry) {
	r.write(r.network, "resource-snapshot", struct {
		Snapshot *har.Entry `json:"snapshot"`
	}{e})
}

func (r *Recording) add(kind string, event any) { r.write(r.events, kind, event) }

func (r *Recording) write(to *file, kind string, event any) {
	line, err := json.Marshal(event)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.err != nil {
		return
	}
	if err == nil {
		_, err = fmt.Fprintf(to, `{"type":%q,%s`+"\n", kind, line[1:])
	}
	r.err = err
}

// Close ends the recording: later events count no more.
func (r *Recording) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
}

// WriteZip writes what was recorded until Close. clean covers the secrets in a text; without
// one, the texts go out as they are.
func (r *Recording) WriteZip(ctx context.Context, to io.Writer, clean func(context.Context, string) string) error {
	if r.err != nil {
		return fmt.Errorf("keep the events: %w", r.err)
	}
	z := zip.NewWriter(to)
	for _, part := range []struct {
		name string
		from *file
	}{{"trace.trace", r.events}, {"trace.network", r.network}} {
		if err := part.from.Flush(); err != nil {
			return err
		}
		if _, err := part.from.f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		out, err := z.CreateHeader(&zip.FileHeader{Name: part.name, Method: zip.Deflate, Modified: r.start})
		if err != nil {
			return err
		}
		if err := copyLines(ctx, out, part.from.f, clean); err != nil {
			return err
		}
	}
	return z.Close()
}

func copyLines(ctx context.Context, to io.Writer, from io.Reader, clean func(context.Context, string) string) error {
	in := bufio.NewReader(from)
	for {
		line, err := in.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if clean != nil {
			if line, err = cleanLine(ctx, line, clean); err != nil {
				return err
			}
		}
		if ctx.Err() != nil { // what clean has returned since is no text any more
			return ctx.Err()
		}
		if _, err := to.Write(line); err != nil {
			return err
		}
	}
}

// cleanLine goes through the texts one by one: written as JSON, a secret looks different.
func cleanLine(ctx context.Context, line []byte, clean func(context.Context, string) string) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	var event map[string]any
	if err := d.Decode(&event); err != nil {
		return nil, err
	}
	var walk func(any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case string:
			return clean(ctx, v)
		case []any:
			for i := range v {
				v[i] = walk(v[i])
			}
		case map[string]any:
			for name := range v {
				v[name] = walk(v[name])
			}
		}
		return v
	}
	kind := event["type"]
	walk(event)
	event["type"] = kind // a secret can be the same word
	out, err := json.Marshal(event)
	return append(out, '\n'), err
}

// Remove closes the files and deletes them.
func (r *Recording) Remove() error {
	r.Close()
	var err error
	for _, f := range []*file{r.events, r.network} {
		if f != nil {
			err = errors.Join(err, f.f.Close())
		}
	}
	return errors.Join(err, os.RemoveAll(r.dir))
}
