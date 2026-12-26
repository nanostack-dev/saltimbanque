package saltimbanque

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/profile"
	"github.com/nanostack-dev/saltimbanque/internal/websocket"
)

// The headers that Serve adds to its answer.
const (
	headerVersion = "Saltimbanque-Version" // of what the two sides say to each other
	headerBrowser = "Saltimbanque-Browser" // its name
	headerHeaded  = "Saltimbanque-Headed"  // "true" when it has a window
	headerFiles   = "Saltimbanque-Files"   // where remoteFiles finds its files, an absolute path of the server
	headerDir     = "Saltimbanque-Dir"     // the same directory, as the browser knows it
	headerTime    = "Saltimbanque-Time"    // of a file that is sent, in milliseconds
)

// serveVersion changes with the headers and with the requests for files.
const serveVersion = "1"

var errFarFiles = fmt.Errorf("%w: the browser runs on another machine, and its files cannot be reached: use Serve and Connect, or ChromiumConnect.Local when it is this machine", ErrUnsupported)

type connectConfig struct {
	launchConfig // only what a BrowserOption sets
	headers      http.Header
}

// ConnectOption changes Connect and ConnectChromium.
type ConnectOption interface{ applyConnect(*connectConfig) }

type connectOption func(*connectConfig)

func (o connectOption) applyConnect(c *connectConfig) { o(c) }

// ConnectHeaders go along with the request for the connection, such as an Authorization that a
// proxy in front of the server wants.
func ConnectHeaders(h http.Header) ConnectOption {
	return connectOption(func(c *connectConfig) { c.headers = h })
}

// Connect starts a browser on the machine of Serve and uses it as one of Launch. endpoint is
// Server.Endpoint, with the address that the server has from here. Close ends the browser, and so
// does the end of the connection.
//
//	browser, err := saltimbanque.Connect(ctx, os.Getenv("BROWSER_ENDPOINT"))
//
// An address such as localhost is that of the other machine, and the traffic of the pages comes
// from there. Only what BrowserContext.API and Route.Fetch send comes from here. Files go back
// and forth: uploads, folders too, and downloads. The context options Proxy and
// ClientCertificates work only in a browser of this machine: give a proxy to Serve. For a
// browser that Serve has not started see ConnectChromium.
//
//saltimbanquetest:plain
func Connect(ctx context.Context, endpoint string, opts ...ConnectOption) (*Browser, error) {
	var cfg connectConfig
	for _, o := range opts {
		o.applyConnect(&cfg)
	}
	address, err := url.Parse(endpoint)
	if err != nil || !isWebSocket(address) {
		return nil, launchError("connect", fmt.Errorf("%w: the endpoint has to start with ws:// or wss:// and a host", ErrInvalid))
	}
	b, err := connect(ctx, address, &cfg, (*remote).served)
	if err != nil {
		return nil, launchError("connect", err)
	}
	return b, nil
}

func isWebSocket(address *url.URL) bool {
	return (address.Scheme == "ws" || address.Scheme == "wss") && address.Host != ""
}

// connect opens a browser that runs already. greeted learns from the answer what it is.
func connect(ctx context.Context, address *url.URL, cfg *connectConfig, greeted func(*remote, *connectConfig, *url.URL, http.Header) error) (*Browser, error) {
	ctx, cancel := withDefaultTimeout(ctx, launchLimit)
	defer cancel()
	if err := cfg.fixWorkDir(); err != nil {
		return nil, err
	}
	client := connectClient()
	ws, answer, err := websocket.Dial(ctx, client, address.String(), cfg.headers)
	if err != nil {
		return nil, connectError(address, err)
	}
	r := &remote{ws: ws, client: client, headers: cfg.headers, over: make(chan struct{})}
	if err = greeted(r, cfg, address, answer); err == nil {
		r.own, err = profile.New(cfg.workDir, "")
	}
	if err != nil {
		go func() { _ = ws.Close(websocket.Normal, "") }() // it waits, and nobody reads
		return nil, err
	}
	if r.isLocal {
		r.store = localFiles{r.own.Downloads()}
	}
	b, protocolLog := newBrowser(&cfg.launchConfig)
	b.host = r
	err = b.open(ctx, driver.Connection{Messages: r, Commands: r, Headed: cfg.headed, Profile: r.isShared, Shared: r.isShared, Logger: protocolLog})
	if err != nil {
		if isClosed(r.over) {
			err = errors.New(r.lastWords())
		}
		return nil, errors.Join(err, b.shutdown(0))
	}
	return b, nil
}

// connectClient does not speak HTTP/2, which has no WebSockets here.
func connectClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: launchLimit, TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
	}}
}

// connectError leaves out the endpoint, because who knows it controls the browser.
func connectError(address *url.URL, err error) error {
	if e, ok := errors.AsType[*url.Error](err); ok {
		err = e.Err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s did not answer in time: %w", address.Host, err)
	}
	return fmt.Errorf("%s: %w", address.Host, err)
}

// remote is a browser at the other end of a WebSocket.
type remote struct {
	ws       *websocket.Conn
	client   *http.Client
	headers  http.Header
	own      *profile.Profile
	store    fileStore // nil when its files are out of reach
	isLocal  bool      // it sees the files of this machine
	isShared bool      // it belongs to somebody else

	message io.Reader // that is read now
	once    sync.Once
	reason  string        // set before over closes
	over    chan struct{} // closed when the connection has ended
}

// served is for a browser of Serve.
func (r *remote) served(cfg *connectConfig, address *url.URL, answer http.Header) error {
	name := BrowserName(answer.Get(headerBrowser))
	if name == "" {
		return fmt.Errorf("%w: this is no server of saltimbanque.Serve; for a browser with a debugging port use ConnectChromium", ErrInvalid)
	}
	if v := answer.Get(headerVersion); v != serveVersion {
		return fmt.Errorf("%w: the server speaks version %q of the protocol, and this program version %s: use the same version of saltimbanque on both sides", ErrUnsupported, v, serveVersion)
	}
	cfg.browser, cfg.headed = name, answer.Get(headerHeaded) == "true"
	if err := cfg.checkBrowser(); err != nil {
		return err
	}
	base := url.URL{Scheme: strings.Replace(address.Scheme, "ws", "http", 1), Host: address.Host, User: address.User, Path: answer.Get(headerFiles)}
	r.store = &remoteFiles{of: r, base: &base, dir: answer.Get(headerDir)}
	return nil
}

// Read gives the messages to the driver, each with a zero byte at its end.
func (r *remote) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.message == nil {
		m, err := r.ws.Next()
		if err != nil {
			return 0, r.end(err)
		}
		r.message = m
	}
	n, err := r.message.Read(p)
	switch {
	case errors.Is(err, io.EOF) && n < len(p):
		p[n] = 0
		r.message = nil
		return n + 1, nil
	case err != nil && !errors.Is(err, io.EOF):
		return n, r.end(err)
	}
	return n, nil
}

func (r *remote) end(err error) error {
	r.once.Do(func() {
		r.reason = "the connection has ended: " + err.Error()
		if e, ok := errors.AsType[*websocket.CloseError](err); ok && e.Reason != "" {
			r.reason = "the server has ended the connection: " + e.Reason
		}
		close(r.over)
	})
	return io.EOF
}

// Write sends a command, which ends with a zero byte.
func (r *remote) Write(p []byte) (int, error) {
	if err := r.ws.Write(bytes.TrimSuffix(p, []byte{0})); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Close is for the driver, which has nothing more to say. The end comes with stop.
func (r *remote) Close() error { return nil }

func (r *remote) workspace() string { return r.own.Downloads() }

func (r *remote) files() fileStore { return r.store }

func (r *remote) stop(patience time.Duration) error {
	if !r.isShared {
		select {
		case <-r.over:
		case <-time.After(patience):
		}
	}
	_ = r.ws.Close(websocket.Normal, "") // nobody can do anything about it
	<-r.over
	r.client.CloseIdleConnections()
	return r.own.Remove()
}

func (r *remote) lastWords() string {
	<-r.over
	return r.reason
}

// remoteFiles is the directory that a server of Serve has for its browser.
type remoteFiles struct {
	of   *remote
	base *url.URL
	dir  string // as the browser knows it
}

// fileLimit bounds a request for which no context is there.
const fileLimit = 10 * time.Second

// ask sends one request about a path of the browser. The context of the answer ends with its
// body.
func (f *remoteFiles) ask(ctx context.Context, method, file string, header http.Header, body io.Reader) (io.ReadCloser, error) {
	inside, ok := strings.CutPrefix(file, f.dir+"/")
	if !ok {
		return nil, fmt.Errorf("%w: %s is not a file of the browser", ErrInvalid, file)
	}
	// The body can be read for longer than ctx lives, but the headers cannot take longer.
	lasting, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, cancel)
	address := *f.base
	address.Path += "/" + inside
	req, err := http.NewRequestWithContext(lasting, method, address.String(), body)
	if err != nil {
		cancel()
		return nil, err
	}
	maps.Copy(req.Header, f.of.headers)
	maps.Copy(req.Header, header)
	res, err := f.of.client.Do(req)
	if !stop() && err == nil {
		err = errors.Join(ctx.Err(), res.Body.Close())
	}
	if err != nil {
		cancel()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, connectError(f.base, err)
	}
	answer := &remoteFile{res.Body, cancel}
	if res.StatusCode/100 != 2 {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		err := fmt.Errorf("the server of the browser: %s", strings.TrimSpace(string(text)))
		if res.StatusCode == http.StatusNotFound {
			err = fmt.Errorf("%w: %w", err, fs.ErrNotExist)
		}
		return nil, errors.Join(err, answer.Close())
	}
	return answer, nil
}

type remoteFile struct {
	io.ReadCloser
	cancel func()
}

func (f *remoteFile) Close() error {
	defer f.cancel()
	return f.ReadCloser.Close()
}

// do is ask for an answer that has nothing in it.
func (f *remoteFiles) do(ctx context.Context, method, file string, header http.Header, body io.Reader) error {
	answer, err := f.ask(ctx, method, file, header, body)
	if err != nil {
		return err
	}
	return answer.Close()
}

func (f *remoteFiles) MakeDir(ctx context.Context, prefix string) (string, error) {
	dir := f.dir + "/" + prefix + rand.Text()
	return dir, f.do(ctx, http.MethodPut, dir+"/", nil, nil)
}

func (f *remoteFiles) Open(ctx context.Context, file string) (io.ReadCloser, error) {
	return f.ask(ctx, http.MethodGet, file, nil, nil)
}

func (f *remoteFiles) List(dir string) (names []string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), fileLimit)
	defer cancel()
	answer, err := f.ask(ctx, http.MethodGet, dir+"/", nil, nil)
	if err != nil {
		return nil, err
	}
	return names, errors.Join(json.NewDecoder(answer).Decode(&names), answer.Close())
}

func (f *remoteFiles) Remove(file string) error {
	if isClosed(f.of.over) {
		return nil // the server has removed them all
	}
	ctx, cancel := context.WithTimeout(context.Background(), fileLimit)
	defer cancel()
	err := f.do(ctx, http.MethodDelete, file, nil, nil)
	if isClosed(f.of.over) || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (f *remoteFiles) Lend(ctx context.Context, paths []string) (same []string, dir string, err error) {
	if dir, err = f.MakeDir(ctx, "upload-"); err != nil {
		return nil, "", err
	}
	for i, from := range paths {
		to := path.Join(dir, strconv.Itoa(i), filepath.Base(from)) // two can have one name
		same = append(same, to)
		err := filepath.WalkDir(from, func(at string, e fs.DirEntry, err error) error {
			if err != nil || !e.IsDir() && !isFile(at) {
				return err
			}
			inside, err := filepath.Rel(from, at)
			if err != nil {
				return err
			}
			if e.IsDir() {
				return f.do(ctx, http.MethodPut, path.Join(to, filepath.ToSlash(inside))+"/", nil, nil)
			}
			return f.send(ctx, at, path.Join(to, filepath.ToSlash(inside)))
		})
		if err != nil {
			return nil, dir, err
		}
	}
	return same, dir, nil
}

// isFile follows links, as a browser does.
func isFile(at string) bool {
	info, err := os.Stat(at)
	return err == nil && info.Mode().IsRegular()
}

func (f *remoteFiles) send(ctx context.Context, from, to string) error {
	file, err := os.Open(from)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	return f.do(ctx, http.MethodPut, to, http.Header{headerTime: {strconv.FormatInt(info.ModTime().UnixMilli(), 10)}}, file)
}
