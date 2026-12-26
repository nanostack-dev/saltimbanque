package saltimbanque

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/proctree"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
	"github.com/nanostack-dev/saltimbanque/internal/websocket"
)

func freePort(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	do(t, err)
	return ln
}

func serveBrowsers(t *testing.T, opts ...ServeOption) *Server {
	t.Helper()
	testserver.Browser(t)
	s, err := Serve(freePort(t), opts...)
	do(t, err)
	t.Cleanup(func() { do(t, s.Close()) })
	return s
}

func connectTo(t *testing.T, endpoint string, opts ...ConnectOption) *Browser {
	t.Helper()
	b, err := Connect(testContext(t), endpoint, opts...)
	do(t, err)
	t.Cleanup(func() { do(t, b.Close()) })
	return b
}

func TestServe(t *testing.T) {
	s := serveBrowsers(t, WorkDir(t.TempDir()))
	b := connectTo(t, s.Endpoint())
	p := pageOf(t, b)
	content(t, p, "<button onclick='document.title = 1'>x</button>")
	do(t, p.Locator("button").Click(testContext(t)))
	equal(t, "title", script[string](t, p, "document.title"), "1")
	equal(t, "name", b.Name(), Chromium)

	_, err := Connect(testContext(t), s.Endpoint())
	errorHas(t, err, "503", "all browsers are in use, and MaxClients is 1")
	if strings.Contains(err.Error(), s.path[1:]) {
		t.Errorf("the secret is in %v", err)
	}
	do(t, b.Close())
	do(t, b.Close())
	eventually(t, "a free place", func() bool { return len(s.places) == 0 })
	left, err := os.ReadDir(s.cfg.launch.workDir)
	do(t, err)
	equal(t, "directories that are left", len(left), 0)

	again := connectTo(t, s.Endpoint())
	p = pageOf(t, again)
	do(t, s.Close())
	<-s.Done()
	<-again.Done()
	_, err = p.Goto(testContext(t), "about:blank")
	failsWith(t, err, ErrClosed)
	eventually(t, "the reason", func() bool {
		_, err := again.NewContext(testContext(t))
		return err != nil && strings.Contains(err.Error(), "the server is closed")
	})
	_, err = Connect(testContext(t), s.Endpoint())
	if err == nil {
		t.Error("the server is closed")
	}
}

func TestServeIsCareful(t *testing.T) {
	for name, opts := range map[string][]ServeOption{
		"Dialer":          {Dialer((&net.Dialer{}).DialContext)},
		"SlowMo":          {SlowMo(time.Second)},
		"MaxClients of 0": {MaxClients(0)},
	} {
		ln := freePort(t)
		_, err := Serve(ln, opts...)
		failsWith(t, err, ErrInvalid, name)
		do(t, ln.Close())
	}
	open, err := net.Listen("tcp", ":0")
	do(t, err)
	defer open.Close()
	_, err = Serve(open)
	failsWith(t, err, ErrInvalid, "AllowHosts", "your rights")
	_, err = Serve(freePort(t), Executable("/nowhere"))
	errorHas(t, err, "/nowhere")

	s := serveBrowsers(t, AllowHosts("browsers.test"))
	secret := "http" + strings.TrimPrefix(s.Endpoint(), "ws")
	for name, c := range map[string]struct {
		url, host, origin string
		want              int
	}{
		"no WebSocket":      {url: secret, want: http.StatusUpgradeRequired},
		"a wrong path":      {url: secret[:len(secret)-1] + "x", want: http.StatusNotFound},
		"a longer path":     {url: secret + "x", want: http.StatusNotFound},
		"the root":          {url: strings.TrimSuffix(secret, s.path), want: http.StatusNotFound},
		"a file of nobody":  {url: secret + "/a/b", want: http.StatusNotFound},
		"a page":            {url: secret, origin: "https://evil.test", want: http.StatusForbidden},
		"another name":      {url: secret, host: "evil.test", want: http.StatusForbidden},
		"another address":   {url: secret, host: "10.0.0.1:80", want: http.StatusForbidden},
		"localhost":         {url: secret, host: "localhost:80", want: http.StatusUpgradeRequired},
		"the name it knows": {url: secret, host: "Browsers.test", want: http.StatusUpgradeRequired},
	} {
		req, err := http.NewRequestWithContext(testContext(t), http.MethodGet, c.url, nil)
		do(t, err)
		if c.host != "" {
			req.Host = c.host
		}
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		res, err := http.DefaultClient.Do(req)
		do(t, err)
		do(t, res.Body.Close())
		if res.StatusCode != c.want {
			t.Errorf("%s: %d, want %d", name, res.StatusCode, c.want)
		}
	}
}

func TestConnectFailures(t *testing.T) {
	quiet := freePort(t)
	defer quiet.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "go away", http.StatusForbidden) }))
	defer other.Close()
	short, cancel := context.WithTimeout(testContext(t), 300*time.Millisecond)
	defer cancel()
	_, err := Connect(short, "ws://"+quiet.Addr().String()+"/secret")
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "secret") {
		t.Error(err)
	}
	_, err = Connect(testContext(t), "ws"+strings.TrimPrefix(other.URL, "http"))
	errorHas(t, err, "403", "go away")
	for _, endpoint := range []string{"", "localhost:1", "http://localhost", "ws://", "ws://[", ":"} {
		_, err := Connect(testContext(t), endpoint)
		failsWith(t, err, ErrInvalid, "ws://")
	}
	newer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, http.Header{headerBrowser: {"chromium"}, headerVersion: {"2"}})
		do(t, err)
		_, _ = c.Next()
	}))
	defer newer.Close()
	_, err = Connect(testContext(t), "ws"+strings.TrimPrefix(newer.URL, "http"))
	failsWith(t, err, ErrUnsupported, "the same version")
	plain := startServer(t)
	_, err = Connect(testContext(t), "ws"+strings.TrimPrefix(plain.Prefix, "http")+"/ws")
	failsWith(t, err, ErrInvalid, "ConnectChromium")
}

// Files go to the other machine and come back.
func TestFilesOfAConnectedBrowser(t *testing.T) {
	s, srv := serveBrowsers(t), startServer(t)
	b := connectTo(t, s.Endpoint(), WorkDir(t.TempDir()))
	p := pageOf(t, b, RecordVideo())
	ctx, dir := testContext(t), t.TempDir()
	at := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	do(t, os.MkdirAll(filepath.Join(dir, "folder/inner"), 0o700))
	for name, text := range map[string]string{"a%20b é.txt": "first", "folder/one.txt": "one", "folder/inner/two.txt": "two"} {
		do(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
		do(t, os.Chtimes(filepath.Join(dir, name), at, at))
	}
	content(t, p, "<input type=file><input type=file webkitdirectory>")
	do(t, p.Locator("input").First().SetInputFiles(ctx, File{Path: filepath.Join(dir, "a%20b é.txt")}))
	got := script[[]any](t, p, `async () => { const f = document.querySelector('input').files[0]; return [f.name, await f.text(), f.lastModified]; }`)
	if len(got) != 3 || got[0] != "a%20b é.txt" || got[1] != "first" || got[2] != float64(at.UnixMilli()) {
		t.Errorf("%q", got)
	}
	do(t, p.Locator("input").Last().SetInputFiles(ctx, File{Path: filepath.Join(dir, "folder")}))
	got = script[[]any](t, p, `async () => { const all = []; for (const f of document.querySelectorAll('input')[1].files) all.push(f.webkitRelativePath + '=' + await f.text()); return all.sort(); }`)
	if len(got) != 2 || got[0] != "folder/inner/two.txt=two" || got[1] != "folder/one.txt=one" {
		t.Errorf("%q", got)
	}

	srv.Handle("/file", testserver.Route{Header: map[string]string{"Content-Disposition": "attachment; filename=big.bin"}, Body: strings.Repeat("x", 3<<20)})
	content(t, p, "<a href='"+srv.Prefix+"/file'>get</a>")
	d, err := p.Download(ctx, func(ctx context.Context) error { return p.Locator("a").Click(ctx) })
	do(t, err)
	do(t, d.SaveAs(ctx, filepath.Join(dir, "big.bin")))
	info, err := os.Stat(filepath.Join(dir, "big.bin"))
	do(t, err)
	equal(t, "size", info.Size(), 3<<20)
	in, err := d.Open(ctx)
	do(t, err)
	_, err = io.Copy(io.Discard, in)
	do(t, errors.Join(err, in.Close()))
	do(t, d.Delete(ctx))
	_, err = d.Open(ctx)
	errorHas(t, err, "deleted")

	var proc *process
	s.mu.Lock()
	for _, proc = range s.lent {
	}
	s.mu.Unlock()
	do(t, p.Close())
	left, err := os.ReadDir(proc.downloads)
	do(t, err)
	equal(t, "files that are left on the server", len(left), 0)
	do(t, p.Video().SaveAs(ctx, filepath.Join(dir, "a.mp4")))

	_, err = b.NewContext(ctx, Proxy(ProxyServer{URL: "http://127.0.0.1:1"}))
	failsWith(t, err, ErrUnsupported, "Serve")
}

// A path cannot lead out of the directory of the browser.
func TestFilesOfAServerStayInside(t *testing.T) {
	s := serveBrowsers(t)
	b := connectTo(t, s.Endpoint())
	files := b.host.files().(*remoteFiles)
	ctx := testContext(t)
	dir, err := files.MakeDir(ctx, "a-")
	do(t, err)
	for _, path := range []string{"/../../../etc/passwd", "/../../saltimbanque.lock"} {
		if f, err := files.Open(ctx, dir+path); err == nil {
			t.Errorf("%s can be read", path)
			_ = f.Close()
		}
		if err := files.do(ctx, http.MethodPut, dir+path, nil, strings.NewReader("x")); err == nil {
			t.Errorf("%s can be written", path)
		}
	}
	_, err = files.Open(ctx, "/etc/passwd")
	failsWith(t, err, ErrInvalid)
	_, err = files.List(dir + "/none")
	failsWith(t, err, os.ErrNotExist)
}

func TestConnectionThatEnds(t *testing.T) {
	s := serveBrowsers(t, MaxClients(2))
	b := connectTo(t, s.Endpoint())
	p := pageOf(t, b)
	var proc *process
	s.mu.Lock()
	for _, proc = range s.lent {
	}
	s.mu.Unlock()
	proctree.Kill(proc.cmd.Process)
	<-b.Done()
	eventually(t, "the reason", func() bool {
		_, err := p.Title(testContext(t))
		return errors.Is(err, ErrClosed) && strings.Contains(err.Error(), "the browser has ended")
	})

	// The client goes away without a word, and its browser ends.
	other := connectTo(t, s.Endpoint())
	_ = other.host.(*remote).ws.Close(1001, "")
	<-other.Done()
	eventually(t, "free places", func() bool { return len(s.places) == 0 })
}

func TestConnectSlowMo(t *testing.T) {
	s := serveBrowsers(t)
	p := pageOf(t, connectTo(t, s.Endpoint(), SlowMo(200*time.Millisecond), ConnectHeaders(http.Header{"X-Test": {"a"}})))
	content(t, p, "<button>x</button>")
	began := time.Now()
	do(t, p.Locator("button").Click(testContext(t)))
	if took := time.Since(began); took < 200*time.Millisecond {
		t.Errorf("only %v", took)
	}
}

// The place of a client is free when its Close returns.
func TestConnectAgainAtOnce(t *testing.T) {
	s := serveBrowsers(t)
	for range 5 {
		b, err := Connect(testContext(t), s.Endpoint())
		do(t, err)
		do(t, b.Close())
	}
}

// What the client sends when the browser is about to end does not keep the end from it.
func TestConnectedBrowserThatDiesWhileItWorks(t *testing.T) {
	s := serveBrowsers(t)
	b := connectTo(t, s.Endpoint())
	p := pageOf(t, b)
	var proc *process
	s.mu.Lock()
	for _, proc = range s.lent {
	}
	s.mu.Unlock()
	failed := make(chan error, 1)
	go func() {
		for {
			if err := p.Evaluate(context.Background(), "1", nil); err != nil {
				failed <- err
				return
			}
		}
	}()
	time.Sleep(50 * time.Millisecond)
	proctree.Kill(proc.cmd.Process)
	failsWith(t, <-failed, ErrClosed)
	<-b.Done()
}

// A tap, a login, a route, an upload, the state, a trace and a video of a phone, all over a
// connection.
func TestConnectWithTheOtherFeatures(t *testing.T) {
	t.Parallel()
	web := startServer(t)
	web.Handle("/shop", testserver.Route{Auth: "ada:swordfish", Header: map[string]string{"Content-Type": "text/html"}, Body: `<!doctype html><meta name=viewport content="width=device-width">
		<button onclick="fetch('/pay').then(r => r.text()).then(t => { localStorage.paid = t; document.title = t })">Pay</button><input type=file onchange="document.title = this.files[0].name">`})
	b := connectTo(t, serveBrowsers(t).Endpoint(), SlowMo(time.Millisecond))
	p := pageOf(t, b, Device("Pixel 7"), Credentials(HTTPCredentials{Username: "ada", Password: "swordfish", Origin: web.Prefix}),
		RecordVideo(VideoWithSecrets(), VideoActions(ActionStyle{Duration: 100 * time.Millisecond})))
	ctx, dir := testContext(t), t.TempDir()
	_, err := p.Route(ctx, "**/pay", func(ctx context.Context, r *Route) error { return r.Fulfill(ctx, Reply{Body: []byte("paid")}) })
	do(t, err)
	do(t, p.Context().Tracing().Start(ctx))
	openAt(t, p, web.Prefix+"/shop")
	do(t, p.Locator("button").Tap(ctx))
	do(t, ExpectPage(p).ToHaveTitle(ctx, "paid"))
	do(t, os.WriteFile(filepath.Join(dir, "receipt.txt"), []byte("x"), 0o600))
	do(t, p.Locator("input").SetInputFiles(ctx, File{Path: filepath.Join(dir, "receipt.txt")}))
	do(t, ExpectPage(p).ToHaveTitle(ctx, "receipt.txt"))
	do(t, p.Context().Tracing().Stop(ctx, filepath.Join(dir, "trace.zip")))
	events, text := readTrace(t, filepath.Join(dir, "trace.zip"), "trace.trace")
	if !slices.ContainsFunc(events, func(e map[string]any) bool { return e["title"] == `tap locator("button")` }) {
		t.Error("the trace has no tap")
	}
	if strings.Contains(text, "swordfish") {
		t.Error("the trace has the password")
	}
	state, err := p.Context().StorageState(ctx)
	do(t, err)
	equal(t, "origins with a state", len(state.Origins), 1)
	do(t, p.Close())
	do(t, p.Video().SaveAs(ctx, filepath.Join(dir, "video.mp4")))
}
