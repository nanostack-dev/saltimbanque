package saltimbanque

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
)

// RouteWebSocket gives the WebSockets with a matching address to handler, which plays the
// server, or stands between the page and the server. pattern is that of Route; a glob without
// a scheme starts from BaseURL. Of several routes the one that was added last gets it.
//
// The connection opens when handler has returned, or when it has sent the first message. After
// ConnectToServer it opens with the one to the server.
//
// Only connections that the page opens later have the route, and those of workers never do.
// Each connection has a goroutine of its own, which calls handler and then its functions one
// after the other.
//
//	page.RouteWebSocket(ctx, "wss://chat.test/**", func(r *saltimbanque.WebSocketRoute) {
//		r.HandleMessage(func(m saltimbanque.WebSocketMessage) { r.SendText("echo " + m.Text()) })
//	})
func (p *Page) RouteWebSocket(ctx context.Context, pattern any, handler func(*WebSocketRoute)) (*Listener, error) {
	return routeSockets(ctx, p, p.context, pattern, handler)
}

// RouteWebSocket is that of Page for all pages of the context. The routes of a page come
// before those of the context.
func (c *BrowserContext) RouteWebSocket(ctx context.Context, pattern any, handler func(*WebSocketRoute)) (*Listener, error) {
	return routeSockets(ctx, c, c, pattern, handler)
}

// WebSocketRoute is one side of a connection that has a route: the page, or the server of
// ConnectToServer. All methods can be called from any goroutine, and do nothing after the end
// of the side.
type WebSocketRoute struct {
	socket *routedSocket
	server bool

	// routedSocket.mu guards the rest.
	message func(WebSocketMessage)
	closed  func(code int, reason string)
	ended   bool
}

// URL returns the address that the page has asked for.
func (r *WebSocketRoute) URL() string { return r.socket.url }

// Protocols returns the subprotocols that the page has asked for.
func (r *WebSocketRoute) Protocols() []string { return slices.Clone(r.socket.protocols) }

// SendText sends a text to this side.
func (r *WebSocketRoute) SendText(text string) { r.Send(WebSocketMessage{Data: []byte(text)}) }

// SendBinary sends bytes to this side.
func (r *WebSocketRoute) SendBinary(data []byte) {
	r.Send(WebSocketMessage{Data: data, Binary: true})
}

// Send passes a message on to this side, as a text or as bytes.
func (r *WebSocketRoute) Send(m WebSocketMessage) {
	data := string(m.Data)
	if m.Binary {
		data = base64.StdEncoding.EncodeToString(m.Data)
	}
	order := "sendToPage"
	if r.server {
		order = "sendToServer"
	}
	r.socket.order(order, data, m.Binary)
}

// Codes that no script can send.
const (
	goneCode = 1001 // the page is gone
	noCode   = 1005
	lostCode = 1006
)

// Close closes this side with a code, or 0 for none, and a reason of up to 123 bytes. The
// other side is closed in the same way, unless HandleClose has a function for this one. A page
// may close a server only with 1000 or a code from 3000 to 4999; with another one the server
// gets none.
func (r *WebSocketRoute) Close(code int, reason string) {
	if code == 0 {
		code = noCode
	}
	if !r.server {
		r.socket.order("closePage", code, reason)
		r.socket.later(0, func() { r.end(code, reason) })
		return
	}
	if code != 1000 && (code < 3000 || code > 4999) || len(reason) > 123 {
		code, reason = noCode, ""
	}
	r.socket.order("closeServer", code, reason)
}

// HandleMessage gives the messages of this side to fn, in place of the other side. Without it
// they go there by themselves, if ConnectToServer was called.
func (r *WebSocketRoute) HandleMessage(fn func(WebSocketMessage)) {
	r.socket.mu.Lock()
	defer r.socket.mu.Unlock()
	r.message = fn
}

// HandleClose calls fn when this side ends, in place of closing the other one with the same
// code. 1005 means that there was no code, 1006 that the connection was lost, and 1001 that
// the page is gone. When a page closes its side, it hears of the end only after Close.
func (r *WebSocketRoute) HandleClose(fn func(code int, reason string)) {
	r.socket.mu.Lock()
	defer r.socket.mu.Unlock()
	r.closed = fn
}

// ConnectToServer opens the connection that the page has asked for, and returns the side of
// the server. The first messages for it wait until it is open. The two sides then get what the
// other one sends, until HandleMessage says otherwise.
func (r *WebSocketRoute) ConnectToServer() *WebSocketRoute {
	s := r.socket
	s.mu.Lock()
	first := !s.connected
	s.connected = true
	s.mu.Unlock()
	if first {
		s.order("connect")
	}
	return &s.server
}

// end tells of the end of a side, once. It runs in the turn of the connection.
func (r *WebSocketRoute) end(code int, reason string) {
	s := r.socket
	s.mu.Lock()
	fn, over := r.closed, r.ended
	r.ended = true
	connected, gone := s.connected, s.gone
	s.mu.Unlock()
	s.forget()
	switch {
	case over || r.server && !connected:
	case fn != nil:
		fn(code, reason)
	case gone:
	case r.server:
		s.page.Close(code, reason)
	case connected:
		s.server.Close(code, reason)
	default:
		s.order("closePage", code, reason)
	}
}

// socketRule is one call of RouteWebSocket.
type socketRule struct {
	matches urlMatcher
	handler func(*WebSocketRoute)
}

func routeSockets(ctx context.Context, to scripted, c *BrowserContext, pattern any, handler func(*WebSocketRoute)) (*Listener, error) {
	return listener(ctx, to, "route WebSockets", patternText(pattern), func(ctx context.Context) (func(), error) {
		if handler == nil {
			return nil, fmt.Errorf("%w: a route needs a handler", ErrInvalid)
		}
		matches, err := c.socketMatcher(pattern)
		if err != nil {
			return nil, err
		}
		r := &socketRule{matches, handler}
		b, own, applied := to.owner(), to.ownScripts(), make(chan struct{})
		b.mu.Lock()
		if len(own.sockets) == 0 {
			own.socketScript = own.add(b, driver.InitScript{Source: injected.WebSocket(), Binding: injected.Binding, Now: true})
		}
		own.sockets = append(own.sockets, r)
		to.sendScripts(func() { close(applied) }) // the script of another route can be on its way
		b.mu.Unlock()
		stop := func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if !slices.Contains(own.sockets, r) {
				return
			}
			if own.sockets = without(own.sockets, r); len(own.sockets) == 0 {
				own.remove(own.socketScript)
				to.sendScripts(nil)
			}
		}
		if err := inForce(ctx, to, applied); err != nil {
			stop()
			return nil, err
		}
		return stop, nil
	})
}

// routedKey names a WebSocket that the script of ours made.
type routedKey struct {
	world driver.World
	id    int
}

// routedSocket is a connection that waits for its route, or has one.
type routedSocket struct {
	key       routedKey
	owner     *Page
	frame     *Frame
	url       string
	protocols []string
	rules     []*socketRule      // the first one that fits gets it
	parts     [2]strings.Builder // of a long message: of the page, and of the server

	page, server WebSocketRoute

	mu        sync.Mutex // after browserState.mu
	connected bool       // to the server
	gone      bool       // the document has ended: no order arrives any more
	turns     []socketTurn
	waiting   int // bytes of turns
	running   bool
	flooded   bool
}

// socketTurn is something that the goroutine of the connection has to do.
type socketTurn struct {
	size int
	run  func()
}

// maxSocketBytes is what may wait for the functions of one connection. No message of a
// connection can be left out, so it ends when there are more.
const maxSocketBytes = 64 << 20

// turnSize is that of a turn without a message.
const turnSize = 200

// onSocketCall hears a WebSocket that our script made. browserState.mu is held.
func (p *Page) onSocketCall(f *Frame, w driver.World, call *injected.SocketCall) {
	key := routedKey{w, call.ID}
	if call.Type == "open" {
		p.openRouted(f, key, call)
		return
	}
	s := p.sockets.routed[key]
	if s == nil {
		return
	}
	switch side := &s.page; call.Type {
	case "fromServer":
		side = &s.server
		fallthrough
	case "fromPage":
		s.onPart(side, call)
	case "serverClosed":
		side = &s.server
		fallthrough
	case "pageClosed":
		s.later(0, func() { side.end(call.Code, call.Reason) })
	}
}

func (p *Page) openRouted(f *Frame, key routedKey, call *injected.SocketCall) {
	s := &routedSocket{key: key, owner: p, frame: f, url: call.URL, protocols: strings.Fields(call.Protocols)}
	s.page.socket, s.server.socket, s.server.server = s, s, true
	for _, list := range [][]*socketRule{p.scripts.sockets, p.context.scripts.sockets} {
		for _, r := range slices.Backward(list) {
			s.rules = append(s.rules, r)
		}
	}
	if len(p.sockets.routed) >= maxCalls {
		s.later(0, func() {
			p.remark(fmt.Sprintf("the page has more than %d WebSockets with a route, so the next ones fail", maxCalls))
			s.order("closePage", lostCode, "")
		})
		return
	}
	if p.sockets.routed == nil {
		p.sockets.routed = map[routedKey]*routedSocket{}
	}
	p.sockets.routed[key] = s
	s.later(0, s.begin)
}

// begin finds the route of the connection.
func (s *routedSocket) begin() {
	for _, r := range s.rules {
		if ok, err := r.matches(context.Background(), s.url); err != nil || !ok {
			continue
		}
		defer func() { // also when the handler ends its goroutine
			s.mu.Lock()
			connected := s.connected
			s.mu.Unlock()
			if !connected {
				s.order("opened")
			}
		}()
		r.handler(&s.page)
		return
	}
	s.order("pass")
	mu := &s.owner.browser.mu
	mu.Lock()
	defer mu.Unlock()
	delete(s.owner.sockets.routed, s.key)
}

// onPart takes a message, or a part of a long one. browserState.mu is held.
func (s *routedSocket) onPart(from *WebSocketRoute, call *injected.SocketCall) {
	parts := &s.parts[0]
	if from.server {
		parts = &s.parts[1]
	}
	if call.More || parts.Len() > 0 {
		if parts.Len()+len(call.Data) > maxSocketBytes {
			s.later(maxSocketBytes, nil) // which refuses it
			return
		}
		parts.WriteString(call.Data)
		if call.More {
			return
		}
		call.Data = parts.String()
		parts.Reset()
	}
	m := WebSocketMessage{Data: []byte(call.Data), Binary: call.Binary}
	if m.Binary {
		m.Data, _ = base64.StdEncoding.DecodeString(call.Data) // our script has written it
	}
	s.later(len(m.Data), func() { from.pass(m) })
}

// pass gives a message of this side to its function, or to the other side.
func (r *WebSocketRoute) pass(m WebSocketMessage) {
	s := r.socket
	s.mu.Lock()
	fn, connected := r.message, s.connected
	s.mu.Unlock()
	switch {
	case fn != nil:
		fn(m)
	case r.server:
		s.page.Send(m)
	case connected:
		s.server.Send(m)
	}
}

// later runs something in the turn of the connection.
func (s *routedSocket) later(size int, run func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.flooded {
		return
	}
	if s.waiting += size + turnSize; s.waiting > maxSocketBytes {
		s.flooded = true
		run = func() {
			s.owner.remark(fmt.Sprintf("the WebSocket %s was closed: its route has not taken %d MB of messages", s.url, maxSocketBytes>>20))
			s.order("closeServer", noCode, "")
			s.order("closePage", 1009, "")
		}
	}
	s.turns = append(s.turns, socketTurn{size + turnSize, run})
	if !s.running {
		s.running = true
		go s.run()
	}
}

func (s *routedSocket) run() {
	idle := false
	defer func() {
		if !idle { // a function has ended the goroutine, as t.Fatal does
			go s.run()
		}
	}()
	for {
		s.mu.Lock()
		if len(s.turns) == 0 {
			s.running, idle = false, true
			s.mu.Unlock()
			return
		}
		next := s.turns[0]
		s.turns = s.turns[1:]
		s.waiting -= next.size
		s.mu.Unlock()
		next.run()
	}
}

// order tells the script what to do with the connection.
func (s *routedSocket) order(what string, args ...any) {
	list := make([]driver.Value, 0, 2+len(args))
	for _, a := range append([]any{s.key.id, what}, args...) {
		raw, _ := json.Marshal(a) // a text and a number always encode
		list = append(list, driver.Value{JSON: raw})
	}
	s.key.world.Post(driver.Call{Source: injected.SocketOrder(), Function: true, Args: list})
}

// forget lets go of a connection whose sides have both ended.
func (s *routedSocket) forget() {
	mu := &s.owner.browser.mu
	mu.Lock()
	defer mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page.ended && (!s.connected || s.server.ended) {
		delete(s.owner.sockets.routed, s.key)
	}
}

// endRouted ends the connections of documents that are gone. browserState.mu is held.
func (p *Page) endRouted(gone func(*routedSocket) bool) {
	for key, s := range p.sockets.routed {
		if !gone(s) {
			continue
		}
		delete(p.sockets.routed, key)
		s.mu.Lock()
		s.gone = true
		s.mu.Unlock()
		s.later(0, func() {
			s.page.end(goneCode, "")
			s.server.end(goneCode, "")
		})
	}
}
