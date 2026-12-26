package saltimbanque

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/websocket"
)

type serveConfig struct {
	launch  launchConfig
	clients int
	hosts   []string
}

// ServeOption is an option of the server, or a LaunchOption for its browsers.
type ServeOption interface{ applyServe(*serveConfig) }

type serveOption func(*serveConfig)

func (o serveOption) applyServe(c *serveConfig) { o(c) }

// MaxClients is how many programs can have a browser at the same time, 1 by default. The next one
// gets an error from Connect at once.
func MaxClients(n int) ServeOption { return serveOption(func(c *serveConfig) { c.clients = n }) }

// AllowHosts names the server as its clients know it, such as "browsers.shop.test". A server that
// other machines can reach needs it.
func AllowHosts(hosts ...string) ServeOption {
	return serveOption(func(c *serveConfig) { c.hosts = append(c.hosts, hosts...) })
}

// Server gives browsers to other programs, see Serve.
//
//saltimbanquetest:plain
type Server struct {
	ln       net.Listener
	cfg      serveConfig
	path     string // of the endpoint, which nobody can guess
	program  string // of the browser
	log      *slog.Logger
	http     *http.Server
	places   chan struct{} // one for each client
	ctx      context.Context
	stop     context.CancelFunc
	stopping sync.Once
	done     chan struct{}

	mu       sync.Mutex
	lent     map[string]*process // by the name of their files in the address
	clients  sync.WaitGroup
	isClosed bool
}

// Serve starts a browser for each program that connects to ln with Connect, and ends it when the
// program goes away. The options of Launch are those of the browsers. Close ends the server and
// closes ln.
//
//	ln, err := net.Listen("tcp", "127.0.0.1:0")
//	if err != nil {
//		return err
//	}
//	server, err := saltimbanque.Serve(ln, saltimbanque.MaxClients(4), saltimbanque.Headed())
//	if err != nil {
//		return err
//	}
//	defer server.Close()
//	fmt.Println(server.Endpoint())
//
// Whoever knows the endpoint can do all that a browser can do with the rights of this program:
// read and write its files, and reach its network. So treat the endpoint as a password. Without
// AllowHosts, ln has to be an address of this machine such as 127.0.0.1. For clients elsewhere,
// an SSH tunnel is the simple way. If ln is open to a network, put TLS in front of it, or
// everybody on the way can read the endpoint.
//
// Dialer and SlowMo are refused: a client controls its browser completely, also the way of its
// traffic, and SlowMo belongs to Connect.
//
//saltimbanquetest:plain
func Serve(ln net.Listener, opts ...ServeOption) (*Server, error) {
	s := &Server{
		ln: ln, cfg: serveConfig{clients: 1}, path: "/" + rand.Text(), log: slog.New(slog.DiscardHandler),
		done: make(chan struct{}), lent: map[string]*process{},
	}
	for _, o := range opts {
		o.applyServe(&s.cfg)
	}
	err := s.check()
	if err == nil {
		s.program, err = findBrowser(&s.cfg.launch)
	}
	if err != nil {
		return nil, launchError("serve", err)
	}
	if s.cfg.launch.logger != nil {
		s.log = s.cfg.launch.logger
	}
	s.places = make(chan struct{}, s.cfg.clients)
	s.ctx, s.stop = context.WithCancel(context.Background())
	s.http = &http.Server{Handler: http.HandlerFunc(s.answer), ReadHeaderTimeout: 10 * time.Second, ErrorLog: slog.NewLogLogger(s.log.Handler(), slog.LevelDebug)}
	go func() {
		if err := s.http.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			s.log.Error("the listener has failed", "err", err)
		}
		_ = s.Close()
	}()
	return s, nil
}

func (s *Server) check() error {
	c := &s.cfg
	at, isTCP := s.ln.Addr().(*net.TCPAddr)
	switch {
	case c.launch.dial != nil:
		return fmt.Errorf("%w: a server cannot have a Dialer: its clients control their browsers, also the way of the traffic", ErrInvalid)
	case c.launch.slowMo != 0:
		return fmt.Errorf("%w: SlowMo is an option of Connect", ErrInvalid)
	case c.clients < 1:
		return fmt.Errorf("%w: MaxClients of %d", ErrInvalid, c.clients)
	case !isTCP:
		return fmt.Errorf("%w: a listener on %s: use one of net.Listen(\"tcp\", ...)", ErrInvalid, s.ln.Addr().Network())
	case !at.IP.IsLoopback() && len(c.hosts) == 0:
		return fmt.Errorf("%w: other machines can reach %s, and who reaches it controls a browser with your rights: listen on 127.0.0.1, or name the server with AllowHosts", ErrInvalid, at)
	}
	return c.launch.checkBrowser()
}

// Endpoint is the address for Connect. It has a secret in it. When ln listens on all addresses,
// put the name of the machine in its place.
func (s *Server) Endpoint() string {
	return (&url.URL{Scheme: "ws", Host: s.ln.Addr().String(), Path: s.path}).String()
}

// Done is closed when the server and its browsers have ended.
func (s *Server) Done() <-chan struct{} { return s.done }

// Close ends the server, its connections and their browsers. It is safe to call twice.
func (s *Server) Close() error {
	var err error
	s.stopping.Do(func() {
		s.mu.Lock()
		s.isClosed = true
		s.mu.Unlock()
		s.stop()
		s.clients.Wait()
		err = s.http.Close()
		close(s.done)
	})
	<-s.done
	return err
}

// answer is for a client. The files of a browser are below the endpoint.
func (s *Server) answer(w http.ResponseWriter, r *http.Request) {
	inside, isOurs := s.inside(r.URL.Path)
	switch {
	case r.Header.Get("Origin") != "" || !s.allows(r.Host):
		// A page that somebody looks at must not get here, not even by a name of its own that
		// leads to this machine.
		http.Error(w, "this name of the server is not allowed: add it to AllowHosts", http.StatusForbidden)
	case !isOurs:
		http.NotFound(w, r)
	case inside != "":
		s.serveFile(w, r, inside)
	case !websocket.Wants(r):
		http.Error(w, "this is an endpoint for saltimbanque.Connect", http.StatusUpgradeRequired)
	default:
		s.serveBrowser(w, r)
	}
}

// inside returns what comes after the endpoint. It takes as long for each wrong guess.
func (s *Server) inside(path string) (rest string, isOurs bool) {
	n := len(s.path)
	if len(path) < n || subtle.ConstantTimeCompare([]byte(path[:n]), []byte(s.path)) == 0 {
		return "", false
	}
	return strings.TrimPrefix(path[n:], "/"), len(path) == n || path[n] == '/'
}

func (s *Server) allows(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.Trim(host, "[]")
	if slices.ContainsFunc(s.cfg.hosts, func(h string) bool { return strings.EqualFold(h, host) }) {
		return true
	}
	at := s.ln.Addr().(*net.TCPAddr).IP
	if at.IsLoopback() && strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.Equal(at)
}

func (s *Server) serveBrowser(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.isClosed {
		s.mu.Unlock()
		http.Error(w, "the server is closed", http.StatusServiceUnavailable)
		return
	}
	s.clients.Add(1)
	s.mu.Unlock()
	defer s.clients.Done()
	select {
	case s.places <- struct{}{}:
	default:
		http.Error(w, fmt.Sprintf("all browsers are in use, and MaxClients is %d", s.cfg.clients), http.StatusServiceUnavailable)
		return
	}
	free := sync.OnceFunc(func() { <-s.places })
	defer free()
	if err := s.lend(w, r, free); err != nil {
		s.log.Error("the browser of a client", "err", err)
	}
}

// lend starts a browser and passes messages on, until one side has ended. Then the browser goes
// away, and free gives its place to the next client. The client hears of the end last: after its
// Close, it can connect again at once.
func (s *Server) lend(w http.ResponseWriter, r *http.Request, free func()) error {
	cfg := s.cfg.launch
	policy, err := startPolicy(&cfg)
	var proc *process
	if err == nil {
		if proc, err = startProcess(&cfg, s.program, policy.address()); err != nil {
			err = errors.Join(err, policy.close())
		}
	}
	if err != nil {
		http.Error(w, "the browser does not start: "+err.Error(), http.StatusBadGateway)
		return err
	}
	name := rand.Text()
	s.mu.Lock()
	s.lent[name] = proc
	s.mu.Unlock()
	end := func() error {
		s.mu.Lock()
		delete(s.lent, name)
		s.mu.Unlock()
		_ = proc.commands.Close() // which ends the browser too
		return errors.Join(proc.stop(closeLimit), policy.close())
	}
	ws, err := websocket.Accept(w, r, http.Header{
		headerVersion: {serveVersion}, headerBrowser: {string(cfg.browser)}, headerHeaded: {strconv.FormatBool(cfg.headed)},
		headerFiles: {s.path + "/" + name}, headerDir: {filepath.ToSlash(proc.downloads)},
	})
	if err != nil {
		return errors.Join(err, end())
	}
	stop := context.AfterFunc(s.ctx, func() { _ = ws.Close(websocket.Normal, "the server is closed") })
	defer stop()
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		defer proc.commands.Close() // which ends the browser
		for {
			m, err := ws.Next()
			if err != nil {
				return
			}
			_, broken := io.Copy(proc.commands, m)
			if broken == nil {
				_, broken = proc.commands.Write([]byte{0})
			}
			if broken != nil { // the browser is gone, and the client hears it below
				_, _ = io.Copy(io.Discard, m)
			}
		}
	}()
	err = passOn(ws, proc.messages)
	_ = proc.commands.Close()
	words := "the browser has ended: " + proc.lastWords()
	if errors.Is(err, os.ErrClosed) {
		err = nil
	}
	err = errors.Join(err, end())
	free()
	_ = ws.Close(websocket.Broken, words)
	<-gone
	return err
}

// passOn sends the messages of a browser, each of which ends with a zero byte.
func passOn(ws *websocket.Conn, from io.Reader) error {
	in := bufio.NewReaderSize(from, 64<<10)
	for {
		part, err := in.ReadSlice(0)
		isLast := err == nil
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if isLast {
			part = part[:len(part)-1]
		}
		if ws.WritePart(part, isLast) != nil {
			return nil //nolint:nilerr // the client is gone
		}
	}
}

// serveFile gives a client the files of its browser: GET, PUT and DELETE. A path that ends with a
// slash is a directory.
func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, inside string) {
	name, file, _ := strings.Cut(inside, "/")
	s.mu.Lock()
	proc := s.lent[name]
	s.mu.Unlock()
	if proc == nil || strings.Trim(file, "/") == "" {
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(proc.downloads)
	if err == nil {
		err = errors.Join(answerFile(w, r, root, file), root.Close())
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		http.Error(w, "there is no such file", http.StatusNotFound)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func answerFile(w http.ResponseWriter, r *http.Request, root *os.Root, file string) error {
	isDir := strings.HasSuffix(file, "/")
	file = path.Clean(file)
	switch r.Method {
	case http.MethodPut:
		if isDir {
			return root.MkdirAll(file, 0o700)
		}
		return keepFile(r, root, file)
	case http.MethodDelete:
		return root.RemoveAll(file)
	case http.MethodGet:
	default:
		http.Error(w, "GET, PUT or DELETE", http.StatusMethodNotAllowed)
		return nil
	}
	f, err := root.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	if isDir {
		entries, err := f.ReadDir(-1)
		if err != nil {
			return err
		}
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		return json.NewEncoder(w).Encode(names)
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "", info.ModTime(), f)
	return nil
}

func keepFile(r *http.Request, root *os.Root, file string) error {
	if err := root.MkdirAll(path.Dir(file), 0o700); err != nil {
		return err
	}
	f, err := root.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r.Body)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if ms, err := strconv.ParseInt(r.Header.Get(headerTime), 10, 64); err == nil {
		at := time.UnixMilli(ms)
		return root.Chtimes(file, at, at)
	}
	return nil
}
