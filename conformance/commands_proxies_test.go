package conformance

import (
	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{
		commands: map[string]func(*runner, *args){
			// proxy-login USER:PASSWORD is what the proxies of the test server ask for from now on.
			"proxy-login": func(r *runner, a *args) { r.server.ProxyLogin(unquote(a.next())) },
			// proxied JSON compares the hosts that the proxies were asked for since the last time.
			"proxied": func(r *runner, a *args) {
				got := []any{}
				for _, host := range r.server.Proxied() {
					got = append(got, host)
				}
				equal(got, parseJSON(a.next()))
			},
			// login JSON changes the credentials of the context, see credentialsOf.
			"login": func(r *runner, a *args) {
				check(r.context.SetCredentials(r.ctx, credentialsOf(parseJSON(a.next()))...))
			},
		},
		options: map[string]func(string) saltimbanque.ContextOption{
			"proxy": func(value string) saltimbanque.ContextOption { return saltimbanque.Proxy(proxyOf(parseJSON(value))) },
			"login": func(value string) saltimbanque.ContextOption {
				return saltimbanque.Credentials(credentialsOf(parseJSON(value))...)
			},
		},
		launches: map[string]func(string) saltimbanque.LaunchOption{
			"through": func(value string) saltimbanque.LaunchOption { return saltimbanque.Proxy(proxyOf(parseJSON(value))) },
		},
	})
}

// proxyOf reads {"server", "user", "password", "bypass": []}.
func proxyOf(value any) saltimbanque.ProxyServer {
	fields := value.(map[string]any)
	text := func(name string) string { s, _ := fields[name].(string); return s }
	p := saltimbanque.ProxyServer{URL: text("server"), Username: text("user"), Password: text("password")}
	if list, ok := fields["bypass"].([]any); ok {
		for _, host := range list {
			p.Bypass = append(p.Bypass, host.(string))
		}
	}
	return p
}

// credentialsOf reads one or a list of {"user", "password", "origin", "always"}. Without an
// origin they are for all.
func credentialsOf(value any) []saltimbanque.HTTPCredentials {
	list, several := value.([]any)
	if !several {
		list = []any{value}
	}
	var out []saltimbanque.HTTPCredentials
	for _, one := range list {
		fields := one.(map[string]any)
		text := func(name string) string { s, _ := fields[name].(string); return s }
		always, _ := fields["always"].(bool)
		out = append(out, saltimbanque.HTTPCredentials{
			Username: text("user"), Password: text("password"), Origin: text("origin"), AnyOrigin: text("origin") == "", Always: always,
		})
	}
	return out
}
