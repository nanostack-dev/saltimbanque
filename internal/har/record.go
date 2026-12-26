package har

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // it names files, as Playwright does
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// MainFile is the name of the recording in an archive.
const MainFile = "har.har"

// The places of the contents in a recording.
const (
	Embed  = "embed"  // in the file itself
	Attach = "attach" // each in a file beside it
	Omit   = "omit"
)

// Program is one with its version.
type Program struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Page is a page that requests name.
type Page struct {
	Started string      `json:"startedDateTime"`
	ID      string      `json:"id" clean:"-"`
	Title   string      `json:"title"`
	Timings PageTimings `json:"pageTimings"`
}

// PageTimings count from Started.
type PageTimings struct {
	ContentLoad float64 `json:"onContentLoad"`
	Load        float64 `json:"onLoad"`
}

// Options say what a recording holds.
type Options struct {
	Browser Program // without a name for a client
	Bodies  string  // Embed, Attach or Omit
	Minimal bool    // only what playing needs
}

// Recording keeps entries in files until Write. It is safe for concurrent use.
type Recording struct {
	dir     string
	options Options

	mu      sync.Mutex
	file    *os.File // one line for each entry
	lines   *bufio.Writer
	size    int64
	places  []place
	bodies  map[string]string // the files of contents, with their type
	sockets int               // that have a file of messages
	err     error             // the first one: something is missing
	removed bool
}

type place struct {
	start    time.Time
	at, size int64
}

// Body is what an answer has brought.
type Body struct {
	Bytes   []byte
	Missing string // why there are none
}

// New starts a recording in a directory of its own, which Remove deletes.
func New(dir string, o Options) (*Recording, error) {
	f, err := os.CreateTemp(dir, "entries-")
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	return &Recording{dir: dir, options: o, file: f, lines: bufio.NewWriter(f), bodies: map[string]string{}}, nil
}

// Add writes an entry that started at this time. sent is the body of the request. came is nil
// when the answer cannot have a content.
func (r *Recording) Add(e *Entry, start time.Time, sent []byte, came *Body) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil || r.removed {
		return
	}
	if p := e.Request.PostData; p != nil && p.Comment == "" {
		p.Text, p.Stored = r.store(p.MimeType, sent, isText(sent))
	}
	if c := &e.Response.Content; came != nil && came.Missing != "" {
		c.Comment = came.Missing
	} else if came != nil {
		c.Size = int64(len(came.Bytes))
		if e.Response.BodySize >= 0 {
			saved := max(0, c.Size-e.Response.BodySize)
			c.Compression = &saved
		}
		var text string
		if text, c.Stored = r.store(c.MimeType, came.Bytes, textual.MatchString(c.MimeType) && utf8.Valid(came.Bytes)); c.File == "" && c.Comment == "" {
			c.Text = &text
		}
	}
	r.write(e, start)
}

// write adds the entry to those in the file.
func (r *Recording) write(e *Entry, start time.Time) {
	if r.options.Minimal {
		e.reduce()
	}
	line, err := marshal(e)
	if err == nil {
		_, err = r.lines.Write(line)
	}
	r.places = append(r.places, place{start, r.size, int64(len(line))})
	r.size += int64(len(line))
	r.keep(err)
}

func (r *Recording) keep(err error) {
	if r.err == nil && err != nil {
		r.err = fmt.Errorf("keep the requests: %w", err)
	}
}

// textual has the types that Playwright writes as text (packages/isomorphic/mimeType.ts).
var textual = regexp.MustCompile(`^(text/.*?|application/(json|(x-)?javascript|xml.*?|ecmascript|graphql|x-www-form-urlencoded)|image/svg(\+xml)?|application/.*?(\+json|\+xml))(;\s*charset=.*)?$`)

// isText reports whether the bytes can be nothing but text.
func isText(b []byte) bool { return utf8.Valid(b) && !slices.Contains(b, 0) }

func (r *Recording) store(kind string, body []byte, text bool) (string, Stored) {
	switch {
	case r.options.Bodies == Omit:
		return "", Stored{Comment: "recorded without contents"}
	case r.options.Bodies == Attach:
		name := digest(body)
		if _, known := r.bodies[name]; !known {
			r.bodies[name] = kind
			r.keep(os.WriteFile(filepath.Join(r.dir, name), body, 0o600))
		}
		return "", Stored{File: name}
	case text:
		return string(body), Stored{}
	}
	return base64.StdEncoding.EncodeToString(body), Stored{Encoding: "base64"}
}

func digest(b []byte) string {
	sum := sha1.Sum(b) //nolint:gosec // see the import
	return hex.EncodeToString(sum[:])
}

// reduce leaves out what playing does not need.
func (e *Entry) reduce() {
	e.PageRef, e.ServerIPAddress, e.ServerPort, e.Security, e.Time = "", "", 0, nil, -1
	e.Timings = Timings{-1, -1, -1, -1, -1, -1}
	e.Request.Cookies, e.Response.Cookies = []Cookie{}, []Cookie{}
	e.Request.HeadersSize, e.Request.BodySize = -1, -1
	e.Response.HeadersSize, e.Response.BodySize, e.Response.TransferSize = -1, -1, -1
	e.Response.Content.Size, e.Response.Content.Compression = -1, nil
}

func marshal(v any) ([]byte, error) {
	var out bytes.Buffer
	to := json.NewEncoder(&out)
	to.SetEscapeHTML(false) // people read these files too
	err := to.Encode(v)
	return out.Bytes(), err
}

// Put writes one file of the result.
type Put func(name string, write func(io.Writer) error) error

// Write gives the files to put, one after the other and MainFile last. clean covers the secrets
// in a text; it is nil when there are none.
func (r *Recording) Write(ctx context.Context, pages []Page, clean func(string) string, put Put) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.keep(r.lines.Flush())
	if r.err != nil {
		return r.err
	}
	names, err := r.writeBodies(ctx, "", clean, put)
	if err != nil {
		return err
	}
	return put(MainFile, func(w io.Writer) error {
		out := bufio.NewWriter(w)
		if err := r.writeMain(ctx, out, pages, names, clean); err != nil {
			return err
		}
		return out.Flush()
	})
}

const left = "left out: it is no text, so it could hold a secret"

// writeBodies returns the names that the files have got, in a directory with a slash at its end.
// One that is left out has none.
func (r *Recording) writeBodies(ctx context.Context, dir string, clean func(string) string, put Put) (names map[string]string, err error) {
	names = map[string]string{}
	written := map[string]bool{}
	for _, old := range slices.Sorted(maps.Keys(r.bodies)) {
		body, err := os.ReadFile(filepath.Join(r.dir, old))
		if err != nil {
			return nil, err
		}
		safe := true
		switch {
		case clean == nil:
		case r.bodies[old] == messageLines:
			if body, err = coverLines(body, clean); err != nil {
				return nil, err
			}
		default:
			body, safe = cover(body, clean)
		}
		if ctx.Err() != nil { // what clean has returned since is no text any more
			return nil, ctx.Err()
		}
		if !safe {
			continue
		}
		name := dir + digest(body) + "." + extension(r.bodies[old])
		names[old] = name
		if written[name] {
			continue
		}
		written[name] = true
		if err := put(name, func(w io.Writer) error { _, err := w.Write(body); return err }); err != nil {
			return nil, err
		}
	}
	return names, nil
}

// cover removes the secrets from a content. Pictures and fonts pass as they are. safe is false
// for bytes that nobody can look into.
func cover(b []byte, clean func(string) string) (out []byte, safe bool) {
	if isText(b) {
		return []byte(clean(string(b))), true
	}
	kind := http.DetectContentType(b)
	return b, strings.HasPrefix(kind, "image/") || strings.HasPrefix(kind, "font/")
}

func (r *Recording) writeMain(ctx context.Context, out io.Writer, pages []Page, names map[string]string, clean func(string) string) error {
	type head struct {
		Version string   `json:"version"`
		Creator Program  `json:"creator"`
		Browser *Program `json:"browser,omitempty"`
		Pages   []Page   `json:"pages,omitempty"`
	}
	h := head{Version: "1.2", Creator: Program{"saltimbanque", "1"}}
	if r.options.Browser.Name != "" {
		h.Browser = &r.options.Browser
	}
	if !r.options.Minimal {
		h.Pages = slices.Clone(pages)
	}
	if clean != nil {
		texts(reflect.ValueOf(&h.Pages), clean)
	}
	line, err := marshal(h)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "{\"log\":%s,\"entries\":[\n", bytes.TrimSuffix(line, []byte("}\n"))); err != nil {
		return err
	}
	err = r.entries(ctx, names, clean, func(line []byte, last bool) error {
		if !last {
			line = append(line, ',')
		}
		_, err := out.Write(append(line, '\n'))
		return err
	})
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, "]}}\n")
	return err
}

// entries gives each entry to write as one line, in the order in which the requests started.
func (r *Recording) entries(ctx context.Context, names map[string]string, clean func(string) string, write func(line []byte, last bool) error) error {
	slices.SortStableFunc(r.places, func(a, b place) int { return a.start.Compare(b.start) })
	for i, p := range r.places {
		line := make([]byte, p.size)
		_, err := r.file.ReadAt(line, p.at)
		if err == nil && (clean != nil || r.options.Bodies == Attach) {
			line, err = finish(line, names, clean)
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			err = write(bytes.TrimSuffix(line, []byte("\n")), i == len(r.places)-1)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// finish gives the files of an entry their names, and covers the secrets in its texts.
func finish(line []byte, names map[string]string, clean func(string) string) ([]byte, error) {
	var e Entry
	if err := json.Unmarshal(line, &e); err != nil {
		return nil, err
	}
	name := func(s *Stored) {
		if s.File == "" {
			return
		}
		if s.File = names[s.File]; s.File == "" {
			s.Comment = left
		}
	}
	name(&e.Response.Content.Stored)
	if p := e.Request.PostData; p != nil {
		name(&p.Stored)
		if clean != nil {
			p.Text = p.cover(p.Text, clean)
		}
	}
	if clean != nil {
		if c := &e.Response.Content; c.Text != nil {
			*c.Text = c.cover(*c.Text, clean)
		}
		for i := range e.Messages {
			e.Messages[i].cover(clean)
		}
		texts(reflect.ValueOf(&e), clean)
	}
	return marshal(&e)
}

// cover is for a text in base64: the others are cleaned with the rest of the entry.
func (s *Stored) cover(text string, clean func(string) string) string {
	if s.Encoding == "" {
		return text
	}
	body, err := base64.StdEncoding.DecodeString(text)
	if body, safe := cover(body, clean); err == nil && safe {
		return base64.StdEncoding.EncodeToString(body)
	}
	s.Encoding, s.Comment = "", left
	return ""
}

// texts passes each text of a value through clean.
func texts(v reflect.Value, clean func(string) string) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			texts(v.Elem(), clean)
		}
	case reflect.Slice:
		for i := range v.Len() {
			texts(v.Index(i), clean)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).Tag.Get("clean") != "-" { // a name of ours, which a short secret would break
				texts(v.Field(i), clean)
			}
		}
	case reflect.String:
		v.SetString(clean(v.String()))
	default:
	}
}

// extensions are those of the types that pages load.
var extensions = map[string]string{
	messageLines: "jsonl",
	"text/html":  "html", "text/css": "css", "text/plain": "txt", "text/csv": "csv", "text/xml": "xml", "text/markdown": "md",
	"text/javascript": "js", "application/javascript": "js", "application/x-javascript": "js",
	"application/json": "json", "application/xml": "xml", "application/pdf": "pdf", "application/wasm": "wasm", "application/zip": "zip",
	"application/manifest+json": "webmanifest", "application/xhtml+xml": "xhtml",
	"image/png": "png", "image/jpeg": "jpeg", "image/gif": "gif", "image/webp": "webp", "image/avif": "avif", "image/svg+xml": "svg",
	"image/x-icon": "ico", "image/vnd.microsoft.icon": "ico", "font/woff": "woff", "font/woff2": "woff2", "font/ttf": "ttf", "font/otf": "otf",
	"audio/mpeg": "mp3", "audio/wav": "wav", "audio/ogg": "oga", "video/mp4": "mp4", "video/webm": "webm", "video/ogg": "ogv",
}

func extension(kind string) string {
	name, _, _ := strings.Cut(kind, ";")
	if e := extensions[strings.ToLower(strings.TrimSpace(name))]; e != "" {
		return e
	}
	return "dat"
}

// Remove closes the file and deletes everything.
func (r *Recording) Remove() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.removed {
		return nil
	}
	r.removed = true
	return errors.Join(r.file.Close(), os.RemoveAll(r.dir))
}
