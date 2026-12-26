package har

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// File answers requests from a recording. The rules are those of Playwright's HarBackend
// (server/harBackend.ts).
type File struct {
	path    string
	entries []entry

	mu    sync.Mutex
	index map[string][]*entry // by method and address, without the secrets
	known int                 // secrets that index was made with
}

// entry has only what playing needs, so that files of other tools can be wrong in the rest.
type entry struct {
	Request struct {
		Method   string  `json:"method"`
		URL      string  `json:"url"`
		Headers  []Pair  `json:"headers"`
		PostData *stored `json:"postData"`
	} `json:"request"`
	Response struct {
		Status  int    `json:"status"`
		Headers []Pair `json:"headers"`
		Content stored `json:"content"`
		Failure string `json:"_failureText"`
	} `json:"response"`
}

type stored struct {
	Size float64 `json:"size"`
	Text *string `json:"text"`
	Stored
}

// Question is a request that wants an answer.
type Question struct {
	Method, URL string
	Headers     http.Header
	Body        []byte
	HasBody     bool // also when nobody knows Body
}

// Answer is what the server has said. Without a Status from 200 to 599, none came.
type Answer struct {
	Method, URL string // of the last request, after the redirects
	Status      int
	Headers     http.Header
	Body        []byte
	Failure     string // of the browser, such as net::ERR_CONNECTION_REFUSED
}

// Secrets are left out of a recording, so a request is compared without them too.
type Secrets struct {
	Count int // so far: there are never less
	Clean func(string) string
}

// Open reads a recording, or a zip that has one.
func Open(path string) (*File, error) {
	f := &File{path: path}
	raw, err := f.read()
	if err != nil {
		return nil, err
	}
	var all struct {
		Log *struct {
			Entries []entry `json:"entries"`
		} `json:"log"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("\uFEFF")), &all); err != nil {
		return nil, fmt.Errorf("%s is no HAR file: %w", path, err)
	}
	if all.Log == nil {
		return nil, fmt.Errorf("%s is no HAR file: it has no log", path)
	}
	f.entries = all.Log.Entries
	return f, nil
}

// IsZip reports whether a recording with this name is an archive.
func IsZip(path string) bool { return strings.EqualFold(filepath.Ext(path), ".zip") }

func (f *File) read() (raw []byte, err error) {
	if !IsZip(f.path) {
		return os.ReadFile(f.path)
	}
	z, err := zip.OpenReader(f.path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, z.Close()) }()
	i := slices.IndexFunc(z.File, func(part *zip.File) bool { return strings.EqualFold(filepath.Ext(part.Name), ".har") })
	if i < 0 {
		return nil, fmt.Errorf("the archive %s has no .har file", f.path)
	}
	from, err := z.File[i].Open()
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, from.Close()) }()
	return io.ReadAll(from)
}

// attached reads a file beside the recording. A name cannot lead out of its directory.
func (f *File) attached(name string) (raw []byte, err error) {
	if !fs.ValidPath(name) {
		return nil, fmt.Errorf("%s names the file %q, which is not beside it", f.path, name)
	}
	if IsZip(f.path) {
		z, err := zip.OpenReader(f.path)
		if err != nil {
			return nil, err
		}
		defer func() { err = errors.Join(err, z.Close()) }()
		return fs.ReadFile(z, name)
	}
	dir, err := os.OpenRoot(filepath.Dir(f.path))
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	return dir.ReadFile(name)
}

// bytes returns a body, and false when the recording does not have it.
func (f *File) bytes(s *stored) (body []byte, known bool, err error) {
	switch {
	case s == nil:
		return nil, false, nil
	case s.File != "":
		body, err = f.attached(s.File)
	case s.Text == nil || s.Comment != "" && *s.Text == "":
		return nil, false, nil
	case s.Encoding == "base64":
		body, err = base64.StdEncoding.DecodeString(*s.Text)
	default:
		body = []byte(*s.Text)
	}
	return body, err == nil, err
}

// Find returns the answer to a request, after its redirects, or nil when there is none.
func (f *File) Find(q Question, secrets Secrets) (*Answer, error) {
	seen := map[*entry]bool{}
	for {
		e, err := f.best(&q, secrets)
		if e == nil || err != nil {
			return nil, err
		}
		if seen[e] {
			return nil, fmt.Errorf("the redirects of %s in %s go round in a circle", q.URL, f.path)
		}
		seen[e] = true
		to := first(e.Response.Headers, "Location")
		if to == "" || !slices.Contains([]int{301, 302, 303, 307, 308}, e.Response.Status) {
			return f.answer(&q, e)
		}
		if err := q.follow(e.Response.Status, to); err != nil {
			return nil, err
		}
	}
}

// follow makes the request that a redirect causes, as browsers do.
func (q *Question) follow(status int, location string) error {
	from, err := url.Parse(q.URL)
	if err != nil {
		return err
	}
	to, err := from.Parse(location)
	if err != nil {
		return err
	}
	if to.Fragment, to.RawFragment = "", ""; to.Path == "" {
		to.Path = "/"
	}
	q.URL = to.String()
	if status <= 302 && q.Method == http.MethodPost || status == 303 && q.Method != http.MethodGet && q.Method != http.MethodHead {
		q.Method, q.Body, q.HasBody = http.MethodGet, nil, false
	}
	return nil
}

func (f *File) answer(q *Question, e *entry) (*Answer, error) {
	a := &Answer{Method: q.Method, URL: q.URL, Status: e.Response.Status, Failure: e.Response.Failure, Headers: http.Header{}}
	if a.Status < 200 || a.Status > 599 {
		return a, nil
	}
	for _, h := range e.Response.Headers {
		if !strings.HasPrefix(h.Name, ":") { // of HTTP/2
			a.Headers.Add(h.Name, h.Value)
		}
	}
	c := &e.Response.Content
	body, known, err := f.bytes(c)
	if err != nil {
		return nil, fmt.Errorf("the content of %s: %w", q.URL, err)
	}
	if !known && (c.Size > 0 || c.Comment != "") {
		reason := c.Comment
		if reason == "" {
			reason = "it was recorded without contents"
		}
		return nil, fmt.Errorf("%s does not have the content of %s: %s", f.path, q.URL, reason)
	}
	a.Body = body
	return a, nil
}

// best returns the entry whose headers are most like those of the request.
func (f *File) best(q *Question, secrets Secrets) (found *entry, err error) {
	most := -1
	for _, e := range f.about(q, secrets) {
		if q.Method == http.MethodPost {
			if same, err := f.sameBody(q, e, secrets.Clean); err != nil || !same {
				if err != nil {
					return nil, fmt.Errorf("the body of a request in %s: %w", f.path, err)
				}
				continue
			}
		}
		n := 0
		for _, h := range e.Request.Headers {
			if slices.ContainsFunc(q.Headers.Values(h.Name), func(v string) bool { return v == h.Value || secrets.Clean(v) == h.Value }) {
				n++
			}
		}
		if n > most {
			found, most = e, n
		}
	}
	return found, nil
}

// about returns the entries with the method and the address of the request.
func (f *File) about(q *Question, secrets Secrets) []*entry {
	key := func(method, address string) string { return method + " " + secrets.Clean(address) }
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.index == nil || f.known != secrets.Count {
		f.index, f.known = map[string][]*entry{}, secrets.Count
		for i := range f.entries {
			e := &f.entries[i]
			k := key(e.Request.Method, e.Request.URL)
			f.index[k] = append(f.index[k], e)
		}
	}
	return f.index[key(q.Method, q.URL)]
}

func (f *File) sameBody(q *Question, e *entry, clean func(string) string) (bool, error) {
	recorded, known, err := f.bytes(e.Request.PostData)
	switch {
	case q.HasBody && q.Body == nil: // the browser has not told it for the recording either
		return !known, err
	case !known:
		return err == nil, err
	}
	if bytes.Equal(recorded, q.Body) {
		return true, nil
	}
	was, is := clean(string(recorded)), clean(string(q.Body))
	if from, to := boundary(first(e.Request.Headers, "Content-Type")), boundary(q.Headers.Get("Content-Type")); from != "" && to != "" {
		was, is = strings.ReplaceAll(was, from, ""), strings.ReplaceAll(is, to, "")
	}
	return was == is, nil
}

var boundaryOf = regexp.MustCompile(`^multipart/form-data;.*boundary=(\S+)`)

// boundary returns the text between the parts of a form, which is another one each time.
func boundary(kind string) string {
	if m := boundaryOf.FindStringSubmatch(kind); m != nil {
		return m[1]
	}
	return ""
}

func first(headers []Pair, name string) string {
	for _, h := range headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}
