package conformance

import (
	"cmp"
	"encoding/json"
	"path/filepath"
	"slices"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// state NAME JSON: a storage state of the case
		"state": func(r *runner, a *args) {
			name := a.next()
			var s saltimbanque.StorageState
			check(json.Unmarshal([]byte(a.rest()), &s))
			r.keepState(name, &s)
		},
		// save-state NAME [db] [files] [passkeys]: reads that of the context, through a file
		"save-state": func(r *runner, a *args) {
			name := a.next()
			s, err := r.context.StorageState(r.ctx, stateOptions(a)...)
			check(err)
			path := filepath.Join(r.t.TempDir(), "made", "state.json")
			check(s.Save(path))
			s, err = saltimbanque.LoadStorageState(path)
			check(err)
			r.keepState(name, s)
		},
		// origins NAME JSON, sorted by origin
		"origins": func(r *runner, a *args) {
			s := r.states[a.next()]
			slices.SortFunc(s.Origins, func(a, b saltimbanque.OriginStorage) int { return cmp.Compare(a.Origin, b.Origin) })
			equal(plainJSON(s.Origins), parseJSON(a.rest()))
		},
		// has-state NAME [db] [files] [passkeys]: compares it with that of the context
		"has-state": func(r *runner, a *args) {
			want := r.states[a.next()]
			got, err := r.context.StorageState(r.ctx, stateOptions(a)...)
			check(err)
			equal(plainJSON(got), plainJSON(want))
		},
		"set-state": func(r *runner, a *args) { check(r.context.SetStorageState(r.ctx, r.states[a.next()])) },
		// open-state NAME OPTIONS: like open
		"open-state": func(r *runner, a *args) {
			s := r.states[a.next()]
			r.openContext(a.options(), saltimbanque.WithStorageState(s))
		},
		// storage local|session set NAME VALUE | get NAME JSON | remove NAME | items JSON | clear
		"storage": func(r *runner, a *args) {
			storage := r.page.LocalStorage()
			if a.next() == "session" {
				storage = r.page.SessionStorage()
			}
			switch what := a.next(); what {
			case "set":
				name := unquote(a.next())
				check(storage.Set(r.ctx, name, unquote(a.next())))
			case "get":
				value, ok, err := storage.Get(r.ctx, unquote(a.next()))
				check(err)
				var got any
				if ok {
					got = value
				}
				equal(got, parseJSON(a.next()))
			case "remove":
				check(storage.Remove(r.ctx, unquote(a.next())))
			case "items":
				items, err := storage.Items(r.ctx)
				check(err)
				got := map[string]any{}
				for _, item := range items {
					got[item.Name] = item.Value
				}
				equal(got, parseJSON(a.next()))
			case "clear":
				check(storage.Clear(r.ctx))
			default:
				failf("unknown storage command %q", what)
			}
		},
	}})
}

func (s *session) keepState(name string, state *saltimbanque.StorageState) {
	if s.states == nil {
		s.states = map[string]*saltimbanque.StorageState{}
	}
	s.states[name] = state
}

func stateOptions(a *args) []saltimbanque.StateOption {
	var opts []saltimbanque.StateOption
	o := a.options().only("db", "files", "passkeys")
	if o.has("db") {
		opts = append(opts, saltimbanque.IncludeIndexedDB())
	}
	if o.has("files") {
		opts = append(opts, saltimbanque.IncludeOPFS())
	}
	if o.has("passkeys") {
		opts = append(opts, saltimbanque.IncludePasskeys())
	}
	return opts
}

func plainJSON(v any) (plain any) {
	text, err := json.Marshal(v)
	check(err)
	check(json.Unmarshal(text, &plain))
	return plain
}
