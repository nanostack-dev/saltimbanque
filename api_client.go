package saltimbanque

import (
	"bytes"
	"cmp"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/egress"
)

const (
	maxAnswer   = 100 << 20
	brokenPause = 250 * time.Millisecond
	idleClient  = 5 * time.Second // shorter than what servers allow, so that they do not close first
	drainAnswer = 64 << 10        // of a redirect: reading it is cheaper than a new connection
)

// httpClient holds the connections of one APIContext. It has none before the first request.
type httpClient struct {
	mu   sync.Mutex
	open map[transportKey]*http.Transport
}

type transportKey struct {
	lax bool   // about certificates of servers
	to  string // the server that gets a certificate of ours, empty for all others
}

// transport returns the connections for the server of an address.
func (h *httpClient) transport(dial DialFunc, policy *networkPolicy, u *url.URL, lax bool) *http.Transport {
	h.mu.Lock()
	defer h.mu.Unlock()
	key, settings := transportKey{lax: lax}, &tls.Config{InsecureSkipVerify: lax} //nolint:gosec // the option IgnoreHTTPSErrors asks for it
	if pick := policy.shown().For(serverAddress(u)); pick != nil && u.Scheme == "https" {
		key.to = strings.ToLower(serverAddress(u))
		// Some servers ask for the certificate only when they know the path.
		settings.GetClientCertificate, settings.Renegotiation = pick, tls.RenegotiateFreelyAsClient
	}
	t := h.open[key]
	if t == nil {
		// Never http.ProxyFromEnvironment, which would lead around the dialer.
		t = &http.Transport{
			Proxy: policy.second().Forward, DialContext: dial, DisableCompression: true, IdleConnTimeout: idleClient, MaxIdleConnsPerHost: 6,
			TLSClientConfig: settings,
		}
		if h.open == nil {
			h.open = map[transportKey]*http.Transport{}
		}
		h.open[key] = t
	}
	return t
}

func (h *httpClient) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, t := range h.open {
		t.CloseIdleConnections()
	}
}

// connect opens a connection as the browser of the context does.
func (a *APIContext) connect(ctx context.Context, network, addr string) (net.Conn, error) {
	if w, ok := ctx.Value(stopwatchKey{}).(*stopwatch); ok {
		w.note(func(t *Timing, now time.Duration) { t.ConnectStart = now })
		defer w.note(func(t *Timing, now time.Duration) { t.ConnectEnd = now })
	}
	dial := egress.DialFunc(a.context.browser.dial)
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	return a.context.policy.second().Dialer(dial)(ctx, network, addr)
}

// outgoing is a request that is about to go out.
type outgoing struct {
	url     *url.URL
	method  string
	headers http.Header // the names as the program wrote them
	body    []byte
	lax     bool   // about certificates
	login   string // the header Authorization that the server has asked for
}

var httpToken = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$") // of RFC 9110

func (q *outgoing) check() error {
	switch u := q.url; {
	case u.Scheme != "http" && u.Scheme != "https":
		return fmt.Errorf("%w: only http and https addresses can be fetched, not one with %q", ErrInvalid, u.Scheme)
	case u.Hostname() == "":
		return fmt.Errorf("%w: the address has no host", ErrInvalid)
	case !httpToken.MatchString(q.method):
		return fmt.Errorf("%w: %q is not a method", ErrInvalid, q.method)
	}
	for name, values := range q.headers {
		if !httpToken.MatchString(name) {
			return fmt.Errorf("%w: %q is not the name of a header", ErrInvalid, name)
		}
		for i, value := range values {
			var raw []byte
			for _, r := range value {
				if r > 0xff || r < ' ' && r != '\t' || r == 0x7f {
					return fmt.Errorf("%w: the header %s has a character that a header cannot have: %q", ErrInvalid, name, r)
				}
				raw = append(raw, byte(r)) // a header is Latin-1, as fetch in a page sends it
			}
			values[i] = string(raw)
		}
	}
	return nil
}

// send sends the request until an answer comes that is no redirect, and again when the
// connection breaks and the program allows it.
func (a *APIContext) send(ctx context.Context, q *outgoing, cfg *requestConfig) (*APIResponse, error) {
	c := a.context
	if err := c.ending(nil); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // the end of the context is the end of its requests
		select {
		case <-c.goneCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	for pause, left := brokenPause, cfg.retries; ; pause, left = 2*pause, left-1 {
		answer, err := a.follow(ctx, *q, cfg.redirects)
		if err == nil {
			return answer, nil
		}
		if left == 0 || !isBroken(err) || ctx.Err() != nil {
			return nil, c.ending(phase("no answer has come", err))
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
		}
	}
}

// ending returns err, or why the context has ended.
func (c *BrowserContext) ending(err error) error {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	switch {
	case c.closing:
		return errContextClosed
	case c.closed:
		return c.browser.gone
	}
	return err
}

const winsockReset = syscall.Errno(10054) // syscall.ECONNRESET is another number on Windows

// isBroken reports whether the connection ended before the answer did.
func isBroken(err error) bool {
	return slices.ContainsFunc([]error{io.EOF, io.ErrUnexpectedEOF, syscall.ECONNRESET, syscall.EPIPE, winsockReset}, func(end error) bool { return errors.Is(err, end) })
}

func (a *APIContext) follow(ctx context.Context, q outgoing, limit int) (*APIResponse, error) {
	asked := false // for a login, at this address
	for hops := 0; ; {
		x, err := a.exchange(ctx, &q)
		if err != nil {
			return nil, err
		}
		if login := a.login(x); login != "" && !asked {
			x.leave()
			a.tell(x, nil, nil)
			q.login, asked = login, true
			continue
		}
		location := x.answer.Header.Get("Location")
		if limit == 0 || location == "" || !slices.Contains([]int{301, 302, 303, 307, 308}, x.answer.StatusCode) {
			return a.finish(x)
		}
		x.leave()
		a.tell(x, nil, nil)
		if hops == limit {
			return nil, fmt.Errorf("the server has redirected more than %d times: raise MaxRedirects, or look for a loop", limit)
		}
		if q, err = q.redirected(x.answer.StatusCode, location); err != nil {
			return nil, err
		}
		hops, asked = hops+1, false
	}
}

// login returns the header for a server that asks for a login.
func (a *APIContext) login(x *exchange) string {
	if x.answer.StatusCode != http.StatusUnauthorized || hasHeader(x.sent, "Authorization") {
		return ""
	}
	basic := slices.ContainsFunc(x.answer.Header.Values("Www-Authenticate"), func(line string) bool {
		return len(line) >= 5 && strings.EqualFold(line[:5], "basic")
	})
	k, _ := a.logins().login(x.url)
	if k == nil || !basic {
		return ""
	}
	return basicAuth(k.Username, k.Password)
}

func (a *APIContext) logins() *logins {
	a.context.browser.mu.Lock()
	defer a.context.browser.mu.Unlock()
	return a.context.logins
}

// redirected returns the request that a redirect asks for, as browsers do it.
func (q *outgoing) redirected(status int, location string) (outgoing, error) {
	next := *q
	next.headers, next.login = q.headers.Clone(), ""
	to, err := q.url.Parse(location)
	if err == nil {
		tidy(to)
		next.url = to
		err = next.check()
	}
	if err != nil {
		return next, fmt.Errorf("the server redirects to an address that nobody can open: %q", location)
	}
	setHeader(next.headers, "Cookie") // those of the new address follow
	setHeader(next.headers, "Host")
	if to.Scheme != q.url.Scheme || !strings.EqualFold(to.Host, q.url.Host) {
		setHeader(next.headers, "Authorization")
	}
	if q.method == http.MethodPost && status <= 302 || status == 303 && q.method != http.MethodGet && q.method != http.MethodHead {
		next.method, next.body = http.MethodGet, nil
		for _, name := range []string{"Content-Encoding", "Content-Language", "Content-Location", "Content-Type"} {
			setHeader(next.headers, name)
		}
	}
	return next, nil
}

// exchange is one request with one answer, whose content is still to come.
type exchange struct {
	outgoing

	sent   http.Header // without what the transport adds
	host   string      // the header, when it is not that of the address
	answer *http.Response
	size   int64 // of its content, as it came
	watch  *stopwatch
}

func (a *APIContext) exchange(ctx context.Context, q *outgoing) (*exchange, error) {
	c := a.context
	x := &exchange{outgoing: *q, sent: q.headers.Clone(), watch: newStopwatch()}
	if !hasHeader(x.sent, "Cookie") {
		cookies, err := c.cookies(ctx)
		if err != nil {
			return nil, err
		}
		if line := cookieLine(cookies, q.url); line != "" {
			setHeader(x.sent, "Cookie", line)
		}
	}
	if !hasHeader(x.sent, "Authorization") {
		if login := cmp.Or(q.login, a.loginAtOnce(q.url)); login != "" {
			setHeader(x.sent, "Authorization", login)
		}
	}
	var body io.Reader
	if q.body != nil {
		body = bytes.NewReader(q.body)
	}
	r, err := http.NewRequestWithContext(x.watch.start(ctx), q.method, q.url.String(), body)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	r.Header = x.sent
	if host := headerValues(x.sent, "Host"); len(host) > 0 {
		x.host, r.Host = host[0], host[0]
		setHeader(x.sent, "Host")
	}
	if x.answer, err = a.transport(a.connect, c.policy, r.URL, q.lax).RoundTrip(r); err != nil { //nolint:bodyclose // follow and finish close it
		a.tell(x, nil, err)
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("the server closed the connection without an answer: %w", err)
		}
		return nil, trustHint(err)
	}
	x.watch.note(func(t *Timing, now time.Duration) {
		if t.ResponseStart < 0 {
			t.ResponseStart = now
		}
	})
	if to, _ := c.policy.second().Forward(r); to != nil {
		if err := c.policy.second().Refused(x.answer.StatusCode); err != nil {
			_ = x.answer.Body.Close()
			return nil, err
		}
	}
	a.keepCookies(ctx, q.url, x.answer.Header["Set-Cookie"])
	return x, nil
}

// loginAtOnce returns the header that nobody has to ask for.
func (a *APIContext) loginAtOnce(u *url.URL) string {
	if u.User != nil {
		password, _ := u.User.Password()
		return basicAuth(u.User.Username(), password)
	}
	if k, always := a.logins().login(u); always {
		return basicAuth(k.Username, k.Password)
	}
	return ""
}

// leave ends an answer whose content nobody wants.
func (x *exchange) leave() {
	_, _ = io.CopyN(io.Discard, x.answer.Body, drainAnswer)
	_ = x.answer.Body.Close()
}

// finish reads the content.
func (a *APIContext) finish(x *exchange) (*APIResponse, error) {
	raw, err := readAnswer(x.answer.Body)
	_ = x.answer.Body.Close()
	if err != nil {
		a.tell(x, nil, err)
		return nil, fmt.Errorf("the answer broke off: %w", err)
	}
	x.size = int64(len(raw))
	x.watch.note(func(t *Timing, now time.Duration) { t.ResponseEnd = now })
	r := &APIResponse{
		context: a.context, url: withoutLogin(x.url.String()), status: x.answer.StatusCode, headers: x.answer.Header,
		statusText: statusText(x.answer), timing: x.watch.timing(), remoteAddr: x.watch.addr(), tls: tlsInfo(x.answer),
	}
	if r.body, err = decompress(x.answer.Header.Get("Content-Encoding"), raw); err != nil {
		a.tell(x, nil, err)
		return nil, err
	}
	a.tell(x, r, nil)
	return r, nil
}

func statusText(r *http.Response) string {
	_, text, _ := strings.Cut(r.Status, " ")
	return text
}

func tlsInfo(r *http.Response) *TLSInfo {
	if r.TLS == nil {
		return nil
	}
	info := &TLSInfo{Protocol: tls.VersionName(r.TLS.Version)}
	if len(r.TLS.PeerCertificates) > 0 {
		k := r.TLS.PeerCertificates[0]
		info.Subject, info.Issuer, info.ValidFrom, info.ValidTo = k.Subject.CommonName, k.Issuer.CommonName, k.NotBefore, k.NotAfter
	}
	return info
}

func readAnswer(from io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(from, maxAnswer+1))
	if err == nil && len(body) > maxAnswer {
		err = fmt.Errorf("the answer is larger than %d MB", maxAnswer>>20)
	}
	return body, err
}

func decompress(encoding string, raw []byte) ([]byte, error) {
	encoding = strings.ToLower(strings.TrimSpace(encoding))
	if len(raw) == 0 || encoding == "" || encoding == "identity" {
		return raw, nil
	}
	var from io.Reader
	var err error
	switch encoding {
	case "gzip", "x-gzip":
		from, err = gzip.NewReader(bytes.NewReader(raw))
	case "deflate":
		// Some servers leave out the header of zlib, and browsers read that too.
		if from, err = zlib.NewReader(bytes.NewReader(raw)); errors.Is(err, zlib.ErrHeader) {
			from, err = flate.NewReader(bytes.NewReader(raw)), nil
		}
	default:
		return nil, fmt.Errorf("the server has compressed the answer with %q, which this client cannot read: ask for gzip or deflate in Accept-Encoding, or leave it out", encoding)
	}
	var body []byte
	if err == nil {
		body, err = readAnswer(from)
	}
	if err != nil && (!errors.Is(err, io.ErrUnexpectedEOF) || len(body) == 0) { // an end that is missing does no harm
		// Without the error itself: it would look like a connection that broke.
		return nil, fmt.Errorf("the answer cannot be decompressed with %s: %s", encoding, err.Error())
	}
	return body, nil
}

// stopwatch notes when the parts of an exchange happen. A connection can be opened for one
// request and used by another, so its events may come at any time.
type stopwatch struct {
	mu     sync.Mutex
	t      Timing
	remote string
	reused bool
}

type stopwatchKey struct{}

func newStopwatch() *stopwatch { return &stopwatch{t: newTiming(time.Now())} }

func (w *stopwatch) note(what func(t *Timing, now time.Duration)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	what(&w.t, time.Since(w.t.Start))
}

func (w *stopwatch) start(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(context.WithValue(ctx, stopwatchKey{}, w), &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) { w.note(func(t *Timing, now time.Duration) { t.DNSStart = now }) },
		DNSDone: func(httptrace.DNSDoneInfo) {
			w.note(func(t *Timing, now time.Duration) { t.DNSEnd, t.ConnectStart = now, now })
		},
		TLSHandshakeStart: func() {
			w.note(func(t *Timing, now time.Duration) { t.TLSStart = now })
		},
		TLSHandshakeDone: func(tls.ConnectionState, error) { w.note(func(t *Timing, now time.Duration) { t.ConnectEnd = now }) },
		GotConn: func(i httptrace.GotConnInfo) {
			w.note(func(t *Timing, now time.Duration) {
				if t.RequestStart = now; i.Reused {
					w.reused = true
				}
				if at := i.Conn.RemoteAddr(); at != nil {
					w.remote = at.String()
				}
			})
		},
		GotFirstResponseByte: func() { w.note(func(t *Timing, now time.Duration) { t.ResponseStart = now }) },
	})
}

func (w *stopwatch) timing() Timing {
	w.mu.Lock()
	defer w.mu.Unlock()
	t := w.t
	if w.reused { // what was opened meanwhile is for another request
		t.DNSStart, t.DNSEnd, t.ConnectStart, t.TLSStart, t.ConnectEnd = -1, -1, -1, -1, -1
	}
	return t
}

func (w *stopwatch) addr() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.remote
}

// Headers. The names keep their spelling, so http.Header.Set does not do.

func hasHeader(h http.Header, name string) bool { return len(headerValues(h, name)) > 0 }

func headerValues(h http.Header, name string) []string {
	for key, values := range h {
		if strings.EqualFold(key, name) {
			return values
		}
	}
	return nil
}

// setHeader replaces a header in any spelling. Without a value it is gone.
func setHeader(h http.Header, name string, value ...string) {
	maps.DeleteFunc(h, func(key string, _ []string) bool { return strings.EqualFold(key, name) })
	if len(value) > 0 {
		if strings.EqualFold(name, "User-Agent") {
			name = "User-Agent" // net/http adds its own beside any other spelling
		}
		h[name] = value
	}
}

func basicAuth(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}

// tidy writes an address as a request has it.
func tidy(u *url.URL) {
	u.Fragment, u.RawFragment = "", ""
	if u.Path == "" {
		u.Path = "/"
	}
	var b strings.Builder
	for _, c := range []byte(u.RawQuery) {
		if c <= ' ' || c >= 0x7f || c == '"' || c == '<' || c == '>' || c == '\'' {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	u.RawQuery = b.String()
}

// Forms.

var formNames = strings.NewReplacer("\r\n", "%0D%0A", "\n", "%0D%0A", "\r", "%0D%0A", `"`, "%22") // as browsers do

func multipartBody(fields url.Values, files map[string]File) (kind string, body []byte, err error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	part := func(header, kind string) (io.Writer, error) {
		h := textproto.MIMEHeader{"Content-Disposition": {"form-data; " + header}}
		if kind != "" {
			h["Content-Type"] = []string{kind}
		}
		return w.CreatePart(h)
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		for _, value := range fields[name] {
			to, err := part(`name="`+formNames.Replace(name)+`"`, "")
			if err == nil {
				_, err = io.WriteString(to, value)
			}
			if err != nil {
				return "", nil, err
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := addFile(part, name, files[name]); err != nil {
			return "", nil, err
		}
	}
	err = w.Close()
	return w.FormDataContentType(), b.Bytes(), err
}

func addFile(part func(header, kind string) (io.Writer, error), name string, f File) error {
	content, fileName := f.Body, f.Name
	switch {
	case f.Path != "" && f.Body != nil:
		return fmt.Errorf("the file %q has a Path or a Body, not both", name)
	case f.Path != "":
		file, err := os.Open(f.Path)
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		content = file
		if fileName == "" {
			fileName = filepath.Base(f.Path)
		}
	case fileName == "":
		return fmt.Errorf("the file %q has a Body and needs a Name", name)
	}
	kind := f.MIMEType
	if kind == "" {
		kind = mime.TypeByExtension(filepath.Ext(fileName))
	}
	if kind == "" {
		kind = "application/octet-stream"
	}
	to, err := part(fmt.Sprintf(`name="%s"; filename="%s"`, formNames.Replace(name), formNames.Replace(fileName)), kind)
	if err != nil || content == nil {
		return err
	}
	_, err = io.Copy(to, content)
	return err
}
