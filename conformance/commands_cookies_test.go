package conformance

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// add-cookies JSON, a list with url, or domain and path
		"add-cookies": func(r *runner, a *args) { check(r.context.AddCookies(r.ctx, readCookies(a.next())...)) },
		// cookies JSON [URL...]
		//
		// The cookies of the context, or of these addresses, sorted by name. Only the fields
		// that the first one of the list names are compared; "expires" is session or later.
		"cookies": func(r *runner, a *args) {
			want := parseJSON(a.next()).([]any)
			var urls []string
			for !a.empty() {
				urls = append(urls, a.next())
			}
			list, err := r.context.Cookies(r.ctx, urls...)
			check(err)
			slices.SortStableFunc(list, func(a, b saltimbanque.Cookie) int { return strings.Compare(a.Name, b.Name) })
			got := []any{}
			for _, k := range list {
				got = append(got, cookieFields(k, want))
			}
			equal(got, want)
		},
		// clear-cookies [name=] [domain=] [path=], each a text or /an expression/
		"clear-cookies": func(r *runner, a *args) {
			o := a.options().only("name", "domain", "path")
			field := func(name string) any {
				if !o.has(name) {
					return nil
				}
				return matcher(o.get(name))
			}
			if !o.has("name") && !o.has("domain") && !o.has("path") {
				check(r.context.ClearCookies(r.ctx))
				return
			}
			check(r.context.ClearCookies(r.ctx, saltimbanque.CookieFilter{Name: field("name"), Domain: field("domain"), Path: field("path")}))
		},
	}})
}

func readCookies(text string) []saltimbanque.Cookie {
	var list []struct {
		saltimbanque.Cookie
		URL string `json:"url"`
	}
	check(json.Unmarshal([]byte(text), &list))
	out := make([]saltimbanque.Cookie, len(list))
	for i, k := range list {
		out[i] = k.Cookie
		out[i].URL = k.URL
	}
	return out
}

func cookieFields(k saltimbanque.Cookie, want []any) any {
	text, err := json.Marshal(k)
	check(err)
	all := parseJSON(string(text)).(map[string]any)
	all["expires"] = "later"
	if k.Expires == -1 {
		all["expires"] = "session"
	}
	if len(want) == 0 {
		return all
	}
	fields := want[0].(map[string]any)
	maps.DeleteFunc(all, func(name string, _ any) bool { _, ok := fields[name]; return !ok })
	return all
}
