package saltimbanque

import (
	"context"
	"fmt"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// OnWebSocket calls fn when the page, an iframe or a worker of the page opens a WebSocket.
// The first messages wait until fn has returned, so a function that fn gives to OnReceived
// misses none.
//
//	page.OnWebSocket(func(s *saltimbanque.WebSocket) {
//		s.OnReceived(func(m saltimbanque.WebSocketMessage) { fmt.Println(s.URL(), m.Text()) })
//	})
func (p *Page) OnWebSocket(fn func(*WebSocket)) *Listener {
	return listen(&p.sockets.opened, fn, p, p.heard)
}

// WebSocket is a connection that a page has opened, see Page.OnWebSocket. Saltimbanque only
// listens to it. RouteWebSocket changes what it says.
type WebSocket struct {
	page *Page
	url  string
	over chan struct{} // closed when the functions have heard the end

	// browserState.mu guards the rest.
	closed bool
	taken  []*harSocket // by recordings
	known  bool         // to the functions of OnWebSocket, now or soon
	fresh  bool         // until they have returned
	on     struct {
		sent, received topic[func(WebSocketMessage)]
		closed         topic[func(*WebSocket)]
		failed         topic[func(string)]
	}
}

// WebSocketMessage is a message of a WebSocket.
type WebSocketMessage struct {
	Data   []byte
	Binary bool // or else it is a text
}

// Text returns the data as a string.
func (m WebSocketMessage) Text() string { return string(m.Data) }

// URL returns the address, which starts with ws or wss.
func (s *WebSocket) URL() string { return s.url }

// Closed reports whether the connection has ended, or has failed. It ends with its document
// too.
func (s *WebSocket) Closed() bool {
	s.page.browser.mu.Lock()
	defer s.page.browser.mu.Unlock()
	return s.closed
}

// OnSent calls fn when the page has sent a message.
func (s *WebSocket) OnSent(fn func(WebSocketMessage)) *Listener {
	return listen(&s.on.sent, fn, s, s.over)
}

// OnReceived calls fn when the server has sent a message.
func (s *WebSocket) OnReceived(fn func(WebSocketMessage)) *Listener {
	return listen(&s.on.received, fn, s, s.over)
}

// OnClose calls fn at the end of the connection.
func (s *WebSocket) OnClose(fn func(*WebSocket)) *Listener {
	return listen(&s.on.closed, fn, s, s.over)
}

// OnError calls fn with the reason when the handshake fails, or when a side breaks the
// protocol. OnClose comes after it.
func (s *WebSocket) OnError(fn func(message string)) *Listener {
	return listen(&s.on.failed, fn, s, s.over)
}

var errSocketClosed = fmt.Errorf("%w: the WebSocket is closed", ErrClosed)

func (s *WebSocket) owner() *Browser { return s.page.browser }

func (s *WebSocket) watch() { s.page.watch() }

func (s *WebSocket) around(ctx context.Context, op, target string, run func(context.Context) error) error {
	return s.page.around(ctx, op, target, run)
}

func (s *WebSocket) failNext(err error) error {
	if err == nil {
		return s.page.fail(nextOp, "", nil, "", s.page.goneOr(errSocketClosed))
	}
	return s.page.failNext(err)
}

// sockets are the WebSockets of a page that are not closed. browserState.mu guards them.
type sockets struct {
	opened topic[func(*WebSocket)]
	open   map[driver.SocketID]*WebSocket

	routed map[routedKey]*routedSocket // those that a script of ours has in its hands
}

// wanted says which events have to come. The functions of a page that is held are still to
// be known.
func (k *sockets) wanted(held, recorded bool) (events, messages bool) {
	messages = recorded
	for _, s := range k.open {
		messages = messages || s.fresh || s.on.sent.heard() || s.on.received.heard()
	}
	return held || recorded || k.opened.heard() || len(k.open) > 0, messages
}

// onSocketEvent runs with browserState.mu held.
func (p *Page) onSocketEvent(e driver.Event) {
	if e, ok := e.(driver.SocketOpened); ok {
		p.onSocketOpened(e)
		return
	}
	if s := p.sockets.open[socketOf(e)]; s != nil {
		for _, h := range s.taken {
			h.hear(e)
		}
	}
	switch e := e.(type) {
	case driver.SocketMessage:
		if s := p.sockets.open[e.ID]; s != nil {
			t := &s.on.received
			if e.Sent {
				t = &s.on.sent
			}
			size := len(e.Data)
			if e.Lost {
				size = tooManyBytes
			}
			tellSocket(s, t, size, WebSocketMessage{e.Data, e.Binary})
		}
	case driver.SocketFailed:
		if s := p.sockets.open[e.ID]; s != nil {
			tellSocket(s, &s.on.failed, len(e.Reason), e.Reason)
		}
	case driver.SocketClosed:
		if s := p.sockets.open[e.ID]; s != nil {
			s.end(e.ID)
			p.watch()
		}
	}
}

func (p *Page) onSocketOpened(e driver.SocketOpened) {
	s := &WebSocket{page: p, url: e.URL, over: make(chan struct{})}
	if !p.hidden && (p.held || p.sockets.opened.heard()) {
		s.known = p.callbacks.add(socketCalls, len(e.URL), func() func() {
			call := callAll(s, &p.sockets.opened)
			return func() {
				defer s.met()
				call()
			}
		})
		s.fresh = s.known
	}
	if p.sockets.open == nil {
		p.sockets.open = map[driver.SocketID]*WebSocket{}
	}
	p.sockets.open[e.ID] = s
	s.record()
	p.watch()
}

// met ends the time in which the socket keeps its events for functions that are to come.
func (s *WebSocket) met() {
	mu := &s.page.browser.mu
	mu.Lock()
	defer mu.Unlock()
	s.fresh = false
	s.page.watch()
}

// tellSocket calls the functions of a socket soon. While it is fresh, they are looked up
// after those of OnWebSocket have returned.
func tellSocket[E any](s *WebSocket, t *topic[func(E)], size int, value E) {
	if s.fresh || t.heard() {
		s.page.callbacks.add(socketCalls, size, s.lookUp(func() func() { return callAll(value, t) }))
	}
}

// lookUp returns find for the queue: it runs at once, or for a fresh socket when its turn
// has come.
func (s *WebSocket) lookUp(find func() func()) func() func() {
	if !s.fresh {
		return find
	}
	return func() func() {
		return func() {
			mu := &s.page.browser.mu
			mu.Lock()
			call := find()
			mu.Unlock()
			call()
		}
	}
}

// end closes the socket. browserState.mu is held.
func (s *WebSocket) end(id driver.SocketID) {
	delete(s.page.sockets.open, id)
	s.closed = true
	for _, h := range s.taken {
		h.end()
	}
	if s.known {
		s.page.callbacks.must(s.lookUp(func() func() { return callAll(s, &s.on.closed) }))
		s.page.callbacks.mustRun(func() { close(s.over) })
	}
}
