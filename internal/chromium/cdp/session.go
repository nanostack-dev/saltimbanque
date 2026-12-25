package cdp

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// Handler receives the events of a session on the dispatcher. It must not block.
// params is nil when the event was too long to keep.
type Handler func(method string, params json.RawMessage)

// Encoded are parameters that are JSON already.
type Encoded []byte

// Session is one target of the browser: a page, an out-of-process iframe, a
// worker, or the browser itself.
type Session struct {
	conn *Conn
	id   string
	done chan struct{}

	// Guarded by conn.mu.
	onEvent Handler
	err     error
}

// Call is a command that waits for its answer.
type Call struct {
	method  string
	session *Session
	id      int64
	started time.Time
	reply   chan Reply                   // for Start
	then    func(json.RawMessage, error) // for Send
}

// Reply is the answer to a Call.
type Reply struct {
	Result json.RawMessage
	Err    error
}

// ID returns the protocol id of the session, empty for the browser.
func (s *Session) ID() string { return s.id }

// Done is closed when the session has ended or its page has crashed.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err says why the session has ended.
func (s *Session) Err() error {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	return s.err
}

// Handle sets the receiver of events.
func (s *Session) Handle(h Handler) {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	s.onEvent = h
}

func (s *Session) handler() Handler {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	return s.onEvent
}

// Start sends a command. The answer arrives on the channel of Reply.
func (s *Session) Start(method string, params any) *Call {
	call := &Call{method: method, session: s, reply: make(chan Reply, 1)}
	s.submit(call, params)
	return call
}

// Send sends a command and runs then, which may be nil, on the dispatcher, in
// order with the events around the answer. It never blocks.
func (s *Session) Send(method string, params any, then func(json.RawMessage, error)) {
	if then == nil {
		then = func(json.RawMessage, error) {}
	}
	s.submit(&Call{method: method, session: s, then: then}, params)
}

// Call sends a command, waits for its answer and decodes it into result, which
// may be nil.
func (s *Session) Call(ctx context.Context, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	call := s.Start(method, params)
	select {
	case r := <-call.Reply():
		return r.Decode(result)
	case <-ctx.Done():
		call.Cancel()
		return ctx.Err()
	}
}

// Decode returns the error of the answer, or decodes it into result.
func (r Reply) Decode(result any) error {
	if r.Err != nil || result == nil || len(r.Result) == 0 {
		return r.Err
	}
	return json.Unmarshal(r.Result, result)
}

// Reply delivers one answer.
func (c *Call) Reply() <-chan Reply { return c.reply }

// Cancel forgets the call; a late answer is dropped.
func (c *Call) Cancel() { c.session.conn.forget(c.id) }

func (c *Call) finish(result json.RawMessage, err error) {
	if c.then != nil {
		c.then(result, err)
		return
	}
	c.reply <- Reply{result, err}
}

func (s *Session) submit(call *Call, params any) {
	encoded, ok := params.(Encoded)
	raw, err := []byte(encoded), error(nil)
	if !ok {
		raw, err = json.Marshal(params)
	}
	if err != nil {
		s.conn.Post(func() { call.finish(nil, fmt.Errorf("%s: %w", call.method, err)) })
		return
	}
	if params == nil {
		raw = []byte("{}")
	}
	c := s.conn
	call.started = time.Now()

	c.mu.Lock()
	err = s.err
	if err == nil {
		err = c.err
	}
	if err != nil {
		c.mu.Unlock()
		c.Post(func() { call.finish(nil, err) })
		return
	}
	c.nextID++
	call.id = c.nextID
	c.pending[call.id] = call
	// Queued under the lock so that ids go out in order.
	c.out.put(encode(call.id, s.id, call.method, raw))
	c.mu.Unlock()

	if c.trace != nil {
		c.trace(Record{Direction: "send", Session: s.id, Method: call.method, ID: call.id, Params: raw, Size: len(raw), Waited: call.reply != nil})
	}
}

func encode(id int64, session, method string, params []byte) []byte {
	b := make([]byte, 0, len(params)+len(session)+len(method)+64)
	b = fmt.Appendf(b, `{"id":%d,"method":%q,"params":`, id, method)
	b = append(b, params...)
	if session != "" {
		b = fmt.Appendf(b, `,"sessionId":%q`, session)
	}
	return append(b, '}', 0)
}

// Close ends the session: calls that wait fail with err, and so does every later
// one. It never blocks. Use ErrCrashed for a page whose renderer died.
func (s *Session) Close(err error) {
	c := s.conn
	c.mu.Lock()
	if s.err == nil {
		s.err = err
		close(s.done)
	}
	if err != ErrCrashed { //nolint:errorlint // a sentinel passed by the caller, never wrapped
		delete(c.sessions, s.id)
	}
	var failed []*Call
	for id, call := range c.pending {
		if call.session == s {
			failed = append(failed, call)
			delete(c.pending, id)
		}
	}
	err = s.err
	c.mu.Unlock()
	slices.SortFunc(failed, func(a, b *Call) int { return cmp.Compare(a.id, b.id) })
	for _, call := range failed {
		c.Post(func() { call.finish(nil, err) })
	}
}
