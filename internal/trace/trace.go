// Package trace writes recordings that open in Playwright's trace viewer, in version 10 of
// its format: a zip with lines of JSON in trace.trace and trace.network. Until the zip is
// written, everything is in files, so a long recording needs no memory.
package trace

import (
	"bufio"
	"crypto/sha1" //nolint:gosec // it names files, as Playwright does
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/har"
)

const version = 10

// Start describes what is recorded.
type Start struct {
	Browser   string
	Channel   string
	TestID    string // the attribute of GetByTestID
	BaseURL   string
	UserAgent string
	Width     int
	Height    int
	Scale     float64
	Mobile    bool
}

// Recording keeps events in files. It has one part at a time, from Begin to WriteZip or End;
// what comes without one is dropped. The requests are those of all parts. It is safe for
// concurrent use.
type Recording struct {
	Requests *har.Recording

	dir   string
	about Start
	start time.Time

	mu       sync.Mutex
	err      error // the first one of a file: something is missing in the part
	part     *part // nil between two of them
	pictures int   // so far, for their names
	drops    int   // calls of DropPictures
}

// part is what one zip file gets, beside the requests.
type part struct {
	dir    string
	file   *os.File
	events *bufio.Writer
	files  map[string]content // by their name in the zip
	run    map[string]bool    // the calls that have begun in it and have not ended
}

// content says what is in a file, which decides how it is cleaned.
type content int

const (
	text content = iota
	tree         // an aria snapshot
	picture
)

// Before is the start of an action.
type Before struct {
	Call   string   `json:"callId"`
	Time   float64  `json:"startTime"`
	Title  string   `json:"title"`
	Class  string   `json:"class"`
	Method string   `json:"method"`
	Params struct{} `json:"params"`
	Stack  []Place  `json:"stack,omitempty"`
	Page   string   `json:"pageId,omitempty"`
	Parent string   `json:"parentId,omitempty"`
	Group  string   `json:"group,omitempty"`
}

// Place is a line of the program.
type Place struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Function string `json:"function,omitempty"`
}

// Input is where the mouse meets the page.
type Input struct {
	Call  string `json:"callId"`
	Point Point  `json:"point"`
}

// Point is a place in the main viewport.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Log is a line of the log of an action.
type Log struct {
	Call    string  `json:"callId"`
	Time    float64 `json:"time"`
	Message string  `json:"message"`
}

// After is the end of an action.
type After struct {
	Call  string  `json:"callId"`
	Time  float64 `json:"endTime"`
	Error *Error  `json:"error,omitempty"`
}

// Error is why an action, or a script of the page, has failed.
type Error struct {
	Name    string `json:"name"`
	Message string `json:"message"`
	Stack   string `json:"stack,omitempty"`
}

// Console is a message of a script.
type Console struct {
	Time     float64  `json:"time"`
	Page     string   `json:"pageId,omitempty"`
	Kind     string   `json:"messageType"`
	Text     string   `json:"text"`
	Location Location `json:"location"`
}

// Location is a line of a script, counted from 0.
type Location struct {
	URL    string `json:"url"`
	Line   int    `json:"lineNumber"`
	Column int    `json:"columnNumber"`
}

// Event is something that a page does.
type Event struct {
	Time   float64 `json:"time"`
	Class  string  `json:"class"`
	Method string  `json:"method"`
	Params any     `json:"params"`
	Page   string  `json:"pageId,omitempty"`
}

// first is the time of the start. It only has to be more than 0.
const first = 1000

// New starts a recording in a directory of its own, which Remove deletes.
func New(dir string, s Start) (*Recording, error) {
	requests := filepath.Join(dir, "requests")
	err := os.Mkdir(requests, 0o700)
	r := &Recording{dir: dir, about: s, start: time.Now()}
	if err == nil {
		r.Requests, err = har.New(requests, har.Options{Bodies: har.Attach})
	}
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	return r, nil
}

// At returns the time of a moment.
func (r *Recording) At(t time.Time) float64 { return first + har.Millis(t.Sub(r.start)) }

// Begin starts a part, and drops one that nobody has written.
func (r *Recording) Begin(title string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	err := r.end()
	if err != nil {
		return err
	}
	p := &part{files: map[string]content{}, run: map[string]bool{}}
	if p.dir, err = os.MkdirTemp(r.dir, "part-"); err != nil {
		return err
	}
	if p.file, err = os.Create(filepath.Join(p.dir, "events")); err != nil {
		return err
	}
	p.events = bufio.NewWriter(p.file)
	r.part, r.err = p, nil

	type size struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	}
	type options struct {
		BaseURL   string  `json:"baseURL,omitempty"`
		UserAgent string  `json:"userAgent,omitempty"`
		Viewport  size    `json:"viewport"`
		Scale     float64 `json:"deviceScaleFactor,omitempty"`
		Mobile    bool    `json:"isMobile,omitempty"`
	}
	now, s := time.Now(), r.about
	r.write("context-options", struct {
		Version   int     `json:"version"`
		Origin    string  `json:"origin"`
		Browser   string  `json:"browserName"`
		Channel   string  `json:"channel,omitempty"`
		Platform  string  `json:"platform"`
		Maker     string  `json:"playwrightVersion"`
		WallTime  float64 `json:"wallTime"`
		Monotonic float64 `json:"monotonicTime"`
		Title     string  `json:"title,omitempty"`
		TestID    string  `json:"testIdAttributeName"`
		Options   options `json:"options"`
	}{
		version, "library", s.Browser, s.Channel, runtime.GOOS, "saltimbanque", float64(now.UnixMicro()) / 1000, r.At(now), title, s.TestID,
		options{s.BaseURL, s.UserAgent, size{s.Width, s.Height}, s.Scale, s.Mobile},
	})
	return r.err
}

// Recording reports whether a part has begun.
func (r *Recording) Recording() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.part != nil
}

// Has reports whether the call has begun in this part and has not ended.
func (r *Recording) Has(call string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.part != nil && r.part.run[call]
}

func (r *Recording) Before(e Before) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.part != nil {
		r.part.run[e.Call] = true
		r.write("before", e)
	}
}

// ofCall writes something about an action. One that has begun before the part is not in it.
func (r *Recording) ofCall(call, kind string, event any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.part != nil && r.part.run[call] {
		r.write(kind, event)
	}
}

func (r *Recording) Input(e Input) { r.ofCall(e.Call, "input", e) }
func (r *Recording) Log(e Log)     { r.ofCall(e.Call, "log", e) }

func (r *Recording) After(e After) {
	r.ofCall(e.Call, "after", e)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.part != nil {
		delete(r.part.run, e.Call)
	}
}

func (r *Recording) Console(e Console) { r.add("console", e) }
func (r *Recording) Event(e Event)     { r.add("event", e) }

func (r *Recording) add(kind string, event any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.write(kind, event)
}

// write adds a line to the part. Recording.mu is held.
func (r *Recording) write(kind string, event any) {
	if r.part == nil || r.err != nil {
		return
	}
	line, err := json.Marshal(event)
	if err == nil {
		_, err = fmt.Fprintf(r.part.events, `{"type":%q,%s`+"\n", kind, line[1:])
	}
	r.err = err
}

// Frame is a picture of a page while it changes.
type Frame struct {
	Page   string  `json:"pageId"`
	File   string  `json:"file"`
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Time   float64 `json:"timestamp"`
	Drawn  float64 `json:"frameSwapWallTime,omitempty"` // milliseconds since 1970
}

// Film adds a picture as JPEG, unless DropPictures was called since it was taken. drops is
// what Drops gave before. e has no File yet.
func (r *Recording) Film(e Frame, jpeg []byte, drops int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if drops != r.drops {
		return
	}
	r.pictures++
	e.File = fmt.Sprintf("screencast/%s-%d.jpeg", e.Page, r.pictures)
	if r.store(e.File, jpeg, picture) {
		r.write("screencast-frame", e)
	}
}

// The moments of an action at which a snapshot is taken.
const (
	AtStart = "before"
	AtInput = "action"
	AtEnd   = "after"
)

// Shown is a snapshot of a page in a file of its own.
type Shown struct {
	Call  string  `json:"callId"`
	Phase string  `json:"phase"`
	Page  string  `json:"pageId"`
	Time  float64 `json:"timestamp"`
	File  string  `json:"file"`
}

// Picture adds a picture of an action as PNG. drops is that of Film.
func (r *Recording) Picture(e Shown, png []byte, drops int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if drops == r.drops {
		r.shown("screenshot", e, "screenshots/"+e.Call+"-"+e.Phase+".png", png, picture)
	}
}

// Drops counts the calls of DropPictures.
func (r *Recording) Drops() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.drops
}

// Aria adds the accessible content of a page.
func (r *Recording) Aria(e Shown, json []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.shown("aria-snapshot", e, "aria/"+e.Call+"-"+e.Phase+".json", json, tree)
}

// shown adds a file and the event for it. Recording.mu is held.
func (r *Recording) shown(kind string, e Shown, name string, data []byte, is content) {
	if e.File = name; r.store(name, data, is) {
		r.write(kind, e)
	}
}

// DropPictures removes the pictures so far: one of them can show a secret that nobody knew.
func (r *Recording) DropPictures() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drops++
	if r.part == nil {
		return
	}
	for name, is := range r.part.files {
		if is == picture {
			delete(r.part.files, name) // WriteZip then leaves out what names it
			if err := os.Remove(r.part.path(name)); r.err == nil {
				r.err = err
			}
		}
	}
}

// store keeps a file of the part. Recording.mu is held.
func (r *Recording) store(name string, data []byte, is content) bool {
	if r.part == nil || r.err != nil {
		return false
	}
	if _, known := r.part.files[name]; !known {
		r.part.files[name] = is
		r.err = os.WriteFile(r.part.path(name), data, 0o600)
	}
	return r.err == nil
}

// path returns where a file is until the zip is written.
func (p *part) path(name string) string { return filepath.Join(p.dir, digest([]byte(name))) }

func digest(b []byte) string {
	sum := sha1.Sum(b) //nolint:gosec // see the import
	return hex.EncodeToString(sum[:])
}

// End drops the part.
func (r *Recording) End() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.end()
}

func (r *Recording) end() error {
	p := r.part
	if r.part = nil; p == nil {
		return nil
	}
	return p.remove()
}

func (p *part) remove() error { return errors.Join(p.file.Close(), os.RemoveAll(p.dir)) }

// Remove deletes everything.
func (r *Recording) Remove() error {
	return errors.Join(r.End(), r.Requests.Remove(), os.RemoveAll(r.dir))
}
