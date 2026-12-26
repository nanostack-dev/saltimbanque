package trace

import (
	"context"
	"encoding/json"
	"slices"
)

const snapshotKind = "frame-snapshot"

// Snapshot is the document of a frame at one moment of an action.
type Snapshot struct {
	Call      string          `json:"callId"`
	Phase     string          `json:"phase"`
	Page      string          `json:"pageId"`
	Frame     string          `json:"frameId"`
	Main      bool            `json:"isMainFrame"`
	URL       string          `json:"frameUrl"`
	Time      float64         `json:"timestamp"`
	WallTime  float64         `json:"wallTime"`
	Took      float64         `json:"collectionTime"`
	Doctype   string          `json:"doctype,omitempty"`
	HTML      json.RawMessage `json:"html"`
	Viewport  json.RawMessage `json:"viewport"`
	Overrides []Override      `json:"resourceOverrides"`
}

// Override is a style sheet that a script has changed. CSS is its text, or it is the one of a
// number of snapshots ago.
type Override struct {
	URL  string `json:"url"`
	File string `json:"file,omitempty"`
	Ago  int    `json:"ref,omitempty"`
	CSS  string `json:"-"`
}

// DOM adds a snapshot. Those of one frame come in the order in which they were taken.
func (r *Recording) DOM(e Snapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range e.Overrides {
		if o := &e.Overrides[i]; o.Ago == 0 {
			o.File = "resources/" + digest([]byte(o.CSS)) + ".css"
			r.store(o.File, []byte(o.CSS), text)
		}
	}
	r.write(snapshotKind, struct {
		Snapshot Snapshot `json:"snapshot"`
	}{e})
}

// A document is a tree of JSON: a text, or a list with the name of an element, its attributes
// and what is in it. In place of a part that has not changed stands [[ago, number]]: the node
// with this number of so many snapshots ago. The nodes that are written out are counted from 0,
// what is inside before what is around it.

// node is one of these.
type node struct {
	text   string            // of a text
	fields map[string]string // what is in a field, by the name of the attribute
	inside []*node           // also of earlier snapshots
	style  bool              // its text is no text of the page

	hidden bool // the text, or all that is in the field, has a part of a secret
}

// inFields are the attributes that hold what somebody has typed. A page can keep it in value
// as well.
var inFields = []string{"__playwright_value_", "value"}

// what returns the text of the node, or that of a field.
func (n *node) what(name string) string {
	if name == "" {
		return n.text
	}
	return n.fields[name]
}

// documents finds the secrets in the snapshots of a part. A page can cut one in pieces: a code
// with a field for each digit, or a text with an element in the middle. So the texts are read
// one after the other, and each one that takes part in a secret goes away where it stands.
type documents struct {
	clean  Cleaner
	frames map[string]*history
}

// history has the snapshots of a frame.
type history struct {
	nodes   [][]*node
	broken  map[int]bool       // the page has changed what takes them: an empty document takes their place
	last    map[string][]*node // the texts of the last one, by the name of the field
	written int                // how many of them write has returned
}

type snapshotLine struct {
	Type     string         `json:"type"`
	Snapshot map[string]any `json:"snapshot"`
}

// mostNodes is how large a snapshot can be. A page could make a small one that refers to the
// same part again and again.
const mostNodes = 2_000_000

// read looks at one snapshot.
func (d *documents) read(ctx context.Context, line []byte) error {
	var e snapshotLine
	if err := decode(line, &e); err != nil {
		return err
	}
	if d.frames == nil {
		d.frames = map[string]*history{}
	}
	frame, _ := e.Snapshot["frameId"].(string)
	h := d.frames[frame]
	if h == nil {
		h = &history{broken: map[int]bool{}, last: map[string][]*node{}}
		d.frames[frame] = h
	}
	h.nodes = append(h.nodes, nil)
	root := h.build(e.Snapshot["html"])
	texts := map[string][]*node{}
	left := mostNodes
	var walk func(*node)
	walk = func(n *node) {
		if left--; n.style || left < 0 {
			return
		}
		if n.text != "" {
			texts[""] = append(texts[""], n)
		}
		for name := range n.fields {
			texts[name] = append(texts[name], n)
		}
		for _, in := range n.inside {
			walk(in)
		}
	}
	if root != nil {
		walk(root)
	}
	if root == nil || left < 0 {
		h.broken[len(h.nodes)-1] = true
		return nil
	}
	for name, list := range texts {
		if err := d.search(ctx, name, list, h.last[name]); err != nil {
			return err
		}
		h.last[name] = list
	}
	return nil
}

// search looks for secrets in what is new in list since the last snapshot, and around it.
func (d *documents) search(ctx context.Context, name string, list, last []*node) error {
	most := min(len(list), len(last))
	from := 0
	for from < most && list[from] == last[from] {
		from++
	}
	if from == len(list) && from == len(last) {
		return nil
	}
	same := 0
	for same < most-from && list[len(list)-1-same] == last[len(last)-1-same] {
		same++
	}
	to, reach := len(list)-same, d.clean.Reach()
	for size := 0; from > 0 && size < reach; from-- {
		size += dense(list[from-1].what(name))
	}
	for size := 0; to < len(list) && size < reach; to++ {
		size += dense(list[to].what(name))
	}
	list = list[from:to]
	all := make([]string, len(list))
	for i, n := range list {
		all[i] = n.what(name)
	}
	found, err := d.clean.Across(ctx, all)
	if err != nil {
		return err
	}
	for i, n := range list {
		if found[i] || name != "" && d.clean.Piece(all[i]) {
			n.hidden = true
		}
	}
	return nil
}

// dense counts the bytes of a text without those of white space in ASCII.
func dense(text string) int {
	n := 0
	for i := range len(text) {
		if text[i] > ' ' {
			n++
		}
	}
	return n
}

// build makes the nodes of a snapshot, the last one of h. It returns nil for one that is no
// tree.
func (h *history) build(v any) *node {
	last := len(h.nodes) - 1
	list, ok := v.([]any)
	if !ok {
		text, ok := v.(string)
		if !ok {
			return nil
		}
		n := &node{text: text}
		h.nodes[last] = append(h.nodes[last], n)
		return n
	}
	if ago, number, ok := reference(list); ok {
		if at := last - ago; at >= 0 && at <= last && number >= 0 && number < len(h.nodes[at]) {
			return h.nodes[at][number]
		}
		return nil
	}
	name, attributes, inside, ok := element(list)
	if !ok {
		return nil
	}
	n := &node{style: name == "STYLE"}
	for _, field := range inFields {
		if text, _ := attributes[field].(string); text != "" {
			if n.fields == nil {
				n.fields = map[string]string{}
			}
			n.fields[field] = text
		}
	}
	for _, in := range inside {
		child := h.build(in)
		if child == nil {
			return nil
		}
		n.inside = append(n.inside, child)
	}
	h.nodes[last] = append(h.nodes[last], n)
	return n
}

// reference reads [[ago, number]].
func reference(v []any) (ago, number int, ok bool) {
	if len(v) != 1 {
		return 0, 0, false
	}
	pair, _ := v[0].([]any)
	if len(pair) != 2 {
		return 0, 0, false
	}
	var out [2]int
	for i, n := range pair {
		n, _ := n.(json.Number)
		value, err := n.Int64()
		if err != nil {
			return 0, 0, false
		}
		out[i] = int(value)
	}
	return out[0], out[1], true
}

func element(v []any) (name string, attributes map[string]any, inside []any, ok bool) {
	if len(v) == 0 {
		return "", nil, nil, false
	}
	if name, ok = v[0].(string); ok && len(v) > 1 {
		attributes, ok = v[1].(map[string]any)
		inside = v[2:]
	}
	return name, attributes, inside, ok
}

// write returns a snapshot without the secrets, once all were read.
func (d *documents) write(ctx context.Context, line []byte) ([]byte, error) {
	var e snapshotLine
	if err := decode(line, &e); err != nil {
		return nil, err
	}
	frame, _ := e.Snapshot["frameId"].(string)
	h := d.frames[frame]
	nodes, broken := h.nodes[h.written], h.broken[h.written]
	h.written++
	next := func() *node {
		n := nodes[0]
		nodes = nodes[1:]
		return n
	}
	var clean func(v any) any
	clean = func(v any) any {
		list, ok := v.([]any)
		if !ok {
			if next().hidden {
				return hiddenText
			}
			return cleanTexts(ctx, v, d.clean)
		}
		if _, _, ok := reference(list); ok {
			return v
		}
		_, attributes, inside, _ := element(list) // read has seen that it is one
		for i := range inside {
			inside[i] = clean(inside[i])
		}
		n := next()
		for name := range attributes {
			attributes[name] = cleanTexts(ctx, attributes[name], d.clean)
			if n.hidden && slices.Contains(inFields, name) {
				attributes[name] = hiddenText
			}
		}
		return v
	}
	if broken {
		e.Snapshot["html"] = []any{"HTML"}
	} else {
		e.Snapshot["html"] = clean(e.Snapshot["html"])
	}
	overrides, _ := e.Snapshot["resourceOverrides"].([]any)
	for _, o := range overrides {
		if o, ok := o.(map[string]any); ok {
			cleanBut(ctx, o, d.clean, []string{"file"})
		}
	}
	cleanBut(ctx, e.Snapshot, d.clean, append(ours, "frameId", "resourceOverrides", "html"))
	return encode(e)
}

const hiddenText = "***"

// cleanTree covers the secrets in the accessible content of a page, which is JSON.
func cleanTree(ctx context.Context, text []byte, clean Cleaner) ([]byte, error) {
	var tree any
	if err := decode(text, &tree); err != nil {
		return nil, err
	}
	var places []func(string)
	var texts []string
	var walk func(v any, set func(any))
	walk = func(v any, set func(any)) {
		switch v := v.(type) {
		case string:
			texts = append(texts, v)
			places = append(places, func(s string) { set(s) })
		case []any:
			for i := range v {
				walk(v[i], func(s any) { v[i] = s })
			}
		case map[string]any:
			for _, name := range []string{"name", "text", "children"} { // as a reader meets them
				walk(v[name], func(s any) { v[name] = s })
			}
			for name := range v {
				if !slices.Contains([]string{"role", "ref", "name", "text", "children"}, name) {
					v[name] = cleanTexts(ctx, v[name], clean)
				}
			}
		}
	}
	walk(tree, func(any) {})
	found, err := clean.Across(ctx, texts)
	if err != nil {
		return nil, err
	}
	for i, set := range places {
		if found[i] {
			set(hiddenText)
		} else {
			set(clean.Text(ctx, texts[i]))
		}
	}
	return encode(tree)
}
