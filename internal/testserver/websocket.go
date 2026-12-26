package testserver

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// webSocketGUID is the constant of RFC 6455, section 1.3.
const webSocketGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

const (
	opMore   = 0 // the frame continues the one before
	opText   = 1
	opBinary = 2
	opClose  = 8
	opPing   = 9
)

// longestMessage is what the tests send.
const longestMessage = 32 << 20

// webSocket greets with "incoming", unless the address has the word quiet, and returns every
// message. With wait=NAME the handshake waits for a request to /ws/go/NAME. Some texts are orders:
//
//	close CODE REASON   the server closes the connection
//	binary TEXT         comes back as bytes
//	long N              N characters come back
//	header NAME         a header of the handshake comes back
//	garbage             the server breaks the protocol
//	hang up             the connection ends without a word
//
// How the last connection was closed stands in /ws/closed.
func (s *Server) webSocket(w http.ResponseWriter, req *http.Request) {
	key := req.Header.Get("Sec-WebSocket-Key")
	if !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") || key == "" {
		http.Error(w, "expected a WebSocket handshake", http.StatusBadRequest)
		return
	}
	options := req.URL.Query()
	if name := options.Get("wait"); name != "" && s.WaitRequest(req.Context(), "/ws/go/"+name) != nil {
		return
	}
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	// Server.Close does not know hijacked connections.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-s.closed:
			_ = conn.Close()
		case <-done:
		}
	}()
	sum := sha1.Sum([]byte(key + webSocketGUID))
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(sum[:]) + "\r\n")
	if first, _, _ := strings.Cut(req.Header.Get("Sec-WebSocket-Protocol"), ","); first != "" {
		_, _ = rw.WriteString("Sec-WebSocket-Protocol: " + first + "\r\n")
	}
	_, _ = rw.WriteString("\r\n")
	if !options.Has("quiet") {
		writeFrame(rw, opText, []byte("incoming"))
	}
	if rw.Flush() != nil {
		return
	}
	for {
		op, payload, err := readMessage(rw)
		if err != nil {
			return
		}
		if op == opClose {
			s.closedBy(conn, rw, payload)
			return
		}
		if op == opText {
			var over bool
			if op, payload, over = obey(rw, req, payload); over {
				_ = rw.Flush()
				return
			}
		}
		writeFrame(rw, op, payload)
		if rw.Flush() != nil {
			return
		}
	}
}

// obey returns the answer to a text, and whether the connection is over.
func obey(rw *bufio.ReadWriter, req *http.Request, text []byte) (op byte, answer []byte, over bool) {
	order, rest, _ := strings.Cut(string(text), " ")
	switch {
	case order == "close":
		code, reason, _ := strings.Cut(rest, " ")
		if n, err := strconv.ParseUint(code, 10, 16); err == nil {
			writeFrame(rw, opClose, append(binary.BigEndian.AppendUint16(nil, uint16(n)), reason...))
			_ = rw.Flush()
			_, _, _ = readMessage(rw) // the page answers, and so the end is a clean one
			return 0, nil, true
		}
	case order == "binary":
		return opBinary, []byte(rest), false
	case order == "header":
		return opText, []byte(req.Header.Get(rest)), false
	case order == "long":
		if n, err := strconv.Atoi(rest); err == nil && n <= longestMessage {
			return opText, []byte(strings.Repeat("x", n)), false
		}
	case string(text) == "garbage":
		_, _ = rw.WriteString("garbage")
		_ = rw.Flush()
		_, _, _ = readMessage(rw)
		return 0, nil, true
	case string(text) == "hang up":
		return 0, nil, true
	}
	return opText, text, false
}

func (s *Server) closedBy(conn net.Conn, rw *bufio.ReadWriter, payload []byte) {
	text := "no code"
	if len(payload) >= 2 {
		text = strings.TrimSpace(strconv.Itoa(int(binary.BigEndian.Uint16(payload))) + " " + string(payload[2:]))
	}
	s.mu.Lock()
	s.lastClose = text
	s.mu.Unlock()
	writeFrame(rw, opClose, payload)
	_ = rw.Flush()
	_ = conn.Close()
}

var errMessageTooLong = errors.New("the message is too long for the test server")

// readMessage joins the frames of a message, and skips pings.
func readMessage(r io.Reader) (op byte, message []byte, err error) {
	for {
		kind, last, payload, err := readFrame(r)
		switch {
		case err != nil:
			return 0, nil, err
		case kind >= opPing:
			continue
		case kind == opClose:
			return kind, payload, nil
		case kind != opMore:
			op = kind
		}
		if message = append(message, payload...); len(message) > longestMessage {
			return 0, nil, errMessageTooLong
		}
		if last {
			return op, message, nil
		}
	}
}

func readFrame(r io.Reader) (op byte, last bool, payload []byte, err error) {
	var head [2]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, false, nil, err
	}
	size := uint64(head[1] & 0x7f)
	if size >= 126 {
		long := make([]byte, 8)
		if size == 126 {
			long = long[:2]
		}
		if _, err := io.ReadFull(r, long); err != nil {
			return 0, false, nil, err
		}
		size = binary.BigEndian.Uint64(append(make([]byte, 8-len(long)), long...))
	}
	if size > longestMessage {
		return 0, false, nil, errMessageTooLong
	}
	var mask [4]byte // that every frame of a client has
	if _, err := io.ReadFull(r, mask[:]); err != nil {
		return 0, false, nil, err
	}
	payload = make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, false, nil, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return head[0] & 0x0f, head[0]&0x80 != 0, payload, nil
}

// writeFrame leaves an error to the next Flush.
func writeFrame(w *bufio.ReadWriter, op byte, payload []byte) {
	head := []byte{0x80 | op}
	switch n := len(payload); {
	case n < 126:
		head = append(head, byte(n))
	case n < 1<<16:
		head = binary.BigEndian.AppendUint16(append(head, 126), uint16(n))
	default:
		head = binary.BigEndian.AppendUint64(append(head, 127), uint64(n))
	}
	_, _ = w.Write(append(head, payload...))
}
