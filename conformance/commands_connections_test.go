package conformance

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// connections are the servers and browsers that a case connects to.
type connections struct {
	server   *saltimbanque.Server
	browsers map[string]*saltimbanque.Browser
	port     string // of a browser that runs already
}

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// serve [clients=N] starts a server of browsers.
		"serve": func(r *runner, a *args) {
			o := a.options()
			o.only("clients")
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			check(err)
			opts := []saltimbanque.ServeOption{saltimbanque.Use(saltimbanque.BrowserName(*browserName))}
			if o.has("clients") {
				clients, err := strconv.Atoi(o.get("clients"))
				check(err)
				opts = append(opts, saltimbanque.MaxClients(clients))
			}
			s, err := saltimbanque.Serve(ln, opts...)
			check(err)
			r.t.Cleanup(func() { _ = s.Close() })
			r.remote.server = s
		},
		// server close | closed | address: that of ln, with a path that nobody can guess
		"server": func(r *runner, a *args) {
			switch what := a.next(); what {
			case "close":
				check(r.remote.server.Close())
			case "closed":
				awaitClosed(r, r.remote.server.Done(), "the server")
			case "address":
				at, err := url.Parse(r.remote.server.Endpoint())
				check(err)
				if at.Scheme != "ws" || at.Hostname() != "127.0.0.1" || at.Port() == "" || len(at.Path) < 20 {
					failf("the address is %d characters long and has the host %s", len(at.String()), at.Host)
				}
			default:
				failf("unknown word %q", what)
			}
		},
		// connect NAME [to=ADDRESS] [slow=TIME] [header=VALUE] [OPTIONS] opens a page in a browser of
		// the server.
		"connect": func(r *runner, a *args) {
			name, o := a.next(), a.options()
			endpoint, opts := o.get("to"), []saltimbanque.ConnectOption{}
			if endpoint == "" {
				endpoint = r.remote.server.Endpoint()
			}
			if o.has("slow") {
				opts = append(opts, saltimbanque.SlowMo(parseDuration(o.get("slow"))))
			}
			if o.has("header") {
				opts = append(opts, saltimbanque.ConnectHeaders(http.Header{"X-Test": {o.get("header")}}))
			}
			b, err := saltimbanque.Connect(r.ctx, endpoint, opts...)
			check(err)
			r.connected(name, b)
			r.openContext(o)
		},
		// browser close | gone | there NAME, or use NAME PATH for its page at this address
		"browser": func(r *runner, a *args) {
			what, name := a.next(), a.next()
			b := r.remote.browsers[name]
			switch what {
			case "use":
				r.useOpen(b, a.next())
			case "close":
				check(b.Close())
			case "gone":
				awaitClosed(r, b.Done(), "the browser")
			case "there":
				select {
				case <-b.Done():
					failf("the browser is gone")
				default:
				}
			default:
				failf("unknown word %q", what)
			}
		},
		// debugged [arg=SWITCH] starts a browser with a debugging port, which is not ours.
		"debugged": func(r *runner, a *args) {
			o := a.options()
			o.only("arg")
			var more []string
			if o.has("arg") {
				more = append(more, o.get("arg"))
			}
			r.remote.port = testserver.Debugged(r.t, more...)
		},
		// attach NAME [at=PATH] [to=ADDRESS] [ws] [slash] [local] [untouched] [header=VALUE] uses that
		// browser, and its page at this address.
		"attach": func(r *runner, a *args) {
			name, o := a.next(), a.options()
			o.only("at", "to", "ws", "slash", "local", "untouched", "header")
			endpoint := r.remote.port
			switch {
			case o.has("to"):
				endpoint = o.get("to")
			case o.has("ws"):
				endpoint = debuggerOf(r, endpoint)
			case o.has("slash"):
				endpoint += "/"
			}
			with := saltimbanque.ChromiumConnect{Local: o.has("local"), Untouched: o.has("untouched")}
			var options []saltimbanque.ConnectOption
			if o.has("header") {
				options = append(options, saltimbanque.ConnectHeaders(http.Header{"X-Test": {o.get("header")}}))
			}
			b, err := saltimbanque.ConnectChromium(r.ctx, endpoint, with, options...)
			check(err)
			r.connected(name, b)
			r.useOpen(b, o.get("at"))
		},
		// attached [URL, ...]: the pages of the context, without empty ones, in any order
		"attached": func(r *runner, a *args) {
			r.soonEqual(parseJSON(a.rest()), func() any {
				got := []any{}
				for _, p := range r.context.Pages() {
					if p.URL() != "about:blank" {
						got = append(got, p.URL())
					}
				}
				slices.SortFunc(got, func(x, y any) int { return strings.Compare(x.(string), y.(string)) })
				return got
			})
		},
	}, native: map[string]func(*testing.T){}})
}

func (r *runner) connected(name string, b *saltimbanque.Browser) {
	if r.remote.browsers == nil {
		r.remote.browsers = map[string]*saltimbanque.Browser{}
	}
	r.remote.browsers[name], r.browser = b, b
	r.t.Cleanup(func() { _ = b.Close() })
}

// useOpen makes the page with this path the next one for commands. "" is none.
func (r *runner) useOpen(b *saltimbanque.Browser, path string) {
	c := b.Contexts()[0]
	r.browser, r.context, r.page, r.tabs = b, c, nil, nil
	if path == "" {
		return
	}
	r.soon(func() error {
		for _, p := range c.Pages() {
			if strings.HasSuffix(p.URL(), path) {
				r.page, r.tabs = p, []*saltimbanque.Page{p}
				return nil
			}
		}
		return fmt.Errorf("no page has the path %s", path)
	})
}

func awaitClosed(r *runner, done <-chan struct{}, what string) {
	select {
	case <-done:
	case <-r.ctx.Done():
		failf("%s is still there", what)
	}
}

func debuggerOf(r *runner, port string) string {
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, port+"/json/version", nil)
	check(err)
	res, err := http.DefaultClient.Do(req)
	check(err)
	defer res.Body.Close()
	var known struct {
		Address string `json:"webSocketDebuggerUrl"`
	}
	check(json.NewDecoder(res.Body).Decode(&known))
	return known.Address
}
