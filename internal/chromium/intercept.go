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

// Chromium tells of a request long before it sends it: of a web font that a click needs, and
// of all images while a script is on its way. Fetch that starts in between stops such a
// request, and nothing tells of it again. So network.missed has what is open also while nobody
// listens. TestRouteThatStartsWhileARequestIsOpen TestRouteThatStartsDuringAPageLoad

// heldRequest is a request that the page has told of, and that Fetch did not stop yet.
type heldRequest struct {
	from  *source
	event *requestEvent
}

// missedRequest is a request that the page has told of while nobody listened. When Fetch stops
// it, it goes on as it is, as one does that somebody heard of.
type missedRequest struct {
	from  *source
	event json.RawMessage // nil once hop is known
	hop   *hop            // nil until a document or a frame goes: nobody reads most events
}

// pausedRequest is a request that waits until somebody decides. nil is one that does not.
type pausedRequest struct {
	session *cdp.Session
	id      string         // of Fetch
	request requestPayload // without an address until start, when the event was too long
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
	for id, paused := range n.paused {
		delete(n.paused, id)
		paused.release() // Fetch may stay on for a login
	}
}

type order struct {
	method string
	args   any
}

// intercepting returns what a process has to hear after a change: its requests wait for their
// routes, or those to some origins do so for a login. The requests of a worker stop in the
// renderer of its page.
func intercepting(at *source, old, now driver.Watch) (list []order) {
	if old.Intercept != now.Intercept {
		list = append(list, order{"Network.setCacheDisabled", params{"cacheDisabled": now.Intercept}})
	}
	if at.worker != nil || old.Intercept == now.Intercept && old.Logins == now.Logins {
		return list
	}
	patterns := []params{}
	pattern := func(url string) { patterns = append(patterns, params{"urlPattern": url, "requestStage": "Request"}) }
	switch {
	case now.Intercept:
		pattern("*")
	case now.Logins != nil:
		// The browser asks for a login only where requests stop.
		for _, k := range *now.Logins {
			if k.Origin == "" {
				pattern("*")
			} else {
				pattern(k.Origin + "/*")
			}
		}
	default:
		return append(list, order{"Fetch.disable", nil})
	}
	args := params{"patterns": patterns}
	if now.Logins != nil {
		args["handleAuthRequests"] = true
	}
	return append(list, order{"Fetch.enable", args})
}

// maxAsked is how many requests with a login a network remembers.
const maxAsked = 1000

// onAuthRequired answers a server that asks for a login. It gets the same one only once:
// after that, the page sees the answer of the server.
func (n *network) onAuthRequired(session *cdp.Session, logins *[]driver.Login, raw json.RawMessage) {
	e := decode[struct {
		RequestID string `json:"requestId"`
		Challenge struct {
			Source string `json:"source"`
			Origin string `json:"origin"`
		} `json:"authChallenge"`
	}](raw)
	answer := params{"response": "Default"}
	switch {
	case e.Challenge.Source == "Proxy" || logins == nil:
	case slices.Contains(n.asked, e.RequestID):
		// The server has refused them. Without this, a full browser shows an error in place of what
		// the server has sent.
		answer = params{"response": "CancelAuth"}
	default:
		for _, k := range *logins {
			if k.Origin == "" || k.Origin == e.Challenge.Origin {
				answer = params{"response": "ProvideCredentials", "username": k.Username, "password": k.Password}
				n.asked = append(n.asked, e.RequestID)
				break
			}
		}
		if len(n.asked) > maxAsked {
			n.asked = slices.Delete(n.asked, 0, maxAsked/2)
		}
	}
	session.Send("Fetch.continueWithAuth", params{"requestId": e.RequestID, "authChallengeResponse": answer}, nil)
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
	case !n.intercepting: // it stops for a login only
		paused.release()
	case e.NetworkID == "" && e.Request.URL == "": // nobody could say that it had no route
		paused.send("Fetch.failRequest", params{"errorReason": abortReasons["blockedbyclient"]}, nil)
	case e.NetworkID == "":
		paused.release()
	case n.missed[e.NetworkID] != nil: // nothing more will tell of it
		paused.release()
	case held != nil:
		delete(n.held, e.NetworkID)
		n.start(held.from, held.event, paused)
	case x != nil && x.last != nil && e.RedirectedID == "":
		if c := x.last.changes; c != nil { // the browser sends it again, with a password for example
			paused.resume(*c)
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

// resume lets the request go on with changes.
func (p *pausedRequest) resume(c driver.Changes) { p.send("Fetch.continueRequest", p.with(c), nil) }

// with returns the changes as the protocol writes them.
func (p *pausedRequest) with(c driver.Changes) params {
	args := params{}
	for name, value := range map[string]string{"url": c.URL, "method": c.Method} {
		if value != "" {
			args[name] = value
		}
	}
	if c.Headers != nil {
		list := []params{}
		for _, h := range p.headers(c.Headers) {
			if !strings.EqualFold(h.Name, "cookie") { // the browser adds its own
				list = append(list, params{"name": h.Name, "value": h.Value})
			}
		}
		args["headers"] = list
	}
	if c.Body != nil {
		args["postData"] = base64.StdEncoding.EncodeToString(c.Body)
	}
	return args
}

// headers returns the changed headers, in which those that belong to the browser keep the
// value of this request.
func (p *pausedRequest) headers(changed []driver.Header) []driver.Header {
	all := slices.DeleteFunc(slices.Clone(changed), ownHeader)
	for name, value := range p.request.Headers {
		if h := (driver.Header{Name: name, Value: value}); ownHeader(h) {
			all = append(all, h)
		}
	}
	return all
}

// ownHeaders are those that a script cannot set either, as Playwright has them
// (server/network.ts).
var ownHeaders = []string{
	"accept-charset", "accept-encoding", "access-control-request-headers", "access-control-request-method", "connection",
	"content-length", "cookie", "date", "dnt", "expect", "host", "keep-alive", "origin", "referer", "set-cookie", "te", "trailer",
	"transfer-encoding", "upgrade", "via",
}

func ownHeader(h driver.Header) bool {
	switch name := strings.ToLower(h.Name); name {
	case "x-http-method", "x-http-method-override", "x-method-override":
		return slices.Contains([]string{"CONNECT", "TRACE", "TRACK"}, strings.ToUpper(h.Value))
	default:
		return slices.Contains(ownHeaders, name) || strings.HasPrefix(name, "proxy-") || strings.HasPrefix(name, "sec-")
	}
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

// decide sends the decision, unless there is one. One that the browser refuses is none.
func (r *route) decide(changes *driver.Changes, method string, args params, done func(error)) {
	if r.decided.Swap(true) {
		return
	}
	r.hop.network.mu.Lock()
	r.hop.changes, r.hop.filled = changes, method == "Fetch.fulfillRequest"
	r.hop.network.mu.Unlock()
	r.paused.send(method, args, func(err error) {
		if err != nil {
			r.decided.Store(false)
		}
		if done != nil {
			done(err)
		}
	})
}

// Continue sends the request to the server.
func (r *route) Continue(c driver.Changes, done func(error)) {
	r.decide(&c, "Fetch.continueRequest", r.paused.with(c), done)
}

// Fulfill answers in place of the server.
func (r *route) Fulfill(reply driver.Reply, done func(error)) {
	headers := []params{}
	for _, h := range reply.Headers {
		headers = append(headers, params{"name": h.Name, "value": h.Value})
	}
	r.hop.network.mu.Lock()
	r.hop.routed = reply.Routed
	r.hop.network.mu.Unlock()
	r.decide(nil, "Fetch.fulfillRequest", params{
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
	r.decide(nil, "Fetch.failRequest", params{"errorReason": name}, done)
	return nil
}
