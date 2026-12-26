package saltimbanque

import (
	"encoding/base64"
	"net/http"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/har"
)

// harSocket is a WebSocket in a recording. browserState.mu guards it, except for messages,
// which belong to the queue of the recording.
type harSocket struct {
	of       *harRecording
	page     *Page
	entry    *har.Entry
	start    time.Time
	messages *har.Messages
	first    time.Time // message
	over     bool
}

// record begins the entries of the socket. browserState.mu is held.
func (s *WebSocket) record() {
	for _, r := range s.page.context.hars {
		if r.ending || s.page.hidden || !r.foreign && !r.wants(s.url) {
			continue
		}
		start := time.Now()
		s.taken = append(s.taken, &harSocket{of: r, page: s.page, start: start, messages: r.file.Messages(), entry: newEntry(http.MethodGet, s.url, "websocket", start)})
	}
}

// socketOf returns the socket that an event is about.
func socketOf(e driver.Event) driver.SocketID {
	switch e := e.(type) {
	case driver.SocketAsked:
		return e.ID
	case driver.SocketAnswered:
		return e.ID
	case driver.SocketMessage:
		return e.ID
	case driver.SocketFailed:
		return e.ID
	case driver.SocketClosed:
		return e.ID
	}
	return ""
}

func (h *harSocket) hear(e driver.Event) {
	if h.over {
		return
	}
	switch e := e.(type) {
	case driver.SocketAsked:
		sent, q := newHeader(e.Headers), &h.entry.Request
		h.start, h.entry.Started = e.Start, har.Time(e.Start)
		q.Headers, q.Cookies = har.Headers(sent), har.Sent(sent)
		q.HeadersSize = requestHeaderSize(q.Method, q.URL, sent)
	case driver.SocketAnswered:
		came, a := newHeader(e.Headers), &h.entry.Response
		a.Status, a.StatusText = e.Status, e.StatusText
		a.Headers, a.Cookies = har.Headers(came), har.Set(came, time.Now())
		a.HeadersSize = responseHeaderSize(e.StatusText, came)
		a.TransferSize = a.HeadersSize
	case driver.SocketMessage:
		h.message(e)
	case driver.SocketFailed:
		h.entry.Response.Failure = e.Reason
	}
}

func (h *harSocket) message(e driver.SocketMessage) {
	m := har.Message{Type: "receive", Opcode: har.TextMessage}
	switch {
	case e.Lost:
		m.Time, m.Comment = -1, "the message was too long to keep"
	default:
		if h.first.IsZero() {
			h.first = e.At
		}
		m.Time = float64(e.At.UnixMicro()) / 1000
		h.entry.Time = har.Millis(e.At.Sub(h.first))
	}
	if e.Binary {
		m.Opcode = har.BinaryMessage
	}
	if e.Sent {
		m.Type = "send"
	} else {
		h.entry.Response.TransferSize = max(0, h.entry.Response.TransferSize) + frameSize(len(e.Data))
	}
	h.of.queue.mustRun(func() {
		if m.Data = string(e.Data); e.Binary {
			m.Data = base64.StdEncoding.EncodeToString(e.Data)
		}
		h.messages.Add(m)
	})
}

// frameSize is that of a message on the network, as Playwright counts it.
func frameSize(length int) int64 {
	switch {
	case length > 0xffff:
		return int64(length) + 14
	case length > 125:
		return int64(length) + 8
	}
	return int64(length) + 6
}

// end writes the entry. browserState.mu is held.
func (h *harSocket) end() {
	if h.over {
		return
	}
	h.over = true
	h.of.queue.mustRun(func() {
		if h.of.foreign && !h.of.wants(h.entry.Request.URL) {
			return
		}
		h.locate()
		h.of.file.AddSocket(h.entry, h.start, h.messages)
	})
}

// locate says where the socket was opened. It runs in the queue.
func (h *harSocket) locate() {
	if t := h.of.trace; t != nil {
		h.entry.PageRef, h.entry.MonotonicTime = t.page(h.page), t.file.At(h.start)
		return
	}
	h.entry.PageRef = h.of.page(h.page, h.start).ID
}

// openSockets returns the entries of those that are open, with their messages until now.
func (r *harRecording) openSockets() (list []*har.Entry) {
	mu := &r.context.browser.mu
	mu.Lock()
	r.eachSocket(func(h *harSocket) {
		if h.over {
			return
		}
		e := *h.entry // the events change it
		r.queue.mustRun(func() {
			h.locate()
			e.PageRef, e.MonotonicTime = h.entry.PageRef, h.entry.MonotonicTime
			list = append(list, h.messages.SoFar(e))
		})
	})
	mu.Unlock()
	r.queue.flush()
	return list
}

// endSockets writes those that are still open. browserState.mu is held.
func (r *harRecording) endSockets() { r.eachSocket((*harSocket).end) }

func (r *harRecording) eachSocket(do func(*harSocket)) {
	for _, p := range r.context.pages {
		for _, s := range p.sockets.open {
			for _, h := range s.taken {
				if h.of == r {
					do(h)
				}
			}
		}
	}
}
