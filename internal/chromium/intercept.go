package chromium

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/nanostack-dev/saltimbanque/internal/chromium/cdp"
	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// All functions of this file that belong to network run with its mu held.

// heldRequest is a request that the page has told of, and that Fetch did not stop yet.
type heldRequest struct {
	from  *source
	event *requestEvent
}

// pausedRequest is a request that waits until somebody decides. nil is one that does not.
type pausedRequest struct {
	session *cdp.Session
	id      string // of Fetch
	request requestPayload
}

// setIntercepting changes whether requests wait. A request that is held then goes on.
func (n *network) setIntercepting(on bool) {
	n.intercepting = on
	if on {
		return
	}
	for id := range n.held {
		n.letPass(id)
	}
	clear(n.paused) // Fetch.disable lets them go
}

type order struct {
	method string
	args   any
}

// intercepting returns what makes the requests of a process wait. The requests of a worker
// stop in the renderer of its page.
func intercepting(at *source, on bool) []order {
	list := []order{{"Network.setCacheDisabled", params{"cacheDisabled": on}}}
	switch {
	case at.worker != nil:
	case on:
		list = append(list, order{"Fetch.enable", params{"patterns": []params{{"urlPattern": "*", "requestStage": "Request"}}}})
	default:
		list = append(list, order{"Fetch.disable", nil})
	}
	return list
}

// letPass starts a request that was held, although nothing has stopped it: a service worker
// has answered it, or it has failed.
func (n *network) letPass(id string) {
	if h := n.held[id]; h != nil {
		delete(n.held, id)
		n.start(h.from, h.event, nil)
	}
}

func (n *network) onPaused(session *cdp.Session, raw json.RawMessage) {
	e := decode[struct {
		RequestID    string         `json:"requestId"`
		NetworkID    string         `json:"networkId"`
		RedirectedID string         `json:"redirectedRequestId"`
		Request      requestPayload `json:"request"`
	}](raw)
	paused := &pausedRequest{session, e.RequestID, e.Request}
	held, x := n.held[e.NetworkID], n.exchanges[e.NetworkID]
	switch {
	case e.NetworkID == "":
		paused.release()
	case held != nil:
		delete(n.held, e.NetworkID)
		n.start(held.from, held.event, paused)
	case x != nil && x.last != nil && e.RedirectedID == "":
		if c := x.last.changes; c != nil { // the browser sends it again, with a password for example
			paused.resume(*c, nil)
			return
		}
		paused.release()
	default:
		n.paused[e.NetworkID] = paused
	}
}

func (p *pausedRequest) send(method string, args params, done func(error)) {
	args["requestId"] = p.id
	p.session.Send(method, args, func(_ json.RawMessage, err error) {
		if err != nil && (isLost(err) || strings.Contains(err.Error(), "Invalid InterceptionId") || strings.Contains(err.Error(), "domain is not enabled")) {
			err = nil // the page has given the request up, or it went on without us
		}
		if done != nil {
			done(translate(err))
		}
	})
}

// release lets the request go on as it is.
func (p *pausedRequest) release() {
	if p != nil {
		p.send("Fetch.continueRequest", params{}, nil)
	}
}

// follow does the same for a redirect, with the headers that the route of the first request
// has set.
func (p *pausedRequest) follow(headers []driver.Header) {
	args := params{}
	if len(headers) > 0 {
		all := slices.Clone(headers)
		for name, value := range p.request.Headers {
			if !slices.ContainsFunc(headers, func(h driver.Header) bool { return strings.EqualFold(h.Name, name) }) {
				all = append(all, driver.Header{Name: name, Value: value})
			}
		}
		args["headers"] = headerList(all)
	}
	p.send("Fetch.continueRequest", args, nil)
}

func (p *pausedRequest) resume(c driver.Changes, done func(error)) {
	args := params{}
	for name, value := range map[string]string{"url": c.URL, "method": c.Method} {
		if value != "" {
			args[name] = value
		}
	}
	if c.Headers != nil {
		args["headers"] = headerList(c.Headers)
	}
	if c.Body != nil {
		args["postData"] = base64.StdEncoding.EncodeToString(c.Body)
	}
	p.send("Fetch.continueRequest", args, done)
}

// headerList leaves cookies out: the browser adds its own.
func headerList(headers []driver.Header) []params {
	list := []params{}
	for _, h := range headers {
		if !strings.EqualFold(h.Name, "cookie") {
			list = append(list, params{"name": h.Name, "value": h.Value})
		}
	}
	return list
}

// allow answers the question before a request to another site, so that the request itself
// comes to its route. With Fetch on, the question reaches no server that could answer it.
func (p *pausedRequest) allow() {
	if p == nil {
		return
	}
	asked := func(name string) string { return headerOf(p.request.Headers, name) }
	headers := []params{
		{"name": "Access-Control-Allow-Origin", "value": cmp.Or(asked("Origin"), "*")},
		{"name": "Access-Control-Allow-Methods", "value": cmp.Or(asked("Access-Control-Request-Method"), "GET, POST, OPTIONS, DELETE")},
		{"name": "Access-Control-Allow-Credentials", "value": "true"},
	}
	if names := asked("Access-Control-Request-Headers"); names != "" {
		headers = append(headers, params{"name": "Access-Control-Allow-Headers", "value": names})
	}
	p.send("Fetch.fulfillRequest", params{"responseCode": http.StatusNoContent, "responseHeaders": headers}, nil)
}

// route is the decision about one request.
type route struct {
	hop     *hop
	paused  *pausedRequest
	decided atomic.Bool
}

var _ driver.Route = (*route)(nil)

// Continue sends the request to the server.
func (r *route) Continue(c driver.Changes, done func(error)) {
	if r.decided.Swap(true) {
		return
	}
	r.hop.network.mu.Lock()
	r.hop.changes = &c
	r.hop.network.mu.Unlock()
	r.paused.resume(c, done)
}

// Fulfill answers in place of the server.
func (r *route) Fulfill(reply driver.Reply, done func(error)) {
	if r.decided.Swap(true) {
		return
	}
	r.hop.network.mu.Lock()
	r.hop.filled = true
	r.hop.network.mu.Unlock()
	headers := []params{}
	for _, h := range reply.Headers {
		headers = append(headers, params{"name": h.Name, "value": h.Value})
	}
	r.paused.send("Fetch.fulfillRequest", params{
		"responseCode": reply.Status, "responsePhrase": cmp.Or(http.StatusText(reply.Status), "Unknown"),
		"responseHeaders": headers, "body": base64.StdEncoding.EncodeToString(reply.Body),
	}, done)
}

// abortReasons are the names of Playwright.
var abortReasons = map[string]string{
	"aborted": "Aborted", "accessdenied": "AccessDenied", "addressunreachable": "AddressUnreachable",
	"blockedbyclient": "BlockedByClient", "blockedbyresponse": "BlockedByResponse", "connectionaborted": "ConnectionAborted",
	"connectionclosed": "ConnectionClosed", "connectionfailed": "ConnectionFailed", "connectionrefused": "ConnectionRefused",
	"connectionreset": "ConnectionReset", "internetdisconnected": "InternetDisconnected",
	"namenotresolved": "NameNotResolved", "timedout": "TimedOut", "failed": "Failed",
}

// Abort makes the request fail.
func (r *route) Abort(reason string, done func(error)) error {
	name := abortReasons[reason]
	if name == "" {
		return fmt.Errorf("no such reason: %q", reason)
	}
	if !r.decided.Swap(true) {
		r.paused.send("Fetch.failRequest", params{"errorReason": name}, done)
	}
	return nil
}
