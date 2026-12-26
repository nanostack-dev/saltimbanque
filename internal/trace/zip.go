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
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/nanostack-dev/saltimbanque/internal/har"
)

// Cleaner covers the secrets of a recording: a redact.Set.
type Cleaner interface {
	Text(ctx context.Context, text string) string
	Across(ctx context.Context, texts []string) ([]bool, error)
	Reach() int
	Piece(text string) bool
}

// Extra is what a zip file gets beside the recording.
type Extra struct {
	Open    []*har.Entry // the requests that still run
	Sources []string     // the files of the program to add
	Clean   Cleaner      // nil without a secret
}

// WriteZip ends the part and writes it.
func (r *Recording) WriteZip(ctx context.Context, to io.Writer, e Extra) (err error) {
	r.mu.Lock()
	p, failed := r.part, r.err
	r.part = nil
	r.mu.Unlock()
	if p == nil {
		return errors.New("nothing is recorded")
	}
	defer func() { err = errors.Join(err, p.remove()) }()
	if failed != nil {
		return fmt.Errorf("keep the events: %w", failed)
	}
	z := zip.NewWriter(to)
	put := func(name string, write func(io.Writer) error) error {
		// A picture gets no smaller.
		method := zip.Deflate
		if p.files[name] == picture {
			method = zip.Store
		}
		out, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: method, Modified: r.start})
		if err != nil {
			return err
		}
		return write(out)
	}
	if err := put("trace.trace", func(w io.Writer) error { return p.writeEvents(ctx, w, e.Clean) }); err != nil {
		return err
	}
	var clean func(string) string
	if e.Clean != nil {
		clean = func(text string) string { return e.Clean.Text(ctx, text) }
	}
	written := map[string]bool{} // a page can load a file that has the content of a style sheet of its own
	once := func(name string, write func(io.Writer) error) error {
		if written[name] {
			return nil
		}
		written[name] = true
		return put(name, write)
	}
	if err := r.Requests.WriteTrace(ctx, e.Open, clean, once); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(p.files)) {
		if err := once(name, func(w io.Writer) error { return p.writeFile(ctx, w, name, e.Clean) }); err != nil {
			return err
		}
	}
	for _, path := range e.Sources {
		if err := once(SourceName(path), func(w io.Writer) error { return writeSource(w, path, clean) }); err != nil {
			return err
		}
	}
	return errors.Join(z.Close(), ctx.Err()) // what Clean returns after the end of ctx is no text
}

// SourceName is where the viewer looks for a file of the program.
func SourceName(path string) string { return "src/" + digest([]byte(path)) + filepath.Ext(path) }

// writeSource leaves out a file that is not on this machine: the program was built elsewhere.
func writeSource(w io.Writer, path string, clean func(string) string) error {
	source, err := os.ReadFile(path)
	if err != nil {
		return nil //nolint:nilerr // see above
	}
	if clean != nil {
		source = []byte(clean(string(source)))
	}
	_, err = w.Write(source)
	return err
}

func (p *part) writeFile(ctx context.Context, w io.Writer, name string, clean Cleaner) error {
	data, err := os.ReadFile(p.path(name))
	if err != nil {
		return err
	}
	if clean != nil {
		switch p.files[name] {
		case text:
			data = []byte(clean.Text(ctx, string(data)))
		case tree:
			if data, err = cleanTree(ctx, data, clean); err != nil {
				return err
			}
		case picture: // DropPictures has removed those with a secret
		}
	}
	_, err = w.Write(data)
	return err
}

// writeEvents copies the lines. The secrets in snapshots need two looks: a snapshot refers to
// parts of earlier ones, and a secret in the last one can begin in the first.
func (p *part) writeEvents(ctx context.Context, w io.Writer, clean Cleaner) error {
	if err := p.events.Flush(); err != nil {
		return err
	}
	var found *documents
	if clean != nil {
		found = &documents{clean: clean}
		if err := p.eachLine(ctx, func(kind string, line []byte) error {
			if kind != snapshotKind {
				return nil
			}
			return found.read(ctx, line)
		}); err != nil {
			return err
		}
	}
	return p.eachLine(ctx, func(kind string, line []byte) (err error) {
		if kind == "screencast-frame" || kind == "screenshot" {
			var e struct{ File string }
			if err := json.Unmarshal(line, &e); err != nil {
				return err
			}
			if _, kept := p.files[e.File]; !kept {
				return nil
			}
		}
		if clean != nil {
			if kind == snapshotKind {
				line, err = found.write(ctx, line)
			} else {
				line, err = cleanLine(ctx, line, clean)
			}
			if err != nil {
				return err
			}
		}
		_, err = w.Write(line)
		return err
	})
}

func (p *part) eachLine(ctx context.Context, do func(kind string, line []byte) error) error {
	in := bufio.NewReader(io.NewSectionReader(p.file, 0, 1<<62))
	for {
		line, err := in.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			err = do(kindOf(line), line)
		}
		if err != nil {
			return err
		}
	}
}

// kindOf reads the type of an event, which Recording.write puts first.
func kindOf(line []byte) string {
	kind, _, _ := bytes.Cut(bytes.TrimPrefix(line, []byte(`{"type":"`)), []byte(`"`))
	return string(kind)
}

// ours are the texts of an event that we have made: a short secret would break them.
var ours = []string{"type", "callId", "pageId", "openerPageId", "parentId", "class", "method", "phase", "file"}

func cleanLine(ctx context.Context, line []byte, clean Cleaner) ([]byte, error) {
	var event map[string]any
	if err := decode(line, &event); err != nil {
		return nil, err
	}
	cleanBut(ctx, event, clean, append(ours, "params"))
	if of, ok := event["params"].(map[string]any); ok {
		cleanBut(ctx, of, clean, []string{"pageId", "openerPageId"})
	}
	return encode(event)
}

func cleanBut(ctx context.Context, event map[string]any, clean Cleaner, ours []string) {
	for name, v := range event {
		if !slices.Contains(ours, name) {
			event[name] = cleanTexts(ctx, v, clean)
		}
	}
}

// cleanTexts covers each text of a value by itself.
func cleanTexts(ctx context.Context, v any, clean Cleaner) any {
	switch v := v.(type) {
	case string:
		return clean.Text(ctx, v)
	case []any:
		for i := range v {
			v[i] = cleanTexts(ctx, v[i], clean)
		}
	case map[string]any:
		for name := range v {
			v[name] = cleanTexts(ctx, v[name], clean)
		}
	}
	return v
}

func decode(text []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(text))
	d.UseNumber()
	return d.Decode(out)
}

func encode(v any) ([]byte, error) {
	var out bytes.Buffer
	to := json.NewEncoder(&out)
	to.SetEscapeHTML(false)
	err := to.Encode(v)
	return out.Bytes(), err
}
