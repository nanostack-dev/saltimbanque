package chromium

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// socket is a WebSocket that somebody has heard of.
type socket struct {
	from  *source
	id    driver.SocketID
	ahead float64 // seconds from the timestamps of the browser to the time of day
}

func (s *socket) at(timestamp float64) time.Time {
	seconds, part := math.Modf(timestamp + s.ahead)
	return time.Unix(int64(seconds), int64(part*float64(time.Second)))
}

const opBinary = 2 // of a frame of a WebSocket

// onSocketEvent handles an event about a WebSocket.
func (n *network) onSocketEvent(from *source, watch *driver.Watch, method string, raw json.RawMessage) {
	id := requestID(raw)
	s := n.sockets[id]
	if method == "Network.webSocketCreated" {
		if watch.Sockets && s == nil {
			if n.sockets == nil {
				n.sockets = map[string]*socket{}
			}
			s = &socket{from: from, id: driver.SocketID(n.prefix + id)}
			n.sockets[id] = s
			n.tell(driver.SocketOpened{ID: s.id, URL: decode[struct {
				URL string `json:"url"`
			}](raw).URL})
		}
		return
	}
	if s == nil {
		return
	}
	switch method {
	case "Network.webSocketWillSendHandshakeRequest":
		e := decode[struct {
			Timestamp float64 `json:"timestamp"`
			WallTime  float64 `json:"wallTime"`
			Request   struct {
				Headers map[string]string `json:"headers"`
			} `json:"request"`
		}](raw)
		s.ahead = e.WallTime - e.Timestamp
		n.tell(driver.SocketAsked{ID: s.id, Headers: e.Request.Headers, Start: s.at(e.Timestamp)})
	case "Network.webSocketHandshakeResponseReceived":
		r := decode[struct {
			Response struct {
				Status     int               `json:"status"`
				StatusText string            `json:"statusText"`
				Headers    map[string]string `json:"headers"`
			} `json:"response"`
		}](raw).Response
		n.tell(driver.SocketAnswered{ID: s.id, Status: r.Status, StatusText: r.StatusText, Headers: r.Headers})
	case "Network.webSocketFrameSent", "Network.webSocketFrameReceived":
		if watch.SocketMessages {
			n.tell(s.message(method == "Network.webSocketFrameSent", raw))
		}
	case "Network.webSocketFrameError":
		n.tell(driver.SocketFailed{ID: s.id, Reason: decode[struct {
			Message string `json:"errorMessage"`
		}](raw).Message})
	case "Network.webSocketClosed":
		delete(n.sockets, id)
		n.tell(driver.SocketClosed{ID: s.id})
	}
}

func (s *socket) message(sent bool, raw json.RawMessage) driver.SocketMessage {
	e := decode[struct {
		Timestamp float64 `json:"timestamp"`
		Response  *struct {
			Opcode int    `json:"opcode"`
			Data   string `json:"payloadData"`
		} `json:"response"`
	}](raw)
	m := driver.SocketMessage{ID: s.id, Sent: sent}
	if e.Response == nil { // the event was too long
		m.Lost = true
		return m
	}
	m.At, m.Binary, m.Data = s.at(e.Timestamp), e.Response.Opcode == opBinary, []byte(e.Response.Data)
	if m.Binary {
		data, err := base64.StdEncoding.DecodeString(e.Response.Data)
		m.Data, m.Lost = data, err != nil
	}
	return m
}

// closeSockets ends those of processes and workers that say nothing any more.
func (n *network) closeSockets(gone func(from *source) bool) {
	for id, s := range n.sockets {
		if gone(s.from) {
			delete(n.sockets, id)
			n.tell(driver.SocketClosed{ID: s.id})
		}
	}
}
