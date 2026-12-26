package saltimbanque

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func newAPI(t *testing.T, opts ...APIOption) *APIContext {
	t.Helper()
	api, err := NewAPI(testContext(t), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := api.Close(); err != nil {
			t.Error(err)
		}
	})
	return api
}

func get(t *testing.T, api *APIContext, address string, opts ...RequestOption) *APIResponse {
	t.Helper()
	answer, err := api.Get(testContext(t), address, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

// raw answers each connection with fn, which gets the first request as it came.
func raw(t *testing.T, fn func(c net.Conn, request string)) (address string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var head strings.Builder
				for from := bufio.NewReader(c); ; {
					line, err := from.ReadString('\n')
					if err != nil {
						return
					}
					if head.WriteString(line); line == "\r\n" {
						break
					}
				}
				fn(c, head.String())
			}()
		}
	}()
	return "http://" + l.Addr().String()
}

// hosts sends all names to one server, which sees the name in the header Host.
func hosts(s *testserver.Server) APIOption {
	return Dialer(func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(s.Cross, "http://"))
	})
}

func sentCookie(t *testing.T, api *APIContext, address string) string {
	t.Helper()
	var sent struct{ Headers map[string]string }
	if err := get(t, api, address).JSON(&sent); err != nil {
		t.Fatal(err)
	}
	return sent.Headers["cookie"]
}

// As in library/global-fetch-cookie.spec.ts of Playwright, FE-066 to FE-073.
func TestAPIMethods(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("X-Method", r.Method) }))
	defer s.Close()
	api, err := NewAPI(testContext(t))
	do(t, err)
	defer api.Close()
	for want, send := range map[string]func(context.Context, string, ...RequestOption) (*APIResponse, error){
		"GET": api.Get, "HEAD": api.Head, "POST": api.Post, "PUT": api.Put, "PATCH": api.Patch, "DELETE": api.Delete,
	} {
		answer, err := send(testContext(t), s.URL)
		do(t, err)
		equal(t, want, answer.Headers().Get("X-Method"), want)
	}
}

func TestAPICookiesOfOtherHosts(t *testing.T) {
	s := startServer(t)
	s.Handle("/set", testserver.Route{Header: map[string]string{"Set-Cookie": "own=1\nall=2; domain=.ONE.com\nbad=3; domain=com\nother=4; domain=two.com\nsafe=5; secure"}})
	api := newAPI(t, hosts(s))
	get(t, api, "http://a.One.com/set")
	for host, want := range map[string]string{
		"a.one.com": "own=1; all=2", "A.ONE.COM": "own=1; all=2", "one.com": "all=2", "b.a.one.com": "all=2", "two.com": "", "aone.com": "", "com": "",
	} {
		equal(t, "cookies for "+host, sentCookie(t, api, "http://"+host+"/echo"), want)
	}
	get(t, api, "http://x.localhost/set")
	equal(t, "a secure one on this machine", sentCookie(t, api, "http://x.localhost/echo"), "own=1; safe=5")
}

func TestSetCookieHeader(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	const session, over = -1, 0
	for _, c := range []struct {
		from, line string
		want       *driver.Cookie
	}{
		{"http://h.test/a/b", "n=v", &driver.Cookie{Name: "n", Value: "v", Domain: "h.test", Path: "/a", Expires: session}},
		{"http://h.test/a/", " n = v w ; ", &driver.Cookie{Name: "n", Value: "v w", Domain: "h.test", Path: "/a", Expires: session}},
		{"http://h.test/a", "n=v; Path=relative; HttpOnly; SECURE; samesite=none", &driver.Cookie{Name: "n", Value: "v", Domain: "h.test", Path: "/", Expires: session, HTTPOnly: true, Secure: true, SameSite: "None"}},
		{"http://h.test/", "v", &driver.Cookie{Value: "v", Domain: "h.test", Path: "/", Expires: session}},
		{"http://h.test/", "n=v; domain=h.test", &driver.Cookie{Name: "n", Value: "v", Domain: ".h.test", Path: "/", Expires: session}},
		{"http://h.test/", "n=v; domain=", &driver.Cookie{Name: "n", Value: "v", Domain: "h.test", Path: "/", Expires: session}},
		{"http://127.0.0.1/", "n=v; domain=127.0.0.1", &driver.Cookie{Name: "n", Value: "v", Domain: "127.0.0.1", Path: "/", Expires: session}},
		{"http://[::1]/", "n=v", &driver.Cookie{Name: "n", Value: "v", Domain: "[::1]", Path: "/", Expires: session}},
		{"http://localhost/", "n=v; domain=.localhost", &driver.Cookie{Name: "n", Value: "v", Domain: "localhost", Path: "/", Expires: session}},
		{"http://h.test/", "n=v; max-age=10; expires=Thu, 01 Jan 1970 00:00:00 GMT", &driver.Cookie{Name: "n", Value: "v", Domain: "h.test", Path: "/", Expires: float64(now.Unix() + 10)}},
		{"http://h.test/", "n=v; max-age=99999999999999999", &driver.Cookie{Name: "n", Value: "v", Domain: "h.test", Path: "/", Expires: float64(now.Unix() + 100*365*24*3600)}},
		{"http://h.test/", "n=v; expires=Sun, 04-Jan-26 01:02:03 GMT", &driver.Cookie{Name: "n", Value: "v", Domain: "h.test", Path: "/", Expires: float64(time.Date(2026, 1, 4, 1, 2, 3, 0, time.UTC).Unix())}},
		{"http://h.test/", "n=v; expires=Jan 4 01:02:03 1994", &driver.Cookie{Name: "n", Value: "v", Domain: "h.test", Path: "/", Expires: over}},
		{"http://h.test/", "n=v; expires=tomorrow", &driver.Cookie{Name: "n", Value: "v", Domain: "h.test", Path: "/", Expires: session}},
		{"http://a.h.test/", "n=v; domain=b.h.test", nil},
		{"http://a.h.test/", "n=v; domain=test", nil},
		{"http://127.0.0.1/", "n=v; domain=0.0.1", nil},
		{"http://h.test/", "", nil},
		{"http://h.test/", "=; path=/", nil},
	} {
		from, err := url.Parse(c.from)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := parseSetCookie(c.line, from, now)
		if ok != (c.want != nil) || ok && got != *c.want {
			t.Errorf("%s from %s: got %+v, %v", c.line, c.from, got, ok)
		}
	}
}

func TestAPIKeepsTheSpellingOfHeaders(t *testing.T) {
	heads := make(chan string, 2)
	address := raw(t, func(c net.Conn, request string) {
		heads <- request
		_, _ = c.Write([]byte("HTTP/1.1 200 Fine by me\r\nx-Custom: 1\r\nContent-Length: 2\r\n\r\nok"))
	})
	api := newAPI(t, Headers(http.Header{"x-lower": {"a"}, "X-UPPER": {"b", "c"}}))
	answer := get(t, api, address, Headers(http.Header{"user-agent": {"mine"}, "x-latin": {"é"}}))
	head := <-heads
	for _, line := range []string{"x-lower: a", "X-UPPER: b, c", "User-Agent: mine", "x-latin: \xe9", "Host: " + strings.TrimPrefix(address, "http://")} {
		if strings.Count(head, line+"\r\n") != 1 {
			t.Errorf("no line %q in\n%s", line, head)
		}
	}
	if n := strings.Count(strings.ToLower(head), "user-agent"); n != 1 {
		t.Errorf("%d user agents in\n%s", n, head)
	}
	equal(t, "text of the status", answer.StatusText(), "Fine by me")
}

// Nothing may go around the dialer: no variable of the environment, and no other name for
// this machine.
func TestAPIGoesThroughTheDialer(t *testing.T) {
	s := startServer(t)
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	s.Handle("/leave", testserver.Route{Redirect: "http://blocked.example/"})
	var mu sync.Mutex
	var asked []string
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		asked = append(asked, addr)
		mu.Unlock()
		if !strings.HasSuffix(addr, strings.TrimPrefix(s.Prefix, "http://localhost")) {
			return nil, fmt.Errorf("%w: %s is on the list", ErrBlocked, addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	b := launchBrowser(t, Dialer(dial))
	p := pageOf(t, b)
	for name, api := range map[string]*APIContext{"page": p.API(), "alone": newAPI(t, Dialer(dial))} {
		asked = nil
		equal(t, name, get(t, api, s.Prefix+"/simple.json").Status(), 200)
		if want := []string{strings.TrimPrefix(s.Prefix, "http://")}; !slices.Equal(asked, want) {
			t.Errorf("%s: the dialer was asked for %q", name, asked)
		}
		for _, address := range []string{"http://127.0.0.1/", "http://[::1]/", "https://blocked.example/", s.Prefix + "/leave"} {
			if _, err := api.Get(testContext(t), address, MaxRetries(3)); !errors.Is(err, ErrBlocked) {
				t.Errorf("%s, %s: %v", name, address, err)
			}
		}
	}
}

func TestAPIErrors(t *testing.T) {
	s := startServer(t)
	s.Handle("/broken", testserver.Route{Destroy: true})
	s.Handle("/slow", testserver.Route{Stall: true})
	s.Handle("/half", testserver.Route{Breaks: 1, Cut: true, Body: "some text"})
	s.Handle("/brotli", testserver.Route{Header: map[string]string{"Content-Encoding": "br"}, Body: "packed"})
	s.Handle("/bad", testserver.Route{Status: 500, Body: strings.Repeat("x", 5000)})
	s.Handle("/to-ftp", testserver.Route{Redirect: "ftp://h.test/"})
	api := newAPI(t, BaseURL(s.Prefix), Timeouts(300*time.Millisecond, 0))
	for _, c := range []struct {
		address string
		opts    []RequestOption
		kind    error
		texts   string
	}{
		{"/broken", nil, nil, "closed the connection without an answer"},
		{"/slow", nil, context.DeadlineExceeded, "no answer has come (timed out)"},
		{"/half", nil, nil, "broke off"},
		{"/brotli", nil, nil, `"br"|Accept-Encoding`},
		{"/bad", []RequestOption{FailOnStatus()}, ErrExpectation, "500 Internal Server Error\nxxx|..."},
		{"/to-ftp", nil, nil, "ftp://h.test/"},
		{s.HTTPS + "/", nil, nil, "IgnoreHTTPSErrors"},
		{"http://", nil, ErrInvalid, "no host"},
		{"ftp://h.test/", nil, ErrInvalid, "http and https"},
		{"/", []RequestOption{MaxRetries(-1)}, ErrInvalid, "MaxRetries"},
		{"/", []RequestOption{MaxRedirects(-1)}, ErrInvalid, "MaxRedirects"},
		{"/", []RequestOption{JSONBody(func() {})}, ErrInvalid, "json"},
		{"/", []RequestOption{JSONBody(1), FormBody(nil)}, ErrInvalid, "one body"},
		{"/", []RequestOption{Headers(http.Header{"a b": {"c"}})}, ErrInvalid, `"a b"`},
		{"/", []RequestOption{Headers(http.Header{"a": {"b\r\nc: d"}})}, ErrInvalid, "header a"},
		{"/", []RequestOption{MultipartBody(nil, map[string]File{"f": {Body: strings.NewReader("x")}})}, ErrInvalid, "Name"},
		{"/", []RequestOption{MultipartBody(nil, map[string]File{"f": {Path: "none", Body: strings.NewReader("x")}})}, ErrInvalid, "not both"},
		{"/", []RequestOption{MultipartBody(nil, map[string]File{"f": {Path: filepath.Join(t.TempDir(), "none")}})}, ErrInvalid, "none"},
	} {
		answer, err := api.Get(context.Background(), c.address, c.opts...) // the limit is that of Timeouts
		if err == nil || answer != nil {
			t.Errorf("%s: no error", c.address)
			continue
		}
		if c.kind != nil && !errors.Is(err, c.kind) {
			t.Errorf("%s: %v is not %v", c.address, err, c.kind)
		}
		for text := range strings.SplitSeq(c.texts, "|") {
			if !strings.Contains(err.Error(), text) || len(err.Error()) > 1500 {
				t.Errorf("%s: %v has no %q", c.address, err, text)
			}
		}
	}
	for _, method := range []string{"", "A B", "GET\r\n"} {
		if _, err := api.Fetch(testContext(t), method, "/"); !errors.Is(err, ErrInvalid) {
			t.Errorf("method %q: %v", method, err)
		}
	}
	if _, err := NewAPI(testContext(t), MaxRedirects(-1)); !errors.Is(err, ErrInvalid) {
		t.Error(err)
	}
	if err := ExpectResponse(nil).ToBeOK(); !errors.Is(err, ErrInvalid) {
		t.Error(err)
	}
	if err := get(t, api, "/simple.json").JSON(new(int)); err == nil {
		t.Error("an object is no number")
	}
}

func TestAPISecrets(t *testing.T) {
	const secret = "hunter2-and-more"
	s := startServer(t)
	s.Handle("/bad", testserver.Route{Status: 500, Body: "you are " + secret})
	p := openPage(t, BaseURL(s.Prefix))
	p.Context().AddSecrets(secret)
	alone := newAPI(t, BaseURL(s.Prefix))
	alone.AddSecrets(secret)
	for name, api := range map[string]*APIContext{"page": p.API(), "alone": alone} {
		ctx, path := testContext(t), filepath.Join(t.TempDir(), "trace.zip")
		if err := api.Tracing().Start(ctx); err != nil {
			t.Fatal(err)
		}
		_, failed := api.Get(ctx, "/bad?token="+secret, FailOnStatus())
		answer, err := api.Post(ctx, "/bad?token="+secret, JSONBody(secret), Headers(http.Header{"Authorization": {"Bearer " + secret}}))
		if err != nil {
			t.Fatal(err)
		}
		if err := api.Tracing().Stop(ctx, path); err != nil {
			t.Fatal(err)
		}
		for what, text := range map[string]string{"FailOnStatus": fmt.Sprint(failed), "ToBeOK": fmt.Sprint(ExpectResponse(answer).ToBeOK()), "JSON": fmt.Sprint(answer.JSON(nil))} {
			if strings.Contains(text, secret) || text == "<nil>" {
				t.Errorf("%s, %s: %s", name, what, text)
			}
		}
		if !strings.Contains(fmt.Sprint(failed), "500 Internal Server Error") {
			t.Error(failed)
		}
		for _, file := range []string{"trace.trace", "trace.network"} {
			if _, text := readTrace(t, path, file); strings.Contains(text, secret) || !strings.Contains(text, "/bad") {
				t.Errorf("%s, %s: %s", name, file, text)
			}
		}
	}
}

func TestAPITrace(t *testing.T) {
	s := startServer(t)
	s.Handle("/a", testserver.Route{Redirect: "/echo?x=1", Header: map[string]string{"Set-Cookie": "k=v"}})
	s.Handle("/broken", testserver.Route{Destroy: true})
	api := newAPI(t, BaseURL(s.Prefix))
	ctx, path := testContext(t), filepath.Join(t.TempDir(), "trace.zip")
	if err := api.Tracing().Start(ctx, TraceTitle("calls")); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Post(ctx, "/a", FormBody(url.Values{"f": {"1"}})); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Get(ctx, "/broken"); err == nil {
		t.Fatal("no error")
	}
	if err := api.Tracing().Stop(ctx, path); err != nil {
		t.Fatal(err)
	}
	var got []string
	entries, _ := readTrace(t, path, "trace.network")
	for _, e := range entries {
		entry := e["snapshot"].(map[string]any)
		q, a := entry["request"].(map[string]any), entry["response"].(map[string]any)
		got = append(got, fmt.Sprintf("%v %v %v %v %v", q["method"], strings.TrimPrefix(q["url"].(string), s.Prefix), len(q["cookies"].([]any)), a["status"], entry["_apiRequestRef"]))
	}
	same(t, "requests", got, []string{"POST /a 0 302 client@1", "GET /echo?x=1 1 200 client@1", "GET /broken 1 -1 client@1"})
	var titles []string
	events, _ := readTrace(t, path, "trace.trace")
	for _, e := range events {
		if e["type"] == "before" {
			titles = append(titles, e["title"].(string))
		}
	}
	same(t, "actions", titles, []string{"fetch POST /a", "fetch GET /broken"})
}

func TestAPIFilesOfAForm(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("from a file"), 0o600); err != nil {
		t.Fatal(err)
	}
	var got [][3]string
	s := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			return
		}
		for _, name := range []string{"one", "two", "three"} {
			f, h, err := r.FormFile(name)
			if err != nil {
				t.Error(err)
				continue
			}
			var text bytes.Buffer
			_, _ = text.ReadFrom(f)
			got = append(got, [3]string{h.Filename, h.Header.Get("Content-Type"), text.String()})
		}
	}))
	defer s.Close()
	_, err := newAPI(t).Post(testContext(t), s.URL, MultipartBody(nil, map[string]File{
		"one": {Path: path}, "two": {Name: "a.unknown-kind", Body: strings.NewReader("x")}, "three": {Name: "b.txt", MIMEType: "text/special"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	same(t, "files", got, [][3]string{{"notes.txt", "text/plain; charset=utf-8", "from a file"}, {"a.unknown-kind", "application/octet-stream", "x"}, {"b.txt", "text/special", ""}})
}

// A small answer can hold a large one.
func TestAPILimitsTheAnswer(t *testing.T) {
	var packed bytes.Buffer
	w := gzip.NewWriter(&packed)
	zeros := make([]byte, 1<<20)
	for range maxAnswer>>20 + 1 {
		_, _ = w.Write(zeros)
	}
	_ = w.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(packed.Bytes())
	}))
	defer s.Close()
	if _, err := newAPI(t).Get(testContext(t), s.URL); err == nil || !strings.Contains(err.Error(), "larger than 100 MB") {
		t.Error(err)
	}
}

func TestAPIStateInAFile(t *testing.T) {
	s := startServer(t)
	s.Handle("/set", testserver.Route{Header: map[string]string{"Set-Cookie": "a=b; max-age=1000\nc=d"}})
	given := &StorageState{Origins: []OriginStorage{{Origin: "https://h.test", LocalStorage: []NameValue{{"n", "v"}}}}}
	api := newAPI(t, WithStorageState(given))
	get(t, api, s.Prefix+"/set")
	state, err := api.StorageState(testContext(t))
	path := filepath.Join(t.TempDir(), "state.json")
	if err = errors.Join(err, state.Save(path)); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadStorageState(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(state, loaded) || len(loaded.Cookies) != 2 || len(loaded.Origins) != 1 {
		t.Errorf("got %+v, want %+v", loaded, state)
	}
	equal(t, "cookies", sentCookie(t, newAPI(t, WithStorageState(loaded)), s.Prefix+"/echo"), "a=b; c=d")
}

func TestLoginInTheAddress(t *testing.T) {
	s := startServer(t)
	s.Handle("/closed", testserver.Route{Auth: "ada:p@ss", Body: "in"})
	address := strings.Replace(s.Prefix, "http://", "http://ada:p%40ss@", 1) + "/closed"
	answer := get(t, newAPI(t), address)
	equal(t, "status", answer.Status(), 200)
	equal(t, "address", answer.URL(), s.Prefix+"/closed")
	if _, err := newAPI(t).Get(testContext(t), address+"\x7f"); err == nil || strings.Contains(err.Error(), "p%40ss") {
		t.Error(err)
	}
}

// Many requests at once, with connections that are used again, while the client closes.
func TestAPIAtTheSameTime(t *testing.T) {
	s := startServer(t)
	s.Handle("/set", testserver.Route{Header: map[string]string{"Set-Cookie": "a=b"}})
	s.Handle("/slow", testserver.Route{Stall: true})
	api, err := NewAPI(testContext(t), BaseURL(s.Prefix))
	if err != nil {
		t.Fatal(err)
	}
	var all sync.WaitGroup
	for i := range 40 {
		all.Go(func() {
			answer, err := api.Get(testContext(t), []string{"/set", "/echo"}[i%2])
			if err != nil || answer.Status() != 200 || answer.Timing().ResponseEnd < answer.Timing().ResponseStart {
				t.Error(err)
			}
		})
	}
	all.Wait()
	for range 5 {
		all.Go(func() {
			if _, err := api.Get(testContext(t), "/slow"); !errors.Is(err, ErrClosed) {
				t.Error(err)
			}
		})
	}
	if err := s.WaitRequest(testContext(t), "/slow"); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(api.Close(), api.Close()); err != nil {
		t.Error(err)
	}
	all.Wait()
	if _, err := api.StorageState(testContext(t)); err != nil {
		t.Error(err)
	}
}

func TestAPIOfAContextThatLosesItsBrowser(t *testing.T) {
	s := startServer(t)
	s.Handle("/slow", testserver.Route{Stall: true})
	b := launchBrowser(t)
	p := pageOf(t, b)
	failed := make(chan error, 1)
	go func() {
		_, err := p.API().Get(context.Background(), s.Prefix+"/slow")
		failed <- err
	}()
	if err := s.WaitRequest(testContext(t), "/slow"); err != nil {
		t.Fatal(err)
	}
	_ = processOf(b).cmd.Process.Kill()
	select {
	case err := <-failed:
		if !errors.Is(err, ErrClosed) {
			t.Error(err)
		}
	case <-testContext(t).Done():
		t.Fatal("the request still waits")
	}
}

// The API client of a page and of a route costs nothing before its first call, and no route
// sees what it sends.
func TestRouteFetch(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	calls := make(chan string, 10)
	if _, err := p.Context().Route(testContext(t), "**/*", func(ctx context.Context, r *Route) error {
		calls <- r.Request().Method()
		answer, err := r.Fetch(ctx, Overrides{Method: "PUT", Headers: http.Header{"X-Only": {"1"}}, Body: []byte("mine")}, Query(url.Values{"q": {"1"}}))
		if err != nil {
			return err
		}
		return r.Fulfill(ctx, Reply{From: answer, JSON: map[string]any{"got": answer.Text()}})
	}); err != nil {
		t.Fatal(err)
	}
	got := script[[]string](t, p, "() => fetch('/echo', {method: 'POST', body: 'theirs'}).then(async r => [r.headers.get('content-type'), JSON.parse((await r.json()).got).body])")
	same(t, "answer", got, []string{"application/json", "mine"})
	equal(t, "calls", len(calls), 1)
	equal(t, "only", <-calls, "POST")
}

func TestRouteFetchWithoutTheBody(t *testing.T) {
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	seen := make(chan error, 1)
	if _, err := p.Route(testContext(t), "**/echo", func(ctx context.Context, r *Route) error {
		_, err := r.Fetch(ctx)
		seen <- err
		answer, err := r.Fetch(ctx, RawBody("text/plain", []byte("short")))
		if err != nil {
			return err
		}
		return r.Fulfill(ctx, Reply{From: answer})
	}); err != nil {
		t.Fatal(err)
	}
	got := script[string](t, p, "() => fetch('/echo', {method: 'POST', body: 'x'.repeat(9 << 20)}).then(r => r.json()).then(r => r.body)")
	equal(t, "body", got, "short")
	if err := <-seen; !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "Continue") {
		t.Error(err)
	}
}

// As in library/global-fetch.spec.ts of Playwright, FE-051.
func TestAPIServerThatDoesNotRead(t *testing.T) {
	address := raw(t, func(c net.Conn, _ string) {
		_, _ = c.Write([]byte("HTTP/1.1 413 Too large\r\nContent-Length: 2\r\n\r\nno"))
	})
	answer, err := newAPI(t).Post(testContext(t), address, RawBody("", bytes.Repeat([]byte("x"), 20<<20)))
	if err == nil && (answer.Status() != 413 || answer.Text() != "no") || err != nil && !isBroken(err) {
		t.Error(answer, err)
	}
}

// Neither the names of this machine nor its two addresses change what a client reaches.
func TestAPIAddressesOfThisMachine(t *testing.T) {
	s := startServer(t)
	port := strings.TrimPrefix(s.Prefix, "http://localhost:")
	api := newAPI(t)
	for _, host := range []string{"localhost", "127.0.0.1", "[::1]"} {
		if host == "[::1]" {
			c, err := net.Dial("tcp", "[::1]:"+port)
			if err != nil {
				continue // this machine has no IPv6
			}
			_ = c.Close()
		}
		answer := get(t, api, "http://"+host+":"+port+"/echo")
		equal(t, "host", answer.URL(), "http://"+host+":"+port+"/echo")
	}
	equal(t, "without a protocol", get(t, api, "localhost:"+port+"/empty.html").Status(), 200)
}
