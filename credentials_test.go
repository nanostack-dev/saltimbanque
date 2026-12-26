package saltimbanque

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// onlyTo refuses every address but one, and keeps those that were asked for.
type onlyTo struct {
	addr string

	mu    sync.Mutex
	asked map[string]bool
}

func (o *onlyTo) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	o.mu.Lock()
	if o.asked == nil {
		o.asked = map[string]bool{}
	}
	o.asked[addr] = true
	o.mu.Unlock()
	if addr != o.addr {
		return nil, fmt.Errorf("%w: %s is not the proxy", ErrBlocked, addr)
	}
	return (&net.Dialer{}).DialContext(ctx, network, addr)
}

// A context with a proxy of its own reaches this machine only through it, and the dialer
// decides about what goes past the proxy. So does a profile, whose proxy is that of its browser.
func TestContextProxyHasNoWayAround(t *testing.T) {
	contexts := map[string]func(*testing.T, DialFunc, ...ContextOption) *Page{
		"context": func(t *testing.T, dial DialFunc, opts ...ContextOption) *Page {
			p, err := launchBrowser(t, Dialer(dial)).NewPage(testContext(t), opts...)
			do(t, err)
			return p
		},
		"profile": func(t *testing.T, dial DialFunc, opts ...ContextOption) *Page {
			all := []PersistentOption{Dialer(dial)}
			for _, o := range opts {
				all = append(all, o)
			}
			return launchPersistent(t, "", all...).Pages()[0]
		},
	}
	for name, open := range contexts {
		t.Run(name, func(t *testing.T) { hasNoWayAround(t, open) })
		t.Run(name+" with certificates", func(t *testing.T) {
			hasNoWayAround(t, open, ClientCertificates(clientCertificate(t, "alice", "https://shop.test")))
		})
	}
}

func hasNoWayAround(t *testing.T, open func(*testing.T, DialFunc, ...ContextOption) *Page, more ...ContextOption) {
	t.Helper()
	s := startServer(t)
	s.Handle("/", testserver.Route{Body: "<title>through</title>"})
	only := &onlyTo{addr: strings.TrimPrefix(s.Prefix, "http://")}
	p := open(t, only.dial, append(more, IgnoreHTTPSErrors(), Proxy(ProxyServer{URL: s.Prefix, Bypass: []string{"past.test", "10.0.0.0/8"}}))...)
	ctx := testContext(t)
	if _, err := p.Route(ctx, "**/?fetched", func(ctx context.Context, r *Route) error {
		answer, err := r.Fetch(ctx)
		if err != nil {
			return err
		}
		return r.Fulfill(ctx, Reply{From: answer})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.RouteWebSocket(ctx, "**/ws?routed", func(r *WebSocketRoute) { r.ConnectToServer() }); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"127.0.0.1", "localhost", "[::1]", "sub.localhost", "169.254.1.1", "shop.test"} {
		s.Proxied()
		for _, port := range []string{":81", ":443"} {
			address := "http://" + host + port + "/"
			if port == ":443" {
				address = "https://" + host + "/"
			}
			openAt(t, p, address)
			if _, err := p.API().Get(ctx, address); err != nil {
				t.Error(err)
			}
			equal(t, "asked of the proxy", strings.Join(s.Proxied(), " "), host+port)
			openAt(t, p, address+"?fetched")
			if got := s.Proxied(); port == ":81" && !slices.Contains(got, host+port) { // a tunnel stays open
				t.Errorf("fetched with %v", got)
			}
			for _, query := range []string{"ws", "ws?routed"} {
				script[any](t, p, "u => new Promise((done, failed) => { const w = new WebSocket(u); w.onopen = () => { w.close(); done() }; w.onerror = () => failed(new Error('no')) })", "ws"+strings.TrimPrefix(address, "http")+query)
				equal(t, "asked for "+query, strings.Join(s.Proxied(), " "), host+port)
			}
		}
	}
	for _, address := range []string{"http://past.test/", "https://past.test/", "http://10.1.2.3/"} {
		if _, err := p.Goto(ctx, address); !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: %v", address, err)
		}
		if _, err := p.API().Get(ctx, address); !errors.Is(err, ErrBlocked) {
			t.Errorf("API, %s: %v", address, err)
		}
	}
	if err := p.Close(); err != nil {
		t.Error(err)
	}
	only.mu.Lock()
	defer only.mu.Unlock()
	for addr := range only.asked {
		if !slices.Contains([]string{only.addr, "past.test:80", "past.test:443", "10.1.2.3:80"}, addr) {
			t.Errorf("the dialer was asked for %s", addr)
		}
	}
}

func TestProxyErrors(t *testing.T) {
	const secret = "swordfish-1"
	s := startServer(t)
	s.ProxyLogin("ada:other")
	server := ProxyServer{URL: s.Prefix, Username: "ada", Password: secret}
	b := launchBrowser(t, Proxy(server))
	if args := fmt.Sprint(processOf(b).cmd.Args); strings.Contains(args, secret) || strings.Contains(args, base64.StdEncoding.EncodeToString([]byte("ada:"+secret))) {
		t.Errorf("the password is in %s", args)
	}
	gone := ProxyServer{URL: "socks5://127.0.0.1:1"}
	for name, c := range map[string]struct {
		opts []ContextOption
		want string
	}{
		"browser": {nil, "refuses the login"}, "context": {[]ContextOption{Proxy(server)}, "refuses the login"}, "gone": {[]ContextOption{Proxy(gone)}, "127.0.0.1:1"},
	} {
		p, err := b.NewPage(testContext(t), c.opts...)
		if err != nil {
			t.Fatal(err)
		}
		for _, address := range []string{"http://shop.test/", "https://shop.test/"} {
			_, failed := p.Goto(testContext(t), address)
			_, also := p.API().Get(testContext(t), address)
			for _, err := range []error{failed, also} {
				if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), secret) {
					t.Errorf("%s, %s: %v", name, address, err)
				}
			}
			if !errors.Is(failed, ErrNavigation) || errors.Is(failed, ErrBlocked) {
				t.Errorf("%s, %s: %v is of another kind", name, address, failed)
			}
		}
		// What failed before does not explain what fails now.
		if name == "context" {
			s.ProxyLogin("ada:" + secret)
			openAt(t, p, "http://shop.test/empty.html")
			s.Handle("/broken", testserver.Route{Destroy: true})
			if _, err := p.Goto(testContext(t), "http://shop.test/broken"); err == nil || strings.Contains(err.Error(), "login") {
				t.Error(err)
			}
			s.ProxyLogin("ada:other")
		}
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	}
	for _, server := range []ProxyServer{{}, {URL: "socks4://proxy:1080"}, {URL: s.Prefix, Bypass: []string{"a, b"}}} {
		_, launched := Launch(testContext(t), Proxy(server))
		_, made := b.NewContext(testContext(t), Proxy(server))
		_, client := NewAPI(testContext(t), Proxy(server))
		for _, err := range []error{launched, made, client} {
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("%+v: %v", server, err)
			}
		}
	}
}

// A page without a page yet: a browser that is closed leaves no proxy of a context behind.
func TestProxyEndsWithItsContext(t *testing.T) {
	s := startServer(t)
	b := launchBrowser(t)
	var addresses []string
	for range 2 {
		c, err := b.NewContext(testContext(t), Proxy(ProxyServer{URL: s.Prefix}))
		if err != nil {
			t.Fatal(err)
		}
		addresses = append(addresses, c.policy.address())
		if len(addresses) == 1 {
			if err := c.Close(); err != nil {
				t.Error(err)
			}
		}
	}
	if err := b.Close(); err != nil {
		t.Error(err)
	}
	for _, addr := range addresses {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			t.Errorf("the proxy at %s still runs", addr)
		}
	}
}

func TestCredentialsErrors(t *testing.T) {
	p := openPage(t)
	for _, k := range []HTTPCredentials{
		{Username: "a", Password: "b"}, {Origin: "https://a.test", AnyOrigin: true}, {Origin: "a.test"}, {Origin: "https://a.test/path"},
		{Origin: "https://*.a.test"}, {Origin: "ws://a.test"}, {Origin: "https://b\u00fccher.test"}, {Origin: "https://user:hidden@a.test"},
	} {
		_, made := NewAPI(testContext(t), Credentials(k))
		_, page := p.browser.NewPage(testContext(t), Credentials(k))
		for _, err := range []error{made, page, p.Context().SetCredentials(testContext(t), k)} {
			if !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "hidden") {
				t.Errorf("%+v: %v", k, err)
			}
		}
	}
}

// The login reaches what pages load in other processes, and what routes hold up.
// The full browser shows an error of its own for a login that waits, and not what the server says.
func TestCredentialsThatAreRefusedInTheFullBrowser(t *testing.T) {
	t.Parallel()
	b, err := launchTest(testContext(t), Executable(testserver.FullBrowser(t)))
	do(t, err)
	t.Cleanup(func() { do(t, b.Close()) })
	s := startServer(t)
	s.Handle("/closed", testserver.Route{Auth: "ada:swordfish"})
	p := pageOf(t, b, Credentials(HTTPCredentials{Username: "ada", Password: "wrong", Origin: s.Prefix}))
	r, err := p.Goto(testContext(t), s.Prefix+"/closed")
	do(t, err)
	equal(t, "status", r.Status(), http.StatusUnauthorized)
}

func TestCredentialsEverywhere(t *testing.T) {
	s := startServer(t)
	for _, path := range []string{"/closed", "/frame", "/worker.js", "/sw-closed"} {
		s.Handle(path, testserver.Route{Auth: "ada:swordfish", Body: "inside", Header: map[string]string{"Access-Control-Allow-Origin": s.Prefix, "Access-Control-Allow-Credentials": "true"}})
	}
	s.Handle("/frame", testserver.Route{Auth: "ada:swordfish", Body: "<h1>inside</h1>"})
	s.Handle("/worker.js", testserver.Route{Auth: "ada:swordfish", Body: "fetch('/closed').then(r => r.text()).then(t => postMessage(t))", Header: map[string]string{"Content-Type": "text/javascript"}})
	s.Handle("/sw-auth.js", testserver.Route{Header: map[string]string{"Content-Type": "text/javascript"},
		Body: "onactivate = e => e.waitUntil(clients.claim()); onfetch = e => { if (e.request.url.endsWith('/through')) e.respondWith(fetch('/sw-closed')) }"})
	list := []HTTPCredentials{{Username: "ada", Password: "swordfish", Origin: s.Prefix}, {Username: "ada", Password: "swordfish", Origin: s.Cross}}
	for _, routed := range []bool{false, true} {
		p := openPage(t, Credentials(list...))
		if routed {
			if _, err := p.Context().Route(testContext(t), "**/*", func(ctx context.Context, r *Route) error { return r.Continue(ctx) }); err != nil {
				t.Fatal(err)
			}
		}
		openAt(t, p, s.Prefix+"/empty.html")
		equal(t, "service worker", script[string](t, p, `async () => {
			await navigator.serviceWorker.register('/sw-auth.js');
			if (!navigator.serviceWorker.controller)
				await new Promise(done => navigator.serviceWorker.oncontrollerchange = done);
			return (await fetch('/through')).text();
		}`), "inside")
		equal(t, "worker", script[string](t, p, "() => new Promise(done => { new Worker('/worker.js').onmessage = e => done(e.data) })"), "inside")
		equal(t, "another site", script[string](t, p, "u => fetch(u, {credentials: 'include'}).then(r => r.text())", s.Cross+"/closed"), "inside")
		content(t, p, `<iframe src="`+s.Cross+`/frame"></iframe>`)
		if err := Expect(p.FrameLocator("iframe").Locator("h1")).ToHaveText(testContext(t), "inside"); err != nil {
			t.Error(err)
		}
	}
}

func TestCredentialsKeepTheCache(t *testing.T) {
	s := startServer(t)
	s.Handle("/kept.js", testserver.Route{Auth: "ada:swordfish", Header: map[string]string{"Cache-Control": "max-age=1000", "Content-Type": "text/javascript"}})
	p := openPage(t, Credentials(HTTPCredentials{Username: "ada", Password: "swordfish", Origin: s.Prefix}))
	openAt(t, p, s.Prefix+"/empty.html")
	for range 3 {
		script[any](t, p, "() => new Promise(done => { const e = document.createElement('script'); e.src = '/kept.js'; e.onload = () => done(); document.head.append(e) })")
	}
	equal(t, "requests", s.Requests("/kept.js"), 2) // without and with the login
}

func TestCredentialsAreSecrets(t *testing.T) {
	const secret = "swordfish"
	s := startServer(t)
	s.Handle("/bad", testserver.Route{Auth: "ada:" + secret, Status: 500, Body: "you are ada, " + secret})
	p := openPage(t, Credentials(HTTPCredentials{Username: "ada", Password: secret, Origin: s.Prefix, Always: true}))
	ctx, path, har := testContext(t), filepath.Join(t.TempDir(), "trace.zip"), filepath.Join(t.TempDir(), "all.har")
	do(t, p.Context().Tracing().Start(ctx))
	do(t, p.Context().Tracing().StartHAR(ctx, har))
	_, failed := p.API().Get(ctx, s.Prefix+"/bad", FailOnStatus())
	if failed == nil || strings.Contains(failed.Error(), secret) || !strings.Contains(failed.Error(), "you are ada") {
		t.Error(failed)
	}
	openAt(t, p, s.Prefix+"/bad")
	for name, check := range map[string]func(context.Context) error{
		"a text":    func(ctx context.Context) error { return Expect(p.Locator("body")).ToHaveText(ctx, "you are bob") },
		"a content": func(ctx context.Context) error { return ExpectPage(p).ToMatchAriaSnapshot(ctx, "- text: you are bob") },
	} {
		err := check(within(t, 200*time.Millisecond))
		if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "you are ada, ***") {
			t.Errorf("%s: %v", name, err)
		}
	}
	do(t, p.Context().Tracing().StopHAR(ctx))
	if err := p.Context().Tracing().Stop(ctx, path); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte("ada:" + secret))
	for _, file := range []string{"trace.trace", "trace.network"} {
		if _, text := readTrace(t, path, file); strings.Contains(text, secret) || strings.Contains(text, encoded) || !strings.Contains(text, "/bad") {
			t.Errorf("%s has the password: %s", file, text)
		}
	}
	raw, err := os.ReadFile(har)
	do(t, err)
	if text := string(raw); strings.Contains(text, secret) || strings.Contains(text, encoded) || !strings.Contains(text, "you are ada, ***") {
		t.Errorf("the HAR file has the password: %s", text)
	}
}

// Credentials that change while requests run, and end.
func TestSetCredentialsWhileRequestsRun(t *testing.T) {
	s := startServer(t)
	s.Handle("/closed", testserver.Route{Auth: "ada:swordfish", Body: "in"})
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	good := HTTPCredentials{Username: "ada", Password: "swordfish", AnyOrigin: true}
	for i := range 20 {
		var list []HTTPCredentials
		if i%2 == 0 {
			list = append(list, good)
		}
		running := make(chan error, 1)
		go func() {
			var status []int
			err := p.Evaluate(testContext(t), "Promise.all([...Array(10)].map(() => fetch('/empty.html').then(r => r.status)))", &status)
			if err == nil && slices.ContainsFunc(status, func(n int) bool { return n != http.StatusOK }) {
				err = fmt.Errorf("statuses %v", status)
			}
			running <- err
		}()
		if err := errors.Join(p.Context().SetCredentials(testContext(t), list...), <-running); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Context().SetCredentials(testContext(t), good); err != nil {
		t.Fatal(err)
	}
	equal(t, "status", openAt(t, p, s.Prefix+"/closed").Status(), 200)
}

func TestTwoContextsWithTwoProxyLogins(t *testing.T) {
	s := startServer(t)
	s.ProxyLogin("ada:one")
	b := launchBrowser(t)
	server := ProxyServer{URL: s.Prefix, Username: "ada", Password: "one"}
	good := pageOf(t, b, Proxy(server))
	server.Password = "two"
	bad := pageOf(t, b, Proxy(server))
	for range 2 {
		openAt(t, good, "http://shop.test/empty.html")
		if _, err := bad.Goto(testContext(t), "http://shop.test/empty.html"); err == nil || !strings.Contains(err.Error(), "refuses the login") {
			t.Error(err)
		}
	}
	s.ProxyLogin("ada:two")
	openAt(t, bad, "http://shop.test/empty.html")
	if _, err := good.Goto(testContext(t), "http://shop.test/empty.html"); err == nil || !strings.Contains(err.Error(), "refuses the login") {
		t.Error(err)
	}
}

// Each server of a redirect gets its own login, also when the first one wants none.
func TestCredentialsThroughRedirects(t *testing.T) {
	s := startServer(t)
	s.Handle("/open", testserver.Route{Status: 302, Header: map[string]string{"Location": s.Cross + "/second"}})
	s.Handle("/first", testserver.Route{Auth: "ada:one", Status: 302, Header: map[string]string{"Location": s.Cross + "/second"}})
	s.Handle("/second", testserver.Route{Auth: "eve:two", Body: "in"})
	second := HTTPCredentials{Username: "eve", Password: "two", Origin: s.Cross}
	for path, list := range map[string][]HTTPCredentials{"/open": {second}, "/first": {{Username: "ada", Password: "one", Origin: s.Prefix}, second}} {
		p := openPage(t, Credentials(list...))
		if r := openAt(t, p, s.Prefix+path); r.Status() != 200 || r.URL() != s.Cross+"/second" {
			t.Errorf("%s: %d from %s", path, r.Status(), r.URL())
		}
		r, err := p.API().Get(testContext(t), s.Prefix+path)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "API", r.Status(), 200)
		p = openPage(t, Credentials(list[:len(list)-1]...))
		equal(t, "without the second login", openAt(t, p, s.Prefix+path).Status(), 401)
	}
}
