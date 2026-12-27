package chromium

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// The Network domain is always on, because only it says that a navigation ended without a
// new document (204, download, mailto, cancelled). The pairing of its events follows
// Playwright's CRNetworkManager (server/chromium/crNetworkManager.ts).

type requestEvent struct {
	RequestID string           `json:"requestId"`
	LoaderID  string           `json:"loaderId"`
	Type      string           `json:"type"`
	FrameID   driver.FrameID   `json:"frameId"`
	Timestamp float64          `json:"timestamp"` // seconds of a clock of its own
	WallTime  float64          `json:"wallTime"`  // seconds since 1970
	Request   requestPayload   `json:"request"`
	Redirect  *responsePayload `json:"redirectResponse"`
	Extra     bool             `json:"redirectHasExtraInfo"`
	Initiator struct {
		Type string `json:"type"`
	} `json:"initiator"`
}

// isDocument tells a navigation from what a document loads. The browser gives such a
// request the id of the document.
func (e *requestEvent) isDocument() bool { return e.Type == "Document" && e.RequestID == e.LoaderID }

type requestPayload struct {
	URL     string            `json:"url"`
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
	HasBody bool              `json:"hasPostData"`
	Body    []struct {
		Bytes []byte `json:"bytes"`
	} `json:"postDataEntries"`
}

func (r *requestPayload) body() []byte {
	var all []byte
	for _, part := range r.Body {
		all = append(all, part.Bytes...)
	}
	return all
}

type responsePayload struct {
	URL               string            `json:"url"`
	Status            int               `json:"status"`
	StatusText        string            `json:"statusText"`
	Headers           map[string]string `json:"headers"`
	Protocol          string            `json:"protocol"`
	RemoteIP          string            `json:"remoteIPAddress"`
	RemotePort        int               `json:"remotePort"`
	FromServiceWorker bool              `json:"fromServiceWorker"`
	Timing            *struct {
		RequestTime  float64 `json:"requestTime"` // seconds; the others are milliseconds after it
		DNSStart     float64 `json:"dnsStart"`
		DNSEnd       float64 `json:"dnsEnd"`
		ConnectStart float64 `json:"connectStart"`
		TLSStart     float64 `json:"sslStart"`
		ConnectEnd   float64 `json:"connectEnd"`
		SendStart    float64 `json:"sendStart"`
		HeadersEnd   float64 `json:"receiveHeadersEnd"`
	} `json:"timing"`
	Security *struct {
		Protocol  string  `json:"protocol"`
		Subject   string  `json:"subjectName"`
		Issuer    string  `json:"issuer"`
		ValidFrom float64 `json:"validFrom"`
		ValidTo   float64 `json:"validTo"`
	} `json:"securityDetails"`
}

type endEvent struct {
	Timestamp     float64 `json:"timestamp"`
	EncodedLength float64 `json:"encodedDataLength"`
	ErrorText     string  `json:"errorText"`
	BlockedReason string  `json:"blockedReason"`
}

type extraInfo struct {
	Headers map[string]string `json:"headers"`
	Text    string            `json:"headersText"`
}

// source is where events of the network come from: a renderer, a worker or a service worker.
type source struct {
	cdp    *cdp.Session
	worker *frame        // the frame that a worker belongs to
	script *workerScript // of a worker
	on     bool          // Network.enable was sent
	keeps  bool          // the content of responses that start now
}

// network follows the requests of a page with its workers, or those of a service worker.
// They belong to all processes of a page: an iframe asks for its document in one, and gets
// it in another.
type network struct {
	mu        *sync.Mutex // guards everything here; the callers of all methods hold it
	prefix    string      // makes the ids unique in the browser
	context   driver.ContextID
	worker    driver.WorkerID // a service worker
	tell      func(driver.Event)
	exchanges map[string]*exchange // by the id of the browser
	early     []string             // exchanges that began with ExtraInfo

	// frameOf returns the frame of a request, if there is one. Without known, the request
	// is of no interest.
	frameOf func(from *source, e *requestEvent) (f *frame, known bool)

	// While requests are intercepted, each one begins with two events, in any order.
	intercepting bool
	held         map[string]*heldRequest
	paused       map[string]*pausedRequest

	// missed are the requests that began while nobody listened, until they have an answer. The
	// browser can hold one back for long, and Fetch then stops it although it began before.
	missed map[string]*missedRequest

	asked []string // requests of Fetch that have got their login

	sockets map[string]*socket // by the id of the browser
}

func newNetwork(mu *sync.Mutex, tell func(driver.Event)) network {
	return network{mu: mu, tell: tell, exchanges: map[string]*exchange{}, held: map[string]*heldRequest{}, paused: map[string]*pausedRequest{}, missed: map[string]*missedRequest{}}
}

// exchange is a request with its redirects, which share one id of the browser.
type exchange struct {
	id        string
	hops      int
	last      *hop // nil until it is known
	fromCache bool // of the renderer

	// The headers of the network come in the order of the hops, before or after the events
	// that say that they come.
	sent, received []extraInfo
	expecting      []*hop
	matched        int
}

// hop is one request on the network.
type hop struct {
	network  *network
	id       string // of the browser
	name     driver.RequestID
	document driver.NavigationID
	frame    *frame // nil when nobody knows it, and in a service worker
	loader   string // the document that asked
	from     *source
	request  requestPayload
	kind     string
	began    float64 // timestamp
	wall     float64
	start    float64 // timestamp that Timing.Start stands for
	status   int     // of the answer; 0 without one
	length   string  // content-length of the answer
	filled   bool    // the engine answered in place of the server
	routed   bool    // and the next hop gets a route too
	changes  *driver.Changes
}

// earlyExchanges bounds what waits for a request that nobody told of.
const earlyExchanges = 200

// requestID reads the id of an event without the rest: a page has many requests, and most
// of the time nobody asks for them.
func requestID(raw json.RawMessage) string {
	if rest, ok := strings.CutPrefix(string(raw[:min(len(raw), 100)]), `{"requestId":"`); ok {
		if id, _, ok := strings.Cut(rest, `"`); ok {
			return id
		}
	}
	return decode[struct {
		RequestID string `json:"requestId"`
	}](raw).RequestID
}

// onEvent handles an event of the Network domain. Without all, only documents count.
func (n *network) onEvent(from *source, all bool, method string, raw json.RawMessage) {
	id := requestID(raw)
	x := n.exchanges[id]
	// The id of a request that asks for no document has a point.
	unwanted := !all && strings.Contains(id, ".")
	switch method {
	case "Network.requestWillBeSent":
		if unwanted {
			n.missed[id] = &missedRequest{from: from, event: raw}
			return
		}
		delete(n.missed, id)
	case "Network.responseReceived", "Network.loadingFinished", "Network.loadingFailed":
		delete(n.missed, id)
	}
	if x == nil && unwanted {
		return
	}
	switch method {
	case "Network.requestWillBeSent":
		e := decode[requestEvent](raw)
		inline := strings.HasPrefix(e.Request.URL, "data:")
		if e.Request.URL == "" || !e.isDocument() && (!all || inline) {
			return // without an address the event was too long
		}
		n.letPass(id)
		paused := n.paused[id]
		if n.intercepting && !inline && paused == nil {
			n.held[id] = &heldRequest{from, &e}
			return
		}
		delete(n.paused, id)
		n.start(from, &e, paused)
	case "Network.requestWillBeSentExtraInfo":
		x = n.exchange(id)
		x.sent = append(x.sent, decode[extraInfo](raw))
		n.match(x)
	case "Network.responseReceivedExtraInfo":
		x = n.exchange(id)
		x.received = append(x.received, decode[extraInfo](raw))
		n.match(x)
	case "Network.requestServedFromCache":
		n.exchange(id).fromCache = true
	case "Network.responseReceived":
		n.letPass(id)
		if x = n.exchanges[id]; x != nil && x.last != nil {
			e := decode[struct {
				Response responsePayload `json:"response"`
				Extra    bool            `json:"hasExtraInfo"`
			}](raw)
			x.last.moveTo(from)
			n.answer(x, x.last, &e.Response, e.Extra)
		}
	case "Network.loadingFinished", "Network.loadingFailed":
		n.letPass(id)
		if x = n.exchanges[id]; x != nil && x.last != nil {
			x.last.moveTo(from)
			n.finish(x, decode[endEvent](raw), method == "Network.loadingFailed")
		}
	}
}

// exchange returns what is known of an id. Events with headers can come before the request.
func (n *network) exchange(id string) *exchange {
	x := n.exchanges[id]
	if x == nil {
		x = &exchange{id: id}
		n.exchanges[id] = x
		if n.early = append(n.early, id); len(n.early) > earlyExchanges {
			if old := n.exchanges[n.early[0]]; old != nil && old.hops == 0 {
				delete(n.exchanges, old.id)
			}
			n.early = n.early[1:]
		}
	}
	return x
}

// start tells of a request. paused is that of Fetch, when it waits for its route.
func (n *network) start(from *source, e *requestEvent, paused *pausedRequest) {
	// Before a request to another site the browser asks the server. Nobody hears of that.
	if e.Request.Method == http.MethodOptions && e.Initiator.Type == "preflight" {
		paused.allow()
		return
	}
	f, known := n.frameOf(from, e)
	if !known {
		paused.release()
		return
	}
	x := n.exchanges[e.RequestID]
	if x == nil {
		x = &exchange{id: e.RequestID}
		n.exchanges[x.id] = x
	}
	h := &hop{
		network: n, id: x.id, name: driver.RequestID(n.prefix + x.id), frame: f, loader: e.LoaderID, from: from,
		request: e.Request, kind: resourceType(e.Type), began: e.Timestamp, start: e.Timestamp, wall: e.WallTime,
	}
	if e.isDocument() {
		h.document = driver.NavigationID(e.LoaderID)
	}
	started := driver.RequestStarted{ID: h.name, Navigation: h.document, Context: n.context, Worker: n.worker, URL: e.Request.URL, Method: e.Request.Method, Type: h.kind, Start: moment(h.wall * 1000), Headers: e.Request.Headers, Body: e.Request.body(), HasBody: e.Request.HasBody}
	before := x.last
	if before != nil {
		if e.Redirect == nil {
			paused.release()
			return // the same request again
		}
		n.answer(x, before, e.Redirect, e.Extra)
		n.tell(driver.RequestEnded{ID: before.name, Redirected: true, At: before.after(e.Timestamp), Size: -1})
		started.RedirectedFrom = before.name
		if before.changes != nil { // the rest was for the first address
			h.changes = &driver.Changes{Headers: before.changes.Headers}
		}
	}
	if x.hops > 0 {
		h.name += driver.RequestID("#" + strconv.Itoa(x.hops))
		started.ID = h.name
	}
	x.hops++
	x.last = h
	if f != nil {
		started.Frame = f.id
		if h.document != "" {
			f.loading = e.LoaderID
		}
	}
	if paused != nil {
		if paused.request.URL == "" {
			paused.request = e.Request
		}
		h.request = paused.request
		started.URL, started.Method, started.Headers = h.request.URL, h.request.Method, h.request.Headers
		if started.Body = h.request.body(); len(started.Body) > maxRequestBody {
			started.Body = nil
		}
		switch {
		case before == nil && e.Redirect == nil || before != nil && before.routed:
			started.Route = &route{hop: h, paused: paused}
		case h.changes == nil || h.changes.Headers == nil:
			paused.release()
		default: // the browser has forgotten the headers of the route
			paused.resume(*h.changes)
			started.Headers = map[string]string{}
			for _, changed := range paused.headers(h.changes.Headers) {
				started.Headers[changed.Name] = changed.Value
			}
		}
	}
	h.request.Body = nil // the engine has it
	n.tell(started)
}

func resourceType(t string) string {
	switch t {
	case "Document", "Stylesheet", "Image", "Media", "Font", "Script", "TextTrack", "XHR", "Fetch", "EventSource", "WebSocket", "Manifest", "Ping":
		return strings.ToLower(t)
	case "CSPViolationReport":
		return "cspreport"
	}
	return "other"
}

// moveTo notes that another process goes on with a document, or a worker with its script.
func (h *hop) moveTo(from *source) {
	if h.document != "" || from.worker != nil {
		h.from = from
	}
}

// answer tells of a response. extra says that the headers of the network come too.
func (n *network) answer(x *exchange, h *hop, r *responsePayload, extra bool) {
	h.status, h.length = r.Status, headerOf(r.Headers, "content-length")
	started := driver.ResponseStarted{
		ID: h.name, URL: r.URL, Status: r.Status, StatusText: r.StatusText, Headers: r.Headers, Protocol: r.Protocol,
		FromServiceWorker: r.FromServiceWorker, Timing: h.timing(x, r),
	}
	if h.from.keeps {
		started.Content = h
	}
	if r.RemoteIP != "" {
		started.RemoteAddr = net.JoinHostPort(strings.Trim(r.RemoteIP, "[]"), strconv.Itoa(r.RemotePort))
	}
	if s := r.Security; s != nil {
		started.TLS = &driver.TLS{Protocol: s.Protocol, Subject: s.Subject, Issuer: s.Issuer, ValidFrom: moment(s.ValidFrom * 1000), ValidTo: moment(s.ValidTo * 1000)}
	}
	n.tell(started)
	if !extra || x.fromCache {
		n.tell(driver.HeadersKnown{ID: h.name})
		return
	}
	x.expecting = append(x.expecting, h)
	n.match(x)
}

func headerOf(headers map[string]string, name string) string {
	for key, value := range headers {
		if strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}

// timing converts the moments of a response, with those of a request that no network saw.
func (h *hop) timing(x *exchange, r *responsePayload) driver.Timing {
	if r.Timing == nil || x.fromCache {
		return driver.Timing{Start: moment(h.wall * 1000), DNSStart: -1, DNSEnd: -1, ConnectStart: -1, TLSStart: -1, ConnectEnd: -1, RequestStart: -1, ResponseStart: -1}
	}
	t := r.Timing
	h.start = t.RequestTime
	after := func(ms float64) time.Duration {
		if ms < 0 {
			return -1
		}
		return time.Duration(ms * float64(time.Millisecond))
	}
	return driver.Timing{
		Start:    moment((t.RequestTime - h.began + h.wall) * 1000),
		DNSStart: after(t.DNSStart), DNSEnd: after(t.DNSEnd), ConnectStart: after(t.ConnectStart), TLSStart: after(t.TLSStart),
		ConnectEnd: after(t.ConnectEnd), RequestStart: after(t.SendStart), ResponseStart: after(t.HeadersEnd),
	}
}

// after returns how long after the start of the request something was.
func (h *hop) after(timestamp float64) time.Duration {
	return max(0, time.Duration((timestamp-h.start)*float64(time.Second)))
}

// match tells of the headers of the network that are there.
func (n *network) match(x *exchange) {
	for ; x.matched < len(x.expecting) && x.matched < min(len(x.sent), len(x.received)); x.matched++ {
		sent, received := x.sent[x.matched], x.received[x.matched]
		n.tell(driver.HeadersKnown{ID: x.expecting[x.matched].name, Request: sent.Headers, Response: received.Headers, ResponseSize: int64(len(received.Text))})
	}
	if x.hops > 0 && x.last == nil && x.matched == len(x.expecting) {
		delete(n.exchanges, x.id)
	}
}

// finish tells of the end of a request.
func (n *network) finish(x *exchange, e endEvent, failed bool) {
	h := x.last
	x.last = nil
	ended := driver.RequestEnded{ID: h.name, Navigation: h.document, At: h.after(e.Timestamp), Size: int64(e.EncodedLength)}
	if failed {
		ended.Size = -1
		ended.Failure = cmp.Or(e.ErrorText, e.BlockedReason)
		switch {
		case h.document != "" && ended.Failure == responseCodeError, h.document == "" && h.status == http.StatusNoContent:
			ended.Failure = "" // the server did answer
		case h.document != "" && h.frame != nil && h.frame.loading == x.id:
			h.frame.loading = ""
		}
		ended.Canceled = ended.Failure == abortedError
	}
	if h.status == 0 {
		n.tell(n.unanswered(x, h))
	}
	n.tell(ended)
	n.match(x)
}

// unanswered returns the headers of a request that got no answer.
func (n *network) unanswered(x *exchange, h *hop) driver.HeadersKnown {
	known := driver.HeadersKnown{ID: h.name}
	if len(x.sent) > len(x.expecting) {
		known.Request = x.sent[len(x.expecting)].Headers
	}
	return known
}

// busy reports whether something is still to come about a request that is known.
func (n *network) busy() bool {
	for _, x := range n.exchanges {
		if x.last != nil || x.matched < len(x.expecting) {
			return true
		}
	}
	return false
}

// abandon ends the requests of a document that is gone. The browser does not always tell.
func (n *network) abandon(gone func(*hop) bool) {
	for id, m := range n.missed {
		if m.hop == nil { // once: a page can remove many frames while much is open
			e := decode[requestEvent](m.event)
			f, known := n.frameOf(m.from, &e)
			if !known {
				delete(n.missed, id)
				continue
			}
			m.hop, m.event = &hop{frame: f, loader: e.LoaderID, from: m.from}, nil
		}
		if gone(m.hop) {
			delete(n.missed, id)
		}
	}
	for id, x := range n.exchanges {
		switch h := x.last; {
		case h != nil && gone(h):
			x.last = nil
			if h.status == 0 {
				n.tell(n.unanswered(x, h))
			}
			n.tell(driver.RequestEnded{ID: h.name, Navigation: h.document, Failure: abortedError, Canceled: true, At: -1, Size: -1})
		case h != nil || x.hops == 0 || !gone(x.expecting[len(x.expecting)-1]):
			continue
		}
		for _, late := range x.expecting[x.matched:] { // nobody knows whether they come
			n.tell(driver.HeadersKnown{ID: late.name})
		}
		delete(n.exchanges, id)
	}
}

// Results of a request that need care. For an error status without a body, the server did
// answer, so it is not a failure.
const (
	responseCodeError = "net::ERR_HTTP_RESPONSE_CODE_FAILURE"
	abortedError      = "net::ERR_ABORTED"
)

// Read sends the command before it returns: the page can leave at any moment. done runs on a
// goroutine of its own.
func (h *hop) Read(done func([]byte, error)) {
	h.network.mu.Lock()
	defer h.network.mu.Unlock()
	s, size, filled := h.from.cdp, h.length, h.filled
	s.Send("Network.getResponseBody", params{"requestId": h.id}, func(raw json.RawMessage, err error) {
		go func() {
			data, err := contentOf(raw, err)
			empty := err == nil && len(data) == 0 && size != "" && size != "0" && !filled
			if empty && h.request.Method == http.MethodGet && slices.Contains(loadedAgain, h.kind) {
				data, err = h.load(context.Background(), s) // ends with the session
			}
			done(data, err)
		}()
	})
}

func contentOf(raw json.RawMessage, err error) ([]byte, error) {
	switch {
	case isRefused(err) && strings.Contains(err.Error(), "evicted"):
		return nil, driver.ErrTooLarge
	case isRefused(err), errors.Is(err, cdp.ErrSessionClosed):
		return nil, driver.ErrForgotten
	case err != nil:
		return nil, translate(err)
	}
	body := decode[encoded](raw)
	return body.bytes()
}

// encoded is content as the protocol writes it.
type encoded struct {
	Body   string `json:"body"`
	Data   string `json:"data"`
	Base64 bool   `json:"base64Encoded"`
	EOF    bool   `json:"eof"`
}

func (e *encoded) bytes() ([]byte, error) {
	text := cmp.Or(e.Body, e.Data)
	if e.Base64 {
		return base64.StdEncoding.DecodeString(text)
	}
	return []byte(text), nil
}

// loadedAgain are the kinds whose content the browser can hold in a cache of its own, where
// Network.getResponseBody finds nothing. It is safe to ask for them twice.
var loadedAgain = []string{"font", "image", "manifest", "media", "script", "stylesheet", "texttrack"}

// load asks for the address again, as the page would.
func (h *hop) load(ctx context.Context, s *cdp.Session) ([]byte, error) {
	args := params{"url": h.request.URL, "options": params{"disableCache": false, "includeCredentials": true}}
	h.network.mu.Lock()
	if h.frame != nil {
		args["frameId"] = h.frame.id
	}
	h.network.mu.Unlock()
	var found struct {
		Resource struct {
			Stream string `json:"stream"`
		} `json:"resource"`
	}
	if err := s.Call(ctx, "Network.loadNetworkResource", args, &found); err != nil {
		return nil, translate(err)
	}
	if found.Resource.Stream == "" {
		return nil, driver.ErrForgotten
	}
	defer s.Send("IO.close", params{"handle": found.Resource.Stream}, nil)
	var all bytes.Buffer
	if err := copyStream(ctx, s, found.Resource.Stream, &all); err != nil {
		return nil, err
	}
	return all.Bytes(), nil
}

// copyStream copies what is there of a stream, from where the last call has stopped.
func copyStream(ctx context.Context, s *cdp.Session, stream string, to io.Writer) error {
	for {
		var part encoded
		if err := s.Call(ctx, "IO.read", params{"handle": stream}, &part); err != nil {
			return translate(err)
		}
		data, err := part.bytes()
		if err != nil {
			return err
		}
		if _, err := to.Write(data); err != nil || part.EOF {
			return err
		}
	}
}

// fulfillEmpty answers any request of a hidden page with an empty document.
func (s *session) fulfillEmpty(requestID string) {
	s.cdp.Send("Fetch.fulfillRequest", params{
		"requestId": requestID, "responseCode": 200,
		"responseHeaders": []params{{"name": "Content-Type", "value": "text/html"}},
		"body":            base64.StdEncoding.EncodeToString([]byte("<html></html>")),
	}, nil)
}
