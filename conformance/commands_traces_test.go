package conformance

import (
	"archive/zip"
	"encoding/json"
	"io/fs"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// trace page|api start [title=] [snapshots=KINDS|none] [film=no] [sources]
		// trace page|api chunk [title=]
		// trace page|api stop|stop-chunk [FILE]
		"trace": func(r *runner, a *args) {
			tracing, what := r.recorder(a), a.next()
			switch what {
			case "start", "chunk":
				o := a.options().only("title", "snapshots", "film", "sources")
				var opts []saltimbanque.TraceOption
				if o.has("title") {
					opts = append(opts, saltimbanque.TraceTitle(o.get("title")))
				}
				if o.has("snapshots") {
					kinds := strings.Split(o.get("snapshots"), ",")
					if kinds[0] == "none" {
						kinds = nil
					}
					opts = append(opts, saltimbanque.TraceSnapshots(kinds...))
				}
				if o.has("film") {
					opts = append(opts, saltimbanque.TraceScreenshots(false))
				}
				if o.has("sources") {
					opts = append(opts, saltimbanque.TraceSources())
				}
				if what == "chunk" {
					check(tracing.StartChunk(r.ctx, opts...))
					return
				}
				check(tracing.Start(r.ctx, opts...))
			case "stop", "stop-chunk":
				path := a.rest()
				if path != "" {
					path = r.harFile(path)
				}
				if what == "stop" {
					check(tracing.Stop(r.ctx, path))
					return
				}
				check(tracing.StopChunk(r.ctx, path))
			default:
				failf("trace has no %q", what)
			}
		},
		// group NAME and group-end are for the actions between them.
		"group":     func(r *runner, a *args) { r.groups = append(r.groups, r.context.Tracing().Group(a.rest())) },
		"group-end": func(r *runner, _ *args) { r.groups[len(r.groups)-1](); r.groups = r.groups[:len(r.groups)-1] },
		// traced FILE TYPE JSON compares the events of one type, see fits. A snapshot stands for
		// its event, and an address of the test server for its path. The type "actions" is a list
		// of methods, and "files" one of the names in the archive.
		"traced": func(r *runner, a *args) {
			name, kind, want := a.next(), a.next(), parseJSON(a.rest())
			check(fits(r.traced(name, kind), want, kind))
		},
		// snapshot FILE METHOD PHASE TEXT looks for a text in the documents of the first action
		// with this method.
		"snapshot": func(r *runner, a *args) {
			name, method, phase, want := a.next(), a.next(), a.next(), a.rest()
			found := r.snapshotsOf(name, method, phase)
			if !strings.Contains(found, want) {
				failf("%q is not in %q", want, found)
			}
		},
	}})
}

func (r *runner) traced(name, kind string) []any {
	list := []any{}
	if kind == "files" {
		z, err := zip.OpenReader(r.harFile(name))
		check(err)
		defer func() { _ = z.Close() }()
		for _, f := range z.File {
			list = append(list, f.Name)
		}
		return list
	}
	for _, e := range r.traceEvents(name) {
		switch {
		case kind == "actions" && e["type"] == "before":
			list = append(list, e["method"])
		case e["type"] == kind:
			if inner, ok := e["snapshot"].(map[string]any); ok {
				e = inner
				if q, ok := e["request"].(map[string]any); ok {
					q["url"] = r.path(q["url"].(string))
				}
			}
			list = append(list, e)
		}
	}
	return list
}

func (r *runner) traceEvents(name string) (events []map[string]any) {
	z, err := zip.OpenReader(r.harFile(name))
	check(err)
	defer func() { _ = z.Close() }()
	for _, member := range []string{"trace.trace", "trace.network"} {
		text, err := fs.ReadFile(z, member)
		check(err)
		for line := range strings.Lines(string(text)) {
			var e map[string]any
			check(json.Unmarshal([]byte(line), &e))
			events = append(events, e)
		}
	}
	return events
}

// snapshotsOf returns the texts, the values of fields and the names of the elements, in the
// form of HTML without attributes, with the references put in.
func (r *runner) snapshotsOf(name, method, phase string) string {
	call, nodes, out := any(nil), map[any][][]string{}, []string{}
	for _, e := range r.traceEvents(name) {
		if e["type"] == "before" && e["method"] == method && call == nil {
			call = e["callId"]
		}
		if e["type"] != "frame-snapshot" {
			continue
		}
		s := e["snapshot"].(map[string]any)
		frame, own := s["frameId"], []string{}
		var write func(v any) string
		write = func(v any) string {
			list, ok := v.([]any)
			if !ok {
				own = append(own, v.(string))
				return v.(string)
			}
			if at, ok := list[0].([]any); ok {
				ago, number := int(at[0].(float64)), int(at[1].(float64))
				if ago == 0 {
					return own[number]
				}
				return nodes[frame][len(nodes[frame])-ago][number]
			}
			var b strings.Builder
			b.WriteString("<" + strings.ToLower(list[0].(string)))
			for i, in := range list[1:] {
				if attributes, ok := in.(map[string]any); i == 0 && ok {
					for _, field := range []string{"__playwright_value_", "__playwright_checked_", "__playwright_target__"} {
						if v, ok := attributes[field]; ok {
							b.WriteString(" " + strings.Trim(strings.TrimPrefix(field, "__playwright_"), "_") + "=" + v.(string))
						}
					}
					b.WriteString(">")
					continue
				}
				b.WriteString(write(in))
			}
			own = append(own, b.String())
			return b.String()
		}
		text := write(s["html"])
		nodes[frame] = append(nodes[frame], slices.Clone(own))
		if s["callId"] == call && s["phase"] == phase {
			out = append(out, text)
		}
	}
	return strings.Join(out, "\n")
}
