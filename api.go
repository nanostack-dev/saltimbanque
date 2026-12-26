package saltimbanque

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// APIContext sends HTTP requests without a page. That of a context has its cookies, both ways:
// what an answer sets is there for the pages, and what the pages have goes out. It takes the
// options BaseURL, Headers, UserAgent and IgnoreHTTPSErrors of the context, and all its
// connections go through the Dialer of the browser. No route sees its requests. It is safe for
// concurrent use.
//
//saltimbanquetest:wrap
type APIContext struct {
	httpClient

	context *BrowserContext
	alone   *apiConfig // nil for that of a browser context
}

// maxRedirects is the limit of Playwright and of most browsers.
const maxRedirects = 20

// API returns the HTTP client of the context.
//
//	user := map[string]string{"name": "Ada"}
//	answer, err := page.Context().API().Post(ctx, "/api/users", saltimbanque.JSONBody(user))
//	if err != nil {
//		return err
//	}
//	return saltimbanque.ExpectResponse(answer).ToBeOK()
func (c *BrowserContext) API() *APIContext { return &c.api }

// API returns the HTTP client of the context of the page, see BrowserContext.API.
func (p *Page) API() *APIContext { return p.context.API() }

// NewAPI returns an HTTP client with cookies of its own. It needs no browser. Close it at the
// end.
//
//	api, err := saltimbanque.NewAPI(ctx, saltimbanque.BaseURL("https://api.shop.test"))
//	if err != nil {
//		return err
//	}
//	defer api.Close()
//
//saltimbanquetest:plain
func NewAPI(ctx context.Context, opts ...APIOption) (*APIContext, error) {
	cfg := apiConfig{contextConfig: newContextConfig(nil), redirects: maxRedirects}
	for _, o := range opts {
		o.applyAPI(&cfg)
	}
	cfg.limits()
	if cfg.redirects < 0 {
		return nil, clientError(errRedirects)
	}
	chain, err := cfg.proxy.chain(cfg.page.IgnoreHTTPSErrors)
	if err != nil {
		return nil, clientError(err)
	}
	certs, err := newCertificates(cfg.certificates)
	if err != nil {
		return nil, clientError(err)
	}
	next, err := newLogins(cfg.credentials)
	if err != nil {
		return nil, clientError(err)
	}
	// A context without a browser: actions, traces, secrets and cookies work there as in one
	// that has pages.
	b := &Browser{browserState{log: slog.New(slog.DiscardHandler), dial: cfg.dial, lost: make(chan struct{})}}
	c := &BrowserContext{contextState{browser: b, driver: &jar{}, cfg: cfg.contextConfig, settings: cfg.page, policy: &networkPolicy{chain: chain, certs: certs}, heard: make(chan struct{}), goneCh: make(chan struct{})}}
	c.tracing.context, c.api.context, c.api.alone = c, c, &cfg
	c.useLogins(next)
	c.AddSecrets(chain.Secrets()...)
	if state := cfg.storageState; state != nil {
		if err := c.api.AddCookies(ctx, state.Cookies...); err != nil {
			return nil, clientError(err)
		}
	}
	return &c.api, nil
}

func clientError(err error) error {
	return &Error{Op: "new API client", Kind: errorKind(err), Reason: err.Error(), Err: err}
}

// Close ends a client of NewAPI with its running requests. That of a context lives as long as
// the context.
func (a *APIContext) Close() error {
	c := a.context
	if a.alone == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.browser.mu.Lock()
		c.closing = true
		c.end()
		c.browser.mu.Unlock()
		a.close()
		_, err := c.saveHARs(context.Background())
		err = errors.Join(err, c.tracing.drop(nil))
		if own := c.browser.own; own != nil {
			err = errors.Join(err, own.remove())
		}
		c.closeErr = err
	})
	return c.closeErr
}

// Tracing returns the recorder of the context. For a client of NewAPI it records the requests.
func (a *APIContext) Tracing() *Tracing { return &a.context.tracing }

// AddSecrets covers these texts in errors and traces, see BrowserContext.AddSecrets.
func (a *APIContext) AddSecrets(texts ...string) { a.context.AddSecrets(texts...) }

// Fetch sends a request and reads the answer, up to 100 MB. A relative address starts from
// BaseURL. An answer with an error status is no error, unless FailOnStatus says so. Fetch
// follows redirects as a browser does, and drops the Authorization header when one leads to
// another origin.
func (a *APIContext) Fetch(ctx context.Context, method, url string, opts ...RequestOption) (*APIResponse, error) {
	pages := a.context.now()
	start := question{url: url, method: method, headers: http.Header{}}
	setHeader(start.headers, "User-Agent", a.userAgent(pages.UserAgent))
	setHeader(start.headers, "Accept", "*/*")
	for name, value := range pages.Headers {
		setHeader(start.headers, name, value)
	}
	return a.fetch(ctx, start, opts)
}

// Get is Fetch with the method GET.
func (a *APIContext) Get(ctx context.Context, url string, opts ...RequestOption) (*APIResponse, error) {
	return a.Fetch(ctx, http.MethodGet, url, opts...)
}

// Head is Fetch with the method HEAD.
func (a *APIContext) Head(ctx context.Context, url string, opts ...RequestOption) (*APIResponse, error) {
	return a.Fetch(ctx, http.MethodHead, url, opts...)
}

// Post is Fetch with the method POST.
func (a *APIContext) Post(ctx context.Context, url string, opts ...RequestOption) (*APIResponse, error) {
	return a.Fetch(ctx, http.MethodPost, url, opts...)
}

// Put is Fetch with the method PUT.
func (a *APIContext) Put(ctx context.Context, url string, opts ...RequestOption) (*APIResponse, error) {
	return a.Fetch(ctx, http.MethodPut, url, opts...)
}

// Patch is Fetch with the method PATCH.
func (a *APIContext) Patch(ctx context.Context, url string, opts ...RequestOption) (*APIResponse, error) {
	return a.Fetch(ctx, http.MethodPatch, url, opts...)
}

// Delete is Fetch with the method DELETE.
func (a *APIContext) Delete(ctx context.Context, url string, opts ...RequestOption) (*APIResponse, error) {
	return a.Fetch(ctx, http.MethodDelete, url, opts...)
}

// fetch runs one request as an action of the context.
func (a *APIContext) fetch(ctx context.Context, start question, opts []RequestOption) (answer *APIResponse, err error) {
	c := a.context
	op, target := "fetch", strings.TrimSpace(strings.ToUpper(start.method)+" "+withoutLogin(start.url))
	err = c.do(ctx, op, target, func(ctx context.Context) error {
		cfg := requestConfig{redirects: maxRedirects, ignoreHTTPSErrors: c.cfg.page.IgnoreHTTPSErrors}
		if a.alone != nil {
			cfg.redirects, cfg.failOnStatus = a.alone.redirects, a.alone.failOnStatus
		}
		for _, o := range opts {
			o.applyRequest(&cfg)
		}
		q, err := cfg.build(&c.cfg, start)
		if err != nil {
			return err
		}
		got, err := a.send(ctx, q, &cfg)
		if err != nil {
			return err
		}
		if cfg.failOnStatus && (got.status < 200 || got.status > 399) {
			return c.redact(&Error{Op: op, Target: target, Kind: ErrExpectation, Reason: "the server answered " + got.summary()})
		}
		answer = got
		return nil
	})
	return answer, err
}

var errRedirects = fmt.Errorf("%w: MaxRedirects takes 0 or more", ErrInvalid)

// userAgent is that of the pages, so that a server sees one client. set is the one that they
// have got.
func (a *APIContext) userAgent(set string) string {
	switch {
	case set != "":
		return set
	case a.alone != nil:
		return "saltimbanque"
	}
	return a.context.browser.driver.UserAgent()
}

// APIOption configures a client of NewAPI. Every SharedOption is one, such as BaseURL, and so are
// Dialer and Proxy.
type APIOption interface{ applyAPI(*apiConfig) }

type apiOption func(*apiConfig)

func (o apiOption) applyAPI(c *apiConfig) { o(c) }

type apiConfig struct {
	contextConfig

	dial         DialFunc
	redirects    int
	failOnStatus bool
}

// RequestOption changes one request of an APIContext or of Route.Fetch. Headers and
// IgnoreHTTPSErrors work here too, and win over those of the client. So do Overrides.
type RequestOption interface{ applyRequest(*requestConfig) }

type requestConfig struct {
	headers           map[string]string
	ignoreHTTPSErrors bool
	query             []string
	body              []byte // nil without one
	contentType       string
	redirects         int
	retries           int
	failOnStatus      bool
	overrides         []Overrides
	err               error
}

type requestOption func(*requestConfig)

func (o requestOption) applyRequest(c *requestConfig) { o(c) }

// CallOption works for a client of NewAPI and for one request.
type CallOption interface {
	APIOption
	RequestOption
}

type callOption struct {
	apiOption
	requestOption
}

// MaxRedirects limits how many redirects a request follows, 20 without it. With 0, the answer
// is the redirect itself.
func MaxRedirects(n int) CallOption {
	return callOption{func(c *apiConfig) { c.redirects = n }, func(c *requestConfig) { c.redirects = n }}
}

// FailOnStatus makes an answer an error unless its status is one from 200 to 399.
func FailOnStatus() CallOption {
	return callOption{func(c *apiConfig) { c.failOnStatus = true }, func(c *requestConfig) { c.failOnStatus = true }}
}

// Query adds parameters to the address, behind those that it has.
func Query(v url.Values) RequestOption {
	return requestOption(func(c *requestConfig) {
		if len(v) > 0 {
			c.query = append(c.query, v.Encode())
		}
	})
}

// JSONBody sends the value as JSON.
func JSONBody(v any) RequestOption {
	return requestOption(func(c *requestConfig) {
		body, err := json.Marshal(v)
		c.setBody("application/json", body, err)
	})
}

// RawBody sends these bytes. Without a content type they go as application/octet-stream.
func RawBody(contentType string, body []byte) RequestOption {
	return requestOption(func(c *requestConfig) {
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		c.setBody(contentType, append([]byte{}, body...), nil)
	})
}

// FormBody sends the fields as an HTML form without files does.
func FormBody(v url.Values) RequestOption {
	return requestOption(func(c *requestConfig) { c.setBody("application/x-www-form-urlencoded", []byte(v.Encode()), nil) })
}

// MultipartBody sends fields and files as an HTML form with files does. Both can be nil. A file
// can have a Path or a Body.
//
//	photo := map[string]saltimbanque.File{"photo": {Path: "ada.png"}}
//	_, err := api.Post(ctx, "/profile", saltimbanque.MultipartBody(url.Values{"name": {"Ada"}}, photo))
func MultipartBody(fields url.Values, files map[string]File) RequestOption {
	return requestOption(func(c *requestConfig) {
		kind, body, err := multipartBody(fields, files)
		c.setBody(kind, body, err)
	})
}

// MaxRetries sends the request again, up to n times, when the connection breaks. It waits a
// quarter of a second first, and twice as long each time. The server can have seen the request.
func MaxRetries(n int) RequestOption {
	return requestOption(func(c *requestConfig) { c.retries = n })
}

// applyRequest makes Overrides an option of Route.Fetch.
func (o Overrides) applyRequest(c *requestConfig) { c.overrides = append(c.overrides, o) }

func (c *requestConfig) setBody(kind string, body []byte, err error) {
	switch {
	case c.err != nil:
	case err != nil:
		c.err = err
	case c.body != nil:
		c.err = errors.New("a request has one body: give one of JSONBody, RawBody, FormBody and MultipartBody")
	}
	c.contentType, c.body = kind, body
}

// build applies the options to a request, whose headers it may change.
func (c *requestConfig) build(at *contextConfig, from question) (*outgoing, error) {
	switch {
	case c.err != nil:
		return nil, fmt.Errorf("%w: %w", ErrInvalid, c.err)
	case c.redirects < 0:
		return nil, errRedirects
	case c.retries < 0:
		return nil, fmt.Errorf("%w: MaxRetries takes 0 or more", ErrInvalid)
	}
	hasBody := c.body != nil
	for _, o := range c.overrides {
		hasBody = hasBody || o.Body != nil
		if o.URL != "" {
			from.url = o.URL
		}
		if o.Method != "" {
			from.method = o.Method
		}
		if o.Headers != nil {
			from.headers = http.Header{}
			for name, value := range joinHeaders(o.Headers) {
				setHeader(from.headers, name, value)
			}
		}
		if o.Body != nil {
			from.body = o.Body
		}
	}
	if from.hasBody && from.body == nil && !hasBody {
		return nil, fmt.Errorf("%w: the browser does not show the body of this request, a file or a long one: give one with an option, or use Continue", ErrInvalid)
	}
	if c.body != nil {
		from.body = c.body
		if from.hasBody || !hasHeader(from.headers, "Content-Type") { // or it is that of the body before
			setHeader(from.headers, "Content-Type", c.contentType)
		}
	}
	for name, value := range c.headers {
		setHeader(from.headers, name, value)
	}
	for _, name := range []string{"Content-Length", "Transfer-Encoding", "Trailer"} { // net/http writes them
		setHeader(from.headers, name)
	}
	if !hasHeader(from.headers, "Accept-Encoding") {
		setHeader(from.headers, "Accept-Encoding", "gzip, deflate")
	}
	_, u, err := at.address(from.url)
	if err != nil {
		return nil, err
	}
	q := &outgoing{url: u, method: strings.ToUpper(from.method), headers: from.headers, body: from.body, lax: c.ignoreHTTPSErrors}
	if err := q.check(); err != nil {
		return nil, err
	}
	for _, more := range c.query {
		if u.RawQuery != "" {
			more = "&" + more
		}
		u.RawQuery += more
	}
	tidy(u)
	return q, nil
}

// withoutLogin removes the user and the password of an address.
func withoutLogin(address string) string {
	return login.ReplaceAllString(address, "$1")
}

var login = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9+.-]*://)[^/?#]*@`)

// APIResponse is the answer to a request of an APIContext. Its content is there already.
//
//saltimbanquetest:wrap
type APIResponse struct {
	context    *BrowserContext
	url        string
	status     int
	statusText string
	headers    http.Header
	body       []byte
	timing     Timing
	remoteAddr string
	tls        *TLSInfo
}

// URL returns the address that answered, after redirects.
func (r *APIResponse) URL() string { return r.url }

// Status returns the status code, such as 200.
func (r *APIResponse) Status() int { return r.status }

// StatusText returns the text after the code, such as "Not Found".
func (r *APIResponse) StatusText() string { return r.statusText }

// OK reports whether the status is one from 200 to 299.
func (r *APIResponse) OK() bool { return r.status >= 200 && r.status <= 299 }

// Headers returns the headers of the answer, Set-Cookie included.
func (r *APIResponse) Headers() http.Header { return r.headers.Clone() }

// Body returns the content, without compression. The slice must not be changed.
func (r *APIResponse) Body() []byte { return r.body }

// Text returns the content as a text. It does not look at the encoding that the headers name.
func (r *APIResponse) Text() string { return string(r.body) }

// JSON decodes the content into out.
func (r *APIResponse) JSON(out any) error {
	if err := json.Unmarshal(r.body, out); err != nil {
		return r.context.redact(&Error{Op: "read the body of", Target: r.url, Reason: "it is no JSON: " + err.Error(), Err: err})
	}
	return nil
}

// Timing returns when what happened, see Timing.
func (r *APIResponse) Timing() Timing { return r.timing }

// RemoteAddr returns host and port of the server.
func (r *APIResponse) RemoteAddr() string { return r.remoteAddr }

// TLS returns the certificate of the server, or nil without one.
func (r *APIResponse) TLS() *TLSInfo { return r.tls }

const summaryLimit = 1000

// summary is the status with the start of a content that is a text.
func (r *APIResponse) summary() string {
	text := strings.TrimSpace(fmt.Sprintf("%d %s", r.status, r.statusText))
	start := bytes.TrimSpace(r.body)
	if len(start) == 0 || bytes.IndexByte(start, 0) >= 0 {
		return text
	}
	more := ""
	if len(start) > summaryLimit {
		start, more = start[:summaryLimit], "..."
	}
	return text + "\n" + strings.ToValidUTF8(string(start), "") + more
}
