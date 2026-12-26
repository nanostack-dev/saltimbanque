package har

import (
	"bufio"
	"bytes"
	"context"
	"io"
)

// Lines is the file of a trace that has the entries, one on each line.
const Lines = "trace.network"

// WriteTrace is Write for a trace: a file with a line for each entry, and the contents in the
// directory resources. open are entries that go into this trace only, because their requests
// still run. More entries can be added afterwards, and it can be called again.
func (r *Recording) WriteTrace(ctx context.Context, open []*Entry, clean func(string) string, put Put) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.keep(r.lines.Flush())
	if r.err != nil {
		return r.err
	}
	names, err := r.writeBodies(ctx, "resources/", clean, put)
	if err != nil {
		return err
	}
	return put(Lines, func(w io.Writer) error {
		out := bufio.NewWriter(w)
		write := func(line []byte, _ bool) error {
			_, _ = out.WriteString(`{"type":"resource-snapshot","snapshot":`) // Flush has the error
			_, _ = out.Write(line)
			_, err := out.WriteString("}\n")
			return err
		}
		if err := r.entries(ctx, names, clean, write); err != nil {
			return err
		}
		for _, e := range open {
			line, err := marshal(e)
			if err == nil {
				line, err = finish(line, names, clean)
			}
			if err == nil {
				err = write(bytes.TrimSuffix(line, []byte("\n")), true)
			}
			if err != nil {
				return err
			}
		}
		return out.Flush()
	})
}

// SoFar returns the entry of a WebSocket that is still open, with its messages until now.
func (m *Messages) SoFar(e Entry) *Entry {
	r := m.of
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil || r.removed || m.name == "" && len(m.pending) == 0 {
		return &e
	}
	r.keep(m.flush())
	e.Response.Content.File = m.name
	r.bodies[m.name] = messageLines
	return &e
}
