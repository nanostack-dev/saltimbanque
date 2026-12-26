// Package cdp speaks the Chrome DevTools Protocol over a pair of pipes.
//
// One goroutine reads, one dispatches and one writes. Events and the callbacks
// of Session.Send run on the dispatcher, in the order the browser sent them, so
// state that only they change needs no other ordering. They must not block.
package cdp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// A page can make a message as long as it likes, and this process would pay for
// it several times over.
const (
	// maxReply holds the largest picture that saltimbanque takes: 25 million pixels of
	// noise with 4 bytes each, as base64.
	maxReply = 140 << 20
	// maxEvent holds several addresses of 2 MiB, the longest that Chromium opens.
	maxEvent = 16 << 20
	// maxRequest holds a request with a body of 8 MiB, which the browser sends only when we
	// ask for it: as a text with up to 6 bytes for each, and in base64.
	maxRequest = 64 << 20
	// maxWaiting is how much may wait for the dispatcher. Then the browser has to
	// wait too.
	maxWaiting = 32 << 20
)

// Record describes one message for a debug log.
type Record struct {
	Direction string // "send", "reply" or "event"
	Session   string
	Method    string
	ID        int64
	Params    json.RawMessage // of a call or an event
	Size      int
	Waited    bool          // somebody waits for the answer of this call
	Took      time.Duration // of a reply
	Err       error         // of a reply
}

// Conn is one connection to a browser.
type Conn struct {
	out   *queue[[]byte]
	inbox *queue[func()]
	trace func(Record)
	root  *Session
	done  chan struct{} // closed when the browser is gone and all calls have failed

	// running is held while functions of the inbox run. After the end of the dispatcher it
	// keeps those that still come apart, so that never two of them run at the same time.
	running sync.Mutex

	waiting atomic.Int64  // bytes of the messages in the inbox
	room    chan struct{} // gets a value when a message has left it

	mu       sync.Mutex
	err      error
	nextID   int64
	pending  map[int64]*Call
	sessions map[string]*Session
}

type message struct {
	ID        int64           `json:"id"`
	SessionID string          `json:"sessionId"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	Result    json.RawMessage `json:"result"`
	Error     *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    string `json:"data"`
	} `json:"error"`

	tooLong bool // only the envelope is known
}

// NewConn starts a connection that reads from r and writes to w. trace may be nil.
// The connection ends when r ends.
func NewConn(r io.Reader, w io.WriteCloser, trace func(Record)) *Conn {
	c := &Conn{
		out:      newQueue[[]byte](),
		inbox:    newQueue[func()](),
		trace:    trace,
		done:     make(chan struct{}),
		room:     make(chan struct{}, 1),
		pending:  map[int64]*Call{},
		sessions: map[string]*Session{},
	}
	c.root = c.Session("")
	go c.read(r)
	go c.write(w)
	go c.dispatch()
	return c
}

// Root returns the session of the browser itself.
func (c *Conn) Root() *Session { return c.root }

// Done is closed when the browser is gone and every call has got its error.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Session returns the session with this id, creating it if needed.
func (c *Conn) Session(id string) *Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sessions[id]
	if s == nil {
		s = &Session{conn: c, id: id, done: make(chan struct{})}
		c.sessions[id] = s
	}
	return s
}

// Post runs fn on the dispatcher after the messages that are already read. When the browser
// is gone it runs soon, and still not beside another one.
func (c *Conn) Post(fn func()) {
	if !c.inbox.put(fn) {
		go func() {
			c.running.Lock()
			defer c.running.Unlock()
			fn()
		}()
	}
}

func (c *Conn) read(r io.Reader) {
	br := bufio.NewReaderSize(r, 1<<16)
	for {
		m, size, err := readMessage(br)
		if err != nil {
			c.fail()
			return
		}
		if m == nil {
			continue
		}
		c.waiting.Add(int64(size))
		c.inbox.put(func() {
			c.handle(m, size)
			c.waiting.Add(int64(-size))
			select {
			case c.room <- struct{}{}:
			default:
			}
		})
		for c.waiting.Load() > maxWaiting {
			<-c.room
		}
	}
}

// readMessage reads up to the next zero byte. It returns nil for something that is
// no message. Of one that is too long it keeps only the envelope, with the numbers of a request.
func readMessage(br *bufio.Reader) (m *message, size int, err error) {
	var raw []byte
	limit := maxEvent
	for {
		part, err := br.ReadSlice(0)
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return nil, 0, err
		}
		if size == 0 {
			switch {
			case bytes.HasPrefix(part, []byte(`{"id":`)):
				limit = maxReply
			case bytes.HasPrefix(part, []byte(`{"method":"Network.requestWillBeSent",`)), bytes.HasPrefix(part, []byte(`{"method":"Fetch.requestPaused",`)):
				limit = maxRequest
			}
		}
		size += len(part)
		if raw = append(raw, part...); size > limit {
			raw = append(raw[:headSize], raw[len(raw)-tailSize:]...)
		}
		if err == nil {
			break
		}
	}
	raw = raw[:len(raw)-1]
	if size > limit {
		return envelope(raw), size, nil
	}
	m = &message{}
	if json.Unmarshal(raw, m) != nil {
		return nil, size, nil //nolint:nilerr // the reader goes on with the next one
	}
	return m, size, nil
}

// Chromium writes the number or the method first and the session last.
const headSize, tailSize = 256, 512

var (
	envelopeHead = regexp.MustCompile(`^\{(?:"id":(\d+)|"method":"([\w.]+)"),(?:"params":(\{"requestId":"[^"]+"),)?`)
	envelopeTail = regexp.MustCompile(`(?:"frameId":"\w+","resourceType":"\w+",("networkId":"[^"]+")(?:,"redirectedRequestId":"[^"]+")?)?\},"sessionId":"(\w+)"\}$`)
)

// envelope reads what is left of a message that was too long.
func envelope(raw []byte) *message {
	head := envelopeHead.FindSubmatch(raw)
	if head == nil {
		return nil
	}
	m := &message{Method: string(head[2]), tooLong: true}
	m.ID, _ = strconv.ParseInt(string(head[1]), 10, 64)
	tail := envelopeTail.FindSubmatch(raw)
	if tail != nil {
		m.SessionID = string(tail[2])
	}
	if head[3] != nil { // a request can wait for our answer
		m.Params = json.RawMessage(string(head[3]) + "}")
		if tail != nil && tail[1] != nil {
			m.Params = json.RawMessage(string(head[3]) + "," + string(tail[1]) + "}")
		}
	}
	return m
}

func (c *Conn) write(w io.WriteCloser) {
	defer w.Close()
	for {
		batch, ok := c.out.take()
		if !ok {
			return
		}
		for _, msg := range batch {
			if _, err := w.Write(msg); err != nil {
				c.out.close()
				return // the reader sees the end of the browser and fails the calls
			}
		}
	}
}

func (c *Conn) dispatch() {
	for {
		batch, ok := c.inbox.take()
		if !ok {
			close(c.done)
			return
		}
		c.running.Lock()
		for _, fn := range batch {
			fn()
		}
		c.running.Unlock()
	}
}

func (c *Conn) handle(m *message, size int) {
	if m.ID != 0 {
		c.handleReply(m, size)
		return
	}
	c.mu.Lock()
	s := c.sessions[m.SessionID]
	c.mu.Unlock()
	if s == nil || m.Method == "" {
		return
	}
	if c.trace != nil {
		c.trace(Record{Direction: "event", Session: m.SessionID, Method: m.Method, Params: m.Params, Size: size})
	}
	if h := s.handler(); h != nil {
		h(m.Method, m.Params)
	}
}

func (c *Conn) handleReply(m *message, size int) {
	call := c.forget(m.ID)
	if call == nil {
		return // cancelled by its caller
	}
	var err error
	if m.tooLong {
		err = ErrTooLong
	}
	if m.Error != nil {
		err = &Error{Method: call.method, Code: m.Error.Code, Message: m.Error.Message, Data: m.Error.Data}
		if m.Error.Code == codeSessionNotFound {
			err = ErrSessionClosed
		}
	}
	if c.trace != nil {
		c.trace(Record{Direction: "reply", Session: m.SessionID, Method: call.method, ID: m.ID, Size: size, Took: time.Since(call.started), Err: err})
	}
	call.finish(m.Result, err)
}

func (c *Conn) forget(id int64) *Call {
	c.mu.Lock()
	defer c.mu.Unlock()
	call := c.pending[id]
	delete(c.pending, id)
	return call
}

// fail ends the connection: every session closes in dispatch order, after the
// last message of the browser.
func (c *Conn) fail() {
	c.mu.Lock()
	c.err = ErrDisconnected
	sessions := make([]*Session, 0, len(c.sessions))
	for _, s := range c.sessions {
		sessions = append(sessions, s)
	}
	c.mu.Unlock()
	c.out.close()
	c.inbox.put(func() {
		for _, s := range sessions {
			s.Close(ErrDisconnected)
		}
		// Callbacks of the closed sessions are queued now, so they still run.
		c.inbox.put(c.inbox.close)
	})
}
