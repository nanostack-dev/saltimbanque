package steps

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/glob"
	"gopkg.in/yaml.v3"
)

// Mocks answer requests without the server, and responds waits for an answer.

// Mock is what the requests to an address get in place of the answer of the server. A mock
// is data: one with a content never answers a request for a document or a script. A Mock with
// a Delay alone sends the request to the server, later.
type Mock struct {
	URL    string `json:"url"`              // a pattern such as **/api/cart, or /api/cart for base_url
	Method string `json:"method,omitempty"` // every method when empty

	Status      int               `json:"status,omitempty"` // 200 when 0
	ContentType string            `json:"content_type,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	JSON        json.RawMessage   `json:"json,omitempty"`
	Body        *string           `json:"body,omitempty"`

	Abort bool     `json:"abort,omitempty"` // the request fails, as without a network
	Times int      `json:"times,omitempty"` // how many requests it answers; all when 0
	Delay Duration `json:"delay,omitempty"`
}

// Response is an answer that a step waits for.
type Response struct {
	URL    string `json:"url"` // a pattern such as **/api/cart, or /api/cart for base_url
	Method string `json:"method,omitempty"`
	Status int    `json:"status,omitempty"` // every status when 0
}

// Duration is a time, written 2s or 500ms.
type Duration time.Duration

func (d Duration) String() string { return time.Duration(d).String() }

const (
	maxDelay   = 20 * time.Second // a request may wait for its answer as long as an action, 30 s
	maxTimes   = 100000
	maxAnswers = 16   // on their way to the browser at once: each holds its content several times
	maxJSONKey = 1000 // YAML has no longer keys in one line
)

var methods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}

var mockKeys = []field[Mock]{
	addressPatternKey("url", "Address of the requests: a pattern such as **/api/cart, or /api/cart for base_url.", func(m *Mock) *string { return &m.URL }),
	str("method", "Method of the requests. The default is every method.", func(m *Mock) *string { return &m.Method }).withEnum(methods...),
	number("status", "Status of the answer. The default is 200.", func(m *Mock) *int { return &m.Status }).withRange(200, 599),
	{
		name: "json", doc: "Content of the answer, as JSON.", schema: object{}, templates: true,
		set:     func(d *decoder, n *yaml.Node, path string, m *Mock) { m.JSON = d.json(n, path) },
		get:     func(m *Mock) any { return unlessNoJSON(m.JSON) },
		rewrite: func(r *rewriter, m *Mock) { r.json(&m.JSON) },
		check:   func(v *validator, path string, m *Mock) { v.json(path, m.JSON) },
	},
	optionalStr("body", "Content of the answer, as text.", func(m *Mock) **string { return &m.Body }).withTemplates(),
	str("content_type", "Type of the answer. The default is application/json for json, text/plain for body.", func(m *Mock) *string { return &m.ContentType }).withCheck(checkContentType),
	{
		name: "headers", doc: "Headers of the answer.", templates: true,
		schema:  object{"type": "object", "additionalProperties": anyScalar, "minProperties": 1},
		set:     func(d *decoder, n *yaml.Node, path string, m *Mock) { m.Headers = d.headers(n, path) },
		get:     func(m *Mock) any { return unlessNoHeaders(m.Headers) },
		rewrite: func(r *rewriter, m *Mock) { r.headers(&m.Headers) },
		check:   func(v *validator, path string, m *Mock) { v.headers(path, m.Headers) },
	},
	flag("abort", "The request fails, as it does without a network.", func(m *Mock) *bool { return &m.Abort }),
	number("times", "How many requests it answers. The default is all.", func(m *Mock) *int { return &m.Times }).withRange(1, maxTimes),
	{
		name: "delay", doc: "How long the request waits, such as 2s. Without an answer it then goes to the server.",
		schema: object{"type": "string", "pattern": delayPattern},
		set:    func(d *decoder, n *yaml.Node, path string, m *Mock) { m.Delay = d.duration(n, path) },
		get:    func(m *Mock) any { return unlessZero(m.Delay) },
		check: func(v *validator, path string, m *Mock) {
			if m.Delay < Duration(time.Millisecond) || m.Delay > Duration(maxDelay) {
				v.report(path, "a delay goes from 1ms to %s, not %s", maxDelay, m.Delay)
			}
		},
	},
}

var responseKeys = []field[Response]{
	addressPatternKey("url", "Address of the request: a pattern such as **/api/cart, or /api/cart for base_url.", func(w *Response) *string { return &w.URL }),
	str("method", "Method of the request. The default is every method.", func(w *Response) *string { return &w.Method }).withEnum(methods...),
	number("status", "Status of the answer. The default is every status.", func(w *Response) *int { return &w.Status }).withRange(100, 599),
}

var mockKeyByName, responseKeyByName = index(mockKeys), index(responseKeys)

var mocksFields = []field[Script]{{
	name: "mocks", doc: "Answers for requests, in place of the server. The last one that fits counts.", templates: true,
	schema: object{"type": "array", "minItems": 1, "maxItems": maxItems, "items": ref("mock")},
	set:    func(d *decoder, n *yaml.Node, path string, s *Script) { s.Mocks = d.mocks(n, path) },
	get: func(s *Script) any {
		if len(s.Mocks) == 0 {
			return nil
		}
		return mockList(s.Mocks)
	},
	rewrite: func(r *rewriter, s *Script) {
		s.Mocks = slices.Clone(s.Mocks)
		for i := range s.Mocks {
			rewriteAll(r, mockKeys, &s.Mocks[i])
		}
	},
	check: func(v *validator, path string, s *Script) {
		if len(s.Mocks) > maxItems {
			v.report(path, "%s", tooMany(len(s.Mocks)))
			return
		}
		for i := range s.Mocks {
			if v.full() {
				return
			}
			v.mock(fmt.Sprintf("%s[%d]", path, i), &s.Mocks[i])
		}
	},
}}

var mockFields = []field[Step]{
	{
		name: "mock", doc: "Answer requests in place of the server, from this step on.", schema: ref("mock"), templates: true,
		set: func(d *decoder, n *yaml.Node, path string, s *Step) { s.Mock = d.mock(n, path) },
		get: func(s *Step) any { return unlessNil(s.Mock) },
		rewrite: func(r *rewriter, s *Step) {
			if s.Mock != nil {
				m := *s.Mock
				rewriteAll(r, mockKeys, &m)
				s.Mock = &m
			}
		},
		check: func(v *validator, path string, s *Step) { v.mock(path, s.Mock) },
	},
	{
		name: "responds", doc: "The step causes this answer of the server, and waits for it.", schema: ref("response"), templates: true,
		set: func(d *decoder, n *yaml.Node, path string, s *Step) { s.Responds = d.response(n, path) },
		get: func(s *Step) any { return unlessNil(s.Responds) },
		rewrite: func(r *rewriter, s *Step) {
			if s.Responds != nil {
				w := *s.Responds
				rewriteAll(r, responseKeys, &w)
				s.Responds = &w
			}
		},
		check: func(v *validator, path string, s *Step) {
			v.fields(setFields(responseKeys, s.Responds), path)
			v.needsURL(path, s.Responds.URL)
		},
	},
}

var mockVerbs = []verbSpec{{
	name: SetMock, options: []string{"timeout_ms", "name"}, looks: true,
	do: func(r *runner, ctx context.Context, _ page, a *action) error { return r.mock(ctx, a.Mock) },
}}

func rewriteAll[T any](r *rewriter, fields []field[T], v *T) {
	for _, f := range fields {
		if f.templates {
			f.rewrite(r, v)
		}
	}
}

func addressPatternKey[T any](name, doc string, at func(*T) *string) field[T] {
	f := str(name, doc, at).withTemplates().withCheck(func(v *validator, path string, from *T) { v.glob(path, *at(from)) })
	f.rewrite = func(r *rewriter, v *T) { r.glob(at(v)) }
	return f
}

// Reading.

var mockWords = map[string]string{
	"address": "url", "path": "url", "pattern": "url", "route": "url", "verb": "method",
	"code": "status", "statuscode": "status", "response": "json|body", "text": "body", "content": "body", "data": "json",
	"type": "content_type", "mimetype": "content_type", "header": "headers", "fail": "abort", "block": "abort", "error": "abort",
	"count": "times", "wait": "delay", "sleep": "delay", "latency": "delay", "delayms": "delay",
	"file": "there is no file here: write the content in json or body",
}

func (d *decoder) mocks(n *yaml.Node, path string) []Mock {
	broken := []Mock{{URL: "?", Abort: true}}
	switch {
	case n.Kind != yaml.SequenceNode:
		d.fail(n, path, `mocks is a list: start each mock with "- "`)
		return broken
	case len(n.Content) == 0:
		d.fail(n, path, "the list is empty")
		return broken
	case len(n.Content) > maxItems:
		d.fail(n, path, "%s", tooMany(len(n.Content)))
		return broken
	}
	out := make([]Mock, 0, len(n.Content))
	for i, item := range n.Content {
		if d.full() {
			break
		}
		child := fmt.Sprintf("%s[%d]", path, i)
		d.at(item, child)
		out = append(out, *d.mock(item, child))
	}
	return out
}

func (d *decoder) mock(n *yaml.Node, path string) *Mock {
	m := &Mock{}
	d.mapping(n, path, vocabulary{what: "key", known: names(mockKeys), words: mockWords}, func(key string, value *yaml.Node, path string) {
		mockKeyByName[key].set(d, value, path, m)
	})
	return m
}

func (d *decoder) response(n *yaml.Node, path string) *Response {
	w := &Response{}
	d.mapping(n, path, vocabulary{what: "key", known: names(responseKeys), words: mockWords}, func(key string, value *yaml.Node, path string) {
		responseKeyByName[key].set(d, value, path, w)
	})
	return w
}

func (d *decoder) headers(n *yaml.Node, path string) map[string]string {
	if n.Kind != yaml.MappingNode || len(n.Content) == 0 {
		d.fail(n, path, "want names and values, such as {X-Total: 3}")
		return nil
	}
	out := map[string]string{}
	for i := 0; i+1 < len(n.Content) && !d.full(); i += 2 {
		name := n.Content[i].Value
		child := path + "." + name
		d.at(n.Content[i+1], child)
		d.keys[child] = position{n.Content[i].Line, n.Content[i].Column}
		if _, twice := out[name]; twice {
			d.fail(n.Content[i], child, "%s is written twice", quote(name))
			continue
		}
		out[name], _ = d.text(n.Content[i+1], child)
	}
	return out
}

const delayPattern = `^([0-9]+(\.[0-9]+)?(ms|s|m))+$`

var delayText = regexp.MustCompile(delayPattern)

func (d *decoder) duration(n *yaml.Node, path string) Duration {
	s, ok := d.scalar(n, path)
	if !ok {
		return Duration(time.Second)
	}
	t, err := time.ParseDuration(s)
	if err != nil || !delayText.MatchString(s) {
		d.fail(n, path, "%s is not a time: write a number and its unit, such as 2s or 500ms", quote(s))
		return Duration(time.Second)
	}
	return Duration(t)
}

// json returns the value as JSON, in one line. The keys keep their order.
func (d *decoder) json(n *yaml.Node, path string) json.RawMessage {
	var b bytes.Buffer
	before := len(d.failed)
	if d.writeJSON(&b, n, path); len(d.failed) > before {
		d.failed[path] = true
		return json.RawMessage("null")
	}
	return b.Bytes()
}

var jsonNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

func (d *decoder) writeJSON(b *bytes.Buffer, n *yaml.Node, path string) {
	switch {
	case n.Kind == yaml.MappingNode:
		d.writeObject(b, n, path)
	case n.Kind == yaml.SequenceNode:
		b.WriteByte('[')
		for i, item := range n.Content {
			if i > 0 {
				b.WriteString(", ")
			}
			d.writeJSON(b, item, fmt.Sprintf("%s[%d]", path, i))
		}
		b.WriteByte(']')
	case isEmpty(n) && !glued(n.LineComment):
		d.fail(n, path, `the value is missing: write null, or "" for an empty text`)
	case n.Style == 0 && slices.Contains([]string{"!!null", "!!bool"}, n.Tag) && !glued(n.LineComment):
		b.WriteString(strings.Replace(strings.ToLower(n.Value), "~", "null", 1))
	case n.Style == 0 && (slices.Contains([]string{"!!int", "!!float"}, n.Tag) || jsonNumber.MatchString(n.Value)) && !glued(n.LineComment):
		if _, err := strconv.ParseFloat(n.Value, 64); err != nil || !jsonNumber.MatchString(n.Value) {
			d.fail(n, path, "%s is not a number in JSON: for a text, quote it: %s", n.Value, quote(n.Value))
			return
		}
		b.WriteString(n.Value)
	default:
		s, _ := d.text(n, path)
		d.writeText(b, n, path, s)
	}
}

func (d *decoder) writeObject(b *bytes.Buffer, n *yaml.Node, path string) {
	seen := map[string]bool{}
	b.WriteByte('{')
	for i := 0; i+1 < len(n.Content); i += 2 {
		key := n.Content[i]
		switch {
		case key.Kind != yaml.ScalarNode:
			d.fail(n, path, "%s", notText(n))
			return
		case seen[key.Value]:
			d.fail(key, path, "%s is written twice", quote(key.Value))
			return
		case len(key.Value) > maxJSONKey:
			d.fail(key, path, "a key has at most %d bytes", maxJSONKey)
			return
		}
		seen[key.Value] = true
		if i > 0 {
			b.WriteString(", ")
		}
		d.writeText(b, key, path, key.Value)
		b.WriteString(": ")
		d.writeJSON(b, n.Content[i+1], path+"."+key.Value)
	}
	b.WriteByte('}')
}

func (d *decoder) writeText(b *bytes.Buffer, n *yaml.Node, path, s string) {
	if !utf8.ValidString(s) {
		d.fail(n, path, "the text is not valid UTF-8")
	}
	b.WriteString(quote(s))
}

// UnmarshalJSON reads an object with the keys of mock.
func (m *Mock) UnmarshalJSON(data []byte) error {
	return readJSON(data, func(d *decoder, n *yaml.Node) { *m = *d.mock(n, "") })
}

// UnmarshalJSON reads an object with the keys of responds.
func (w *Response) UnmarshalJSON(data []byte) error {
	return readJSON(data, func(d *decoder, n *yaml.Node) { *w = *d.response(n, "") })
}

// MarshalJSON writes "2s".
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

// UnmarshalJSON reads "2s".
func (d *Duration) UnmarshalJSON(data []byte) error {
	return readJSON(data, func(from *decoder, n *yaml.Node) { *d = from.duration(n, "") })
}

// Writing.

func (d Duration) flow() string { return d.String() }

func (m *Mock) flow() string { return flowFields(mockKeys, m) }

// String names the requests in reports.
func (m *Mock) String() string { return strings.TrimSpace(m.Method + " " + m.URL) }

func (w *Response) flow() string { return flowFields(responseKeys, w) }

func (w *Response) String() string { return strings.TrimSpace(w.Method + " " + w.URL) }

type mockList []Mock

func (l mockList) flow() string {
	var b strings.Builder
	for i := range l {
		b.WriteString("\n  - " + l[i].flow())
	}
	return b.String()
}

// jsonValue is JSON on its way to YAML, which has the same form for it.
type jsonValue json.RawMessage

func unlessNoJSON(data json.RawMessage) any {
	if len(data) == 0 {
		return nil
	}
	return jsonValue(data)
}

func (j jsonValue) flow() string {
	n := readJSONValue(json.RawMessage(j))
	return string(newDecoder().json(n, ""))
}

// readJSONValue is parseJSON for any value.
func readJSONValue(data json.RawMessage) *yaml.Node { return newJSONReader(data).node() }

type headerValues map[string]string

func unlessNoHeaders(h map[string]string) any {
	if len(h) == 0 {
		return nil
	}
	return headerValues(h)
}

func (h headerValues) flow() string {
	var pairs []string
	for _, name := range slices.Sorted(maps.Keys(h)) {
		pairs = append(pairs, flowValue(name)+": "+flowValue(h[name]))
	}
	return "{" + strings.Join(pairs, ", ") + "}"
}

// Checking.

func (v *validator) mock(path string, m *Mock) {
	v.fields(setFields(mockKeys, m), path)
	v.needsURL(path, m.URL)
	if v.partial[path] {
		return
	}
	switch {
	case m.Abort && m.answers():
		v.report(path, "a mock with abort gives no answer: remove abort, or status, json, body, content_type and headers")
	case len(m.JSON) > 0 && m.Body != nil:
		v.report(path, "a mock has one content: json or body")
	case m.ContentType != "" && len(m.JSON) == 0 && m.Body == nil:
		v.report(path, "content_type needs a content: add json or body")
	case !m.Abort && !m.answers() && m.Delay == 0:
		v.report(path, "a mock needs what the request gets: status, json or body, or abort: true, or a delay")
	}
}

// answers tells whether the mock has an answer of its own.
func (m *Mock) answers() bool {
	return m.Status != 0 || len(m.JSON) > 0 || m.Body != nil || m.ContentType != "" || len(m.Headers) > 0
}

func (v *validator) needsURL(path, address string) {
	if address == "" && !v.partial[path] && !v.failed[path] {
		v.report(path, "the url is missing: write a pattern such as **/api/cart")
	}
}

func (v *validator) glob(path, pattern string) {
	plain, err := expand(pattern, func(string) (string, error) { return "x", nil })
	if err != nil || strings.HasPrefix(pattern, "{{") {
		return // v.templates reports it, or it is known only later
	}
	base := v.base
	if hasTemplate(base) || checkBase(base) != nil && base != "" {
		base = "http://base.example"
	}
	if _, err := requestPattern(base, plain); err != nil {
		v.report(path, "%s", err)
	}
}

// requestPattern completes an address pattern and checks it.
func requestPattern(base, pattern string) (string, error) {
	switch {
	case strings.HasPrefix(pattern, "/") && base == "":
		return "", fmt.Errorf("%s is a relative address: set base_url at the top of the file, or start with **/", quote(pattern))
	case strings.HasPrefix(pattern, "/"):
		pattern = strings.TrimRight(base, "/") + pattern
	case !strings.HasPrefix(pattern, "*") && !strings.HasPrefix(pattern, "http://") && !strings.HasPrefix(pattern, "https://"):
		return "", fmt.Errorf("%s matches no address: start with **/, with / or with https://", quote(pattern))
	}
	_, err := glob.Compile("", pattern)
	return pattern, err
}

func (v *validator) json(path string, data json.RawMessage) {
	if v.failed[path] {
		return
	}
	if !json.Valid(data) {
		v.report(path, "this is not JSON")
		return
	}
	d := newDecoder()
	if d.json(readJSONValue(data), ""); len(d.problems) > 0 { // only what a Go program can write
		v.report(path, "%s", d.problems[0].Message)
		return
	}
	texts(readJSONValue(data), func(s *string) { v.templates(path, *s) })
}

// texts calls fn for each text of a JSON value, without the keys.
func texts(n *yaml.Node, fn func(*string)) {
	switch {
	case n.Kind == yaml.ScalarNode && n.Tag == "!!str":
		fn(&n.Value)
	case n.Kind == yaml.SequenceNode:
		for _, item := range n.Content {
			texts(item, fn)
		}
	case n.Kind == yaml.MappingNode:
		for i := 1; i < len(n.Content); i += 2 {
			texts(n.Content[i], fn)
		}
	}
}

// codeTypes are contents that a browser runs. A mock is data: a file must not bring a script
// into the page of somebody, and no run may pass on a page that is not the real one.
var codeTypes = []string{"html", "svg", "javascript", "ecmascript", "jscript", "livescript", "wasm", "xslt", "x-mixed-replace"}

func checkContentType(v *validator, path string, m *Mock) {
	kind, _, err := mime.ParseMediaType(m.ContentType)
	switch {
	case err != nil || !strings.Contains(kind, "/"):
		v.report(path, "%s is not a content type: write one such as text/csv", quote(m.ContentType))
	case slices.ContainsFunc(codeTypes, func(s string) bool { return strings.Contains(kind, s) }):
		v.report(path, "a mock cannot be a page or a script: %s is for the server alone", kind)
	}
}

var headerName = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")

func (v *validator) headers(path string, list map[string]string) {
	for _, name := range slices.Sorted(maps.Keys(list)) {
		child := path + "." + name
		switch {
		case !headerName.MatchString(name):
			v.reportKey(child, "%s is not the name of a header", quote(name))
		case strings.EqualFold(name, "Content-Type"):
			v.reportKey(child, "write content_type beside headers, not in them")
		case strings.EqualFold(name, "Content-Length"), strings.EqualFold(name, "Content-Encoding"), strings.EqualFold(name, "Transfer-Encoding"):
			v.reportKey(child, "the content of the mock decides about %s: remove it", name)
		case !v.failed[child]:
			v.templates(child, list[name])
		}
	}
}

// Templates.

// glob fills in a pattern: the signs of a value mean themselves.
func (r *rewriter) glob(s *string) {
	if r.err != nil {
		return
	}
	text, err := expand(*s, func(name string) (string, error) {
		value, err := r.fn("{{"+name+"}}", false)
		if err == nil && value == "" {
			err = fmt.Errorf("{{%s}} is empty", name)
		}
		return glob.Quote(value), err
	})
	if err != nil {
		r.err = err
		return
	}
	*s = text
}

func (r *rewriter) json(data *json.RawMessage) {
	if len(*data) == 0 || r.err != nil {
		return
	}
	n := readJSONValue(*data)
	texts(n, func(s *string) {
		p := s
		if r.pointer(&p); r.err == nil {
			*s = *p
		}
	})
	*data = newDecoder().json(n, "")
}

func (r *rewriter) headers(list *map[string]string) {
	filled := maps.Clone(*list)
	for _, name := range slices.Sorted(maps.Keys(filled)) {
		value := filled[name]
		p := &value
		if r.pointer(&p); r.err != nil {
			return
		}
		filled[name] = *p
	}
	*list = filled
}

// Running.

// heldRequest is a request that waits for a mock.
type heldRequest interface {
	method() string
	address() string
	// asksFor returns the kind of thing that the page wants, such as "fetch" or "script", or
	// "" when nobody can tell.
	asksFor() string
	fulfill(ctx context.Context, reply saltimbanque.Reply) error
	// next leaves the request to an older mock, or else to the server.
	next(ctx context.Context) error
	abort(ctx context.Context) error
}

// dataKinds are the requests that a mock with a content may answer. Everything else can
// become a document or a script, such as "other", which importScripts sends.
var dataKinds = []string{"fetch", "xhr", "eventsource", "image", "stylesheet", "font", "media", "texttrack", "manifest", "ping"}

// mock answers requests of all pages from now until the end of the run.
func (r *runner) mock(ctx context.Context, m *Mock) error {
	pattern, err := requestPattern(r.script.BaseURL, m.URL)
	if err != nil {
		return err
	}
	reply, err := m.reply()
	if err != nil {
		return err
	}
	var used atomic.Int64
	stop, err := r.root.intercept(ctx, pattern, func(ctx context.Context, q heldRequest) error {
		if _, ok := r.delayed.Load(q); ok {
			return q.next(ctx)
		}
		if m.Method != "" && m.Method != q.method() {
			return q.next(ctx)
		}
		if m.answers() && !slices.Contains(dataKinds, q.asksFor()) {
			r.noteRequest(m, q)
			return q.next(ctx)
		}
		if m.Times > 0 && used.Add(1) > int64(m.Times) {
			return q.next(ctx)
		}
		if m.Delay > 0 {
			select {
			case <-time.After(time.Duration(m.Delay)):
			case <-r.over: // the run ends, and nobody waits for this answer
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		switch {
		case m.Abort:
			return q.abort(ctx)
		case m.answers():
			select {
			case r.answering <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
			defer func() { <-r.answering }()
			return q.fulfill(ctx, reply)
		}
		r.delayed.Store(q, nil)
		return q.next(ctx) // not Continue: the program can have a route of its own
	})
	if err != nil {
		return err
	}
	r.stops = append(r.stops, stop)
	return nil
}

func (m *Mock) reply() (saltimbanque.Reply, error) {
	out := saltimbanque.Reply{Status: m.Status, ContentType: m.ContentType, Headers: http.Header{}}
	for name, value := range m.Headers {
		if strings.ContainsAny(value, "\r\n\x00") {
			return out, fmt.Errorf("the header %s holds a line break", name)
		}
		out.Headers.Set(name, value)
	}
	switch {
	case len(m.JSON) > 0:
		out.Body = m.JSON
		out.ContentType = cmp.Or(m.ContentType, "application/json")
	case m.Body != nil:
		out.Body = []byte(*m.Body)
		out.ContentType = cmp.Or(m.ContentType, "text/plain; charset=utf-8")
	}
	return out, nil
}

// noteRequest runs on a goroutine of the engine and must not block.
func (r *runner) noteRequest(m *Mock, q heldRequest) {
	what := "this " + q.asksFor()
	if q.asksFor() == "" {
		what = "this request of a service worker, which may be for a script"
	}
	text := fmt.Sprintf("the mock %s has data, so it does not answer %s, which went to the server: %s", quote(m.String()), what, q.address())
	r.mu.Lock()
	defer r.mu.Unlock()
	same := func(n note) bool { return n.about == m && n.step == r.cause }
	switch {
	case slices.ContainsFunc(r.notes, same): // one for each step is enough
	case len(r.notes) == maxKept:
		r.leftRefused++
	default:
		r.notes = append(r.notes, note{r.cause, m, r.short(text, maxReason)})
	}
}

// note is a warning for a step, from a mock.
type note struct {
	step  int
	about *Mock
	text  string
}

// tellNotes turns the notes into warnings.
func (r *runner) tellNotes() {
	r.mu.Lock()
	notes := r.notes
	r.notes = nil
	r.mu.Unlock()
	for _, n := range notes {
		r.warn(&r.result.Steps[n.step], n.text)
	}
}

// startMocks adds those at the top of the file.
func (r *runner) startMocks(ctx context.Context) error {
	for i := range r.script.Mocks {
		if err := r.mock(ctx, &r.script.Mocks[i]); err != nil {
			return Problems{{Path: fmt.Sprintf("mocks[%d]", i), Message: r.short(err.Error(), maxReason)}}
		}
	}
	return nil
}

// expecting returns an action that also waits for the answer that the step names.
func (r *runner) expecting(p page, a *action, act func(context.Context) error) func(context.Context) error {
	want := a.Responds
	if want == nil {
		return act
	}
	return func(ctx context.Context) error {
		pattern, err := requestPattern(r.script.BaseURL, want.URL)
		if err != nil {
			return err
		}
		done := false
		var other atomic.Pointer[string] // the answer that came last and does not fit
		err = p.responds(ctx, pattern, func(method string, status int, address string) bool {
			if want.Method != "" && method != want.Method {
				return false
			}
			if want.Status != 0 && status != want.Status {
				text := fmt.Sprintf("%s %s got status %d, expected %d", method, address, status, want.Status)
				other.Store(&text)
				return false
			}
			return true
		}, func(ctx context.Context) error {
			err := act(ctx)
			done = err == nil
			return err
		})
		if err != nil && done && errors.Is(err, saltimbanque.ErrExpectation) {
			reason := "no answer came for " + want.String()
			if text := other.Load(); text != nil {
				reason = *text
			}
			return &saltimbanque.Error{Op: string(a.Verb()), Kind: saltimbanque.ErrExpectation, Reason: reason, URL: p.address(), Err: ctx.Err()}
		}
		return err
	}
}
