package saltimbanque

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"
)

// The browser tells of a web font when a style asks for it, and sends the request later. A
// route that starts in between must let it go, also when nobody listened to requests before.
func TestRouteThatStartsWhileARequestIsOpen(t *testing.T) {
	page := func(font string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintf(w, `<!doctype html><style>
				@font-face { font-family: M; font-display: swap; src: url(%s) }
				.m { font-family: M }
			</style><button onclick="document.querySelector('p').className = 'm'">Choose</button><p>Preview</p>`, font)
		}
	}
	url := serve(t, map[string]http.HandlerFunc{
		"/click":    page("/font"),
		"/redirect": page("/moved"),
		"/moved":    func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/font", http.StatusFound) },
		"/font":     func(http.ResponseWriter, *http.Request) {},
	})
	b := launchBrowser(t)
	other := func(t *testing.T, to interface {
		Route(context.Context, any, RouteHandler, ...RouteOption) (*Listener, error)
	}) *Listener {
		return route(t, to, "**/api", func(ctx context.Context, r *Route) error { return r.Abort(ctx) })
	}
	click := func(t *testing.T, p *Page) { do(t, p.GetByRole("button").Click(testContext(t))) }
	for name, run := range map[string]func(t *testing.T, p *Page){
		"of the page": func(t *testing.T, p *Page) {
			openAt(t, p, "/click")
			click(t, p)
			other(t, p)
		},
		"of the context": func(t *testing.T, p *Page) {
			openAt(t, p, "/click")
			click(t, p)
			other(t, p.Context())
		},
		"before a redirect": func(t *testing.T, p *Page) {
			openAt(t, p, "/redirect")
			click(t, p)
			route(t, p, "**/font", func(ctx context.Context, r *Route) error {
				t.Error("the route got a request that a redirect made")
				return r.Continue(ctx)
			})
		},
		"that stops": func(t *testing.T, p *Page) {
			openAt(t, p, "/click")
			l := other(t, p)
			click(t, p)
			l.Stop()
		},
		"beside a listener": func(t *testing.T, p *Page) {
			p.OnRequest(func(*Request) {})
			openAt(t, p, "/click")
			click(t, p)
			other(t, p)
		},
	} {
		t.Run(name, func(t *testing.T) {
			for i := range 12 {
				p := pageOf(t, b, BaseURL(url))
				run(t, p)
				if err := p.Evaluate(within(t, 5*time.Second), "document.fonts.ready.then(() => {})", nil); err != nil {
					t.Fatalf("page %d never got its font: %v", i, err)
				}
				do(t, p.Close())
			}
		})
	}
}

// While a script is on its way, the browser tells of all images and asks for the first ones
// only. A route that starts then must let the others go, wherever their server sends them.
func TestRouteThatStartsDuringAPageLoad(t *testing.T) {
	const images = 20
	b := launchBrowser(t)
	for name, opts := range map[string][]ContextOption{
		"image":  nil,
		"moved":  nil,
		"closed": {Credentials(HTTPCredentials{Username: "ada", Password: "secret", AnyOrigin: true})},
	} {
		t.Run(name, func(t *testing.T) {
			come, release := make(chan struct{}, 10*images), make(chan struct{})
			image := func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Cache-Control", "no-store")
				come <- struct{}{}
			}
			url := serve(t, map[string]http.HandlerFunc{
				"/page": func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "text/html")
					_, _ = io.WriteString(w, "<!doctype html><script src=/a.js></script>")
					for i := range images {
						_, _ = fmt.Fprintf(w, "<img src=/%s?%d>", name, i)
					}
				},
				"/a.js": func(_ http.ResponseWriter, r *http.Request) {
					select {
					case <-release:
					case <-r.Context().Done():
					}
				},
				"/image": image,
				"/moved": func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, "/image?"+r.URL.RawQuery, http.StatusFound)
				},
				"/closed": func(w http.ResponseWriter, r *http.Request) {
					if _, _, ok := r.BasicAuth(); !ok {
						w.Header().Set("WWW-Authenticate", `Basic realm="`+r.URL.RawQuery+`"`)
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					image(w, r)
				},
			})
			for range 10 {
				p := pageOf(t, b, append(opts, BaseURL(url))...)
				loaded := make(chan error, 1)
				go func() {
					_, err := p.Goto(within(t, 5*time.Second), "/page")
					loaded <- err
				}()
				<-come
				route(t, p, "**/api", func(ctx context.Context, r *Route) error { return r.Abort(ctx) })
				release <- struct{}{}
				do(t, <-loaded)
				for range images - 1 {
					<-come
				}
				do(t, p.Close())
			}
		})
	}
}
