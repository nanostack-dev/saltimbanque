package conformance

import (
	"archive/zip"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// replay page|context FILE [url=PATTERN] [fallback]. FILE is a test page, or a file that
		// the case has made. The pattern is that of wait-request.
		"replay": func(r *runner, a *args) {
			play := r.page.RouteFromHAR
			if r.onContext(a) {
				play = r.context.RouteFromHAR
			}
			path := r.harFile(a.next())
			o := a.options().only("url", "fallback")
			var opts []saltimbanque.HARPlayOption
			if o.has("url") {
				opts = append(opts, saltimbanque.HARMatch(r.wanted(o.get("url"))))
			}
			if o.has("fallback") {
				opts = append(opts, saltimbanque.HARFallback())
			}
			l, err := play(r.ctx, path, opts...)
			check(err)
			r.keep(l)
		},
		// file NAME TEXT writes one for the case.
		"file": func(r *runner, a *args) {
			path := r.harFile(a.next())
			check(os.WriteFile(path, []byte(a.rest()), 0o600))
		},
		// fresh [OPTIONS] closes the context and opens a page in a new one of the same browser,
		// with the words of the line "options" for a context.
		"fresh": func(r *runner, a *args) {
			check(r.context.Close())
			r.openContext(a.options().only(slices.Collect(maps.Keys(contextOptions))...))
		},
		// record page|api FILE [url=PATTERN] [bodies=MODE] [minimal]
		//
		// "api" is the client of the page, or of the command "client". saltimbanque records both
		// for a page.
		"record": func(r *runner, a *args) {
			tracing := r.recorder(a)
			path := r.harFile(a.next())
			o := a.options().only("url", "bodies", "minimal")
			var opts []saltimbanque.HARRecordOption
			if o.has("url") {
				opts = append(opts, saltimbanque.HARMatch(r.wanted(o.get("url"))))
			}
			if o.has("bodies") {
				opts = append(opts, saltimbanque.HARBodies(o.get("bodies")))
			}
			if o.has("minimal") {
				opts = append(opts, saltimbanque.HARMinimal())
			}
			check(tracing.StartHAR(r.ctx, path, opts...))
		},
		"recorded": func(r *runner, a *args) { check(r.recorder(a).StopHAR(r.ctx)) },
		// har FILE JSON compares the fields that JSON names, see fits.
		"har": func(r *runner, a *args) {
			log := r.readHAR(a.next())
			check(fits(log, parseJSON(a.rest()), "log"))
		},
		// entry FILE PATH JSON does that for the first request with this path.
		"entry": func(r *runner, a *args) {
			log, path, want := r.readHAR(a.next()), unquote(a.next()), parseJSON(a.rest())
			for _, e := range log["entries"].([]any) {
				if r.path(e.(map[string]any)["request"].(map[string]any)["url"].(string)) == path {
					check(fits(e, want, path))
					return
				}
			}
			failf("%s is not in the file", path)
		},
		// messages FILE ADDRESS JSON does that for the messages of a WebSocket, wherever they are.
		"messages": func(r *runner, a *args) {
			name, address, want := a.next(), unquote(a.next()), parseJSON(a.rest())
			for _, e := range r.readHAR(name)["entries"].([]any) {
				e := e.(map[string]any)
				if r.path(e["request"].(map[string]any)["url"].(string)) != address {
					continue
				}
				messages := e["_webSocketMessages"]
				if file, ok := e["response"].(map[string]any)["content"].(map[string]any)["_file"].(string); ok {
					check(fits(file, "regex:^[0-9a-f]+[.]jsonl$", "the file"))
					lines := strings.TrimSpace(string(r.readMember(name, file)))
					messages = parseJSON("[" + strings.ReplaceAll(lines, "\n", ",") + "]")
				}
				check(fits(messages, want, address))
				return
			}
			failf("%s is not in the file", address)
		},
	}})
}

func (r *runner) recorder(a *args) *saltimbanque.Tracing {
	switch who := a.next(); who {
	case "page":
		return r.context.Tracing()
	case "api":
		return r.api().Tracing()
	default:
		failf("%q is neither page nor api", who)
		return nil
	}
}

func (r *runner) readHAR(name string) map[string]any {
	member := filepath.Base(name)
	if strings.HasSuffix(name, ".zip") {
		member = "har.har"
	}
	return parseJSON(string(r.readMember(name, member))).(map[string]any)["log"].(map[string]any)
}

// readMember reads a file of a recording: from the archive, or beside it.
func (r *runner) readMember(name, member string) []byte {
	path := r.harFile(name)
	if !strings.HasSuffix(path, ".zip") {
		raw, err := os.ReadFile(filepath.Join(filepath.Dir(path), member))
		check(err)
		return raw
	}
	z, err := zip.OpenReader(path)
	check(err)
	defer func() { _ = z.Close() }()
	raw, err := fs.ReadFile(z, member)
	check(err)
	return raw
}

// fits compares what want names: of an object only these fields, where null stands for a field
// that is not there. A text that starts with "regex:" is an expression without regard to case, "above:5" is a number
// above 5, and {"some": [...]} wants a list with these elements and others.
func fits(got, want any, at string) error {
	wrong := func() error { return fmt.Errorf("%s: got %v, want %v", at, got, want) }
	switch want := want.(type) {
	case string:
		if source, ok := strings.CutPrefix(want, "regex:"); ok {
			text, _ := got.(string)
			if !regexp.MustCompile("(?i)" + source).MatchString(text) {
				return wrong()
			}
			return nil
		}
		if least, ok := strings.CutPrefix(want, "above:"); ok {
			if n, isNumber := got.(float64); !isNumber || n <= float64(atoi(least)) {
				return wrong()
			}
			return nil
		}
	case []any:
		list, _ := got.([]any)
		if len(list) != len(want) {
			return wrong()
		}
		for i := range want {
			if err := fits(list[i], want[i], at+"."+strconv.Itoa(i)); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		if some, ok := want["some"].([]any); ok {
			list, _ := got.([]any)
			for _, w := range some {
				if !slices.ContainsFunc(list, func(g any) bool { return fits(g, w, at) == nil }) {
					return fmt.Errorf("%s: %v is not in %v", at, w, got)
				}
			}
			return nil
		}
		fields, ok := got.(map[string]any)
		if !ok {
			return wrong()
		}
		for name, w := range want {
			if err := fits(fields[name], w, at+"."+name); err != nil {
				return err
			}
		}
		return nil
	}
	if !reflect.DeepEqual(got, want) {
		return wrong()
	}
	return nil
}

// harFile returns the path of a file of the case, or of a copy of a test page.
func (r *runner) harFile(name string) string {
	if r.dir == "" {
		r.dir = r.t.TempDir()
		for _, asset := range []string{"har-fulfill.har", "har-redirect.har", "har-sha1.har", "har-sha1-main-response.txt"} {
			data, err := testserver.Asset(asset)
			check(err)
			check(os.WriteFile(filepath.Join(r.dir, asset), data, 0o600))
		}
	}
	return filepath.Join(r.dir, name)
}
