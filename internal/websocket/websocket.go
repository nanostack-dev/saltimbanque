// Package websocket carries messages between Connect and Serve, and to a browser with a debugging
// port. It has what they need of RFC 6455: messages of any size, in parts, without extensions.
package websocket

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Codes of Close and of a CloseError.
const (
	Normal   = 1000
	NoStatus = 1005 // the other side has given no code
	Broken   = 1011 // something has failed
)

const (
	opMore  = 0
	opText  = 1
	opBytes = 2
	opClose = 8
	opPing  = 9
	opPong  = 10

	lastPart = 0x80
	masked   = 0x80

	// maxControl is the longest frame that is not part of a message.
	maxControl = 125
	// closeLimit is how long Close waits for the other side.
	closeLimit = 2 * time.Second
)

// CloseError tells how the other side has ended the connection.
type CloseError struct {
	Code   int
	Reason string
}

func (e *CloseError) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("closed with code %d", e.Code)
	}
	return fmt.Sprintf("closed with code %d: %s", e.Code, e.Reason)
}

var errProtocol = errors.New("the other side does not follow the WebSocket protocol")

// StatusError is an answer to Dial that is not a WebSocket.
type StatusError struct {
	Status int
	Text   string // the start of the body
}

func (e *StatusError) Error() string {
	text := strings.TrimSpace(fmt.Sprintf("status %d %s", e.Status, http.StatusText(e.Status)))
	if e.Text != "" {
		text += ": " + e.Text
	}
	return text
}

// Conn is a connection. One goroutine at a time can call Next and read, another one can write, and
// all can call Close.
type Conn struct {
	stream   io.ReadWriteCloser
	in       *bufio.Reader
	isClient bool // a client masks what it sends

	// Of the frame that is read now.
	left   int64
	key    [4]byte
	at     int // in key
	isLast bool
	inside bool // a message is not at its end

	writing   sync.Mutex
	out       *bufio.Writer
	follows   bool // the message has a part already
	closeOnce sync.Once
	ended     chan struct{} // closed when reading has ended
	endOnce   sync.Once
}

func newConn(stream io.ReadWriteCloser, in *bufio.Reader, isClient bool) *Conn {
	return &Conn{stream: stream, in: in, isClient: isClient, out: bufio.NewWriterSize(stream, 32<<10), ended: make(chan struct{})}
}

// Dial opens a connection to a ws or wss address. The client must not speak HTTP/2. It also
// returns the headers of the answer. ctx bounds only the handshake.
func Dial(ctx context.Context, client *http.Client, address string, header http.Header) (*Conn, http.Header, error) {
	scheme, rest, _ := strings.Cut(address, ":")
	switch strings.ToLower(scheme) {
	case "ws":
		address = "http:" + rest
	case "wss":
		address = "https:" + rest
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, nil, err
	}
	for name, values := range header {
		req.Header[http.CanonicalHeaderKey(name)] = values
	}
	if host := req.Header.Get("Host"); host != "" { // Go sends only this one
		req.Host = host
	}
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	key := base64.StdEncoding.EncodeToString(nonce[:])
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-Websocket-Version", "13")
	req.Header.Set("Sec-Websocket-Key", key)
	res, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		defer res.Body.Close()
		text, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return nil, nil, &StatusError{Status: res.StatusCode, Text: strings.TrimSpace(strings.ToValidUTF8(string(text), ""))}
	}
	stream, ok := res.Body.(io.ReadWriteCloser)
	if !ok || !strings.EqualFold(res.Header.Get("Upgrade"), "websocket") || res.Header.Get("Sec-Websocket-Accept") != acceptOf(key) {
		return nil, nil, errors.Join(errProtocol, res.Body.Close())
	}
	return newConn(stream, bufio.NewReaderSize(stream, 32<<10), true), res.Header, nil
}

// acceptOf answers the key of a handshake, see RFC 6455, section 1.3.
func acceptOf(key string) string {
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// Wants reports whether the request asks for a WebSocket.
func Wants(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") &&
		r.Header.Get("Sec-Websocket-Version") == "13" && r.Header.Get("Sec-Websocket-Key") != ""
}

// Accept answers a request for which Wants is true. header goes along with the answer.
func Accept(w http.ResponseWriter, r *http.Request, header http.Header) (*Conn, error) {
	stream, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, err
	}
	_ = stream.SetDeadline(time.Time{}) // that of the server was for the request
	answer := header.Clone()
	if answer == nil {
		answer = http.Header{}
	}
	answer.Set("Upgrade", "websocket")
	answer.Set("Connection", "Upgrade")
	answer.Set("Sec-Websocket-Accept", acceptOf(r.Header.Get("Sec-Websocket-Key")))
	c := newConn(stream, rw.Reader, false)
	_, _ = c.out.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	_ = answer.Write(c.out)
	_, _ = c.out.WriteString("\r\n")
	if err := c.out.Flush(); err != nil {
		return nil, errors.Join(err, stream.Close())
	}
	return c, nil
}

// Next returns the next message, which must be read to its end before the next call. It fails with
// a *CloseError when the other side has closed the connection.
func (c *Conn) Next() (io.Reader, error) {
	if c.inside {
		return nil, errors.New("the message before was not read to its end")
	}
	op, err := c.frame()
	if err == nil && op == opMore {
		err = errProtocol
	}
	if err != nil {
		return nil, c.end(err)
	}
	c.inside = true
	return (*message)(c), nil
}

type message Conn

func (m *message) Read(p []byte) (int, error) {
	c := (*Conn)(m)
	for c.left == 0 {
		if !c.inside {
			return 0, io.EOF
		}
		if c.isLast {
			c.inside = false
			return 0, io.EOF
		}
		op, err := c.frame()
		if err == nil && op != opMore {
			err = errProtocol
		}
		if err != nil {
			return 0, c.end(err)
		}
	}
	n, err := c.in.Read(p[:min(int64(len(p)), c.left)])
	c.unmask(p[:n])
	c.left -= int64(n)
	if err != nil {
		return n, c.end(unexpected(err))
	}
	return n, nil
}

// unexpected tells the end of a connection in the middle of a message from the end of a message.
func unexpected(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// end notes that nothing more can be read.
func (c *Conn) end(err error) error {
	c.endOnce.Do(func() { close(c.ended) })
	return err
}

func (c *Conn) unmask(p []byte) {
	if c.isClient {
		return // a server does not mask
	}
	for i := range p {
		p[i] ^= c.key[(c.at+i)%4]
	}
	c.at = (c.at + len(p)) % 4
}

// frame reads up to the content of the next part of a message, and answers what comes between.
func (c *Conn) frame() (op byte, err error) {
	for {
		var head [8]byte
		if _, err := io.ReadFull(c.in, head[:2]); err != nil {
			return 0, unexpected(err)
		}
		op, c.isLast = head[0]&0xf, head[0]&lastPart != 0
		size := int64(head[1] &^ masked)
		if head[0]&0x70 != 0 || (head[1]&masked != 0) == c.isClient {
			return 0, errProtocol
		}
		switch size {
		case 126:
			_, err = io.ReadFull(c.in, head[:2])
			size = int64(binary.BigEndian.Uint16(head[:2]))
		case 127:
			_, err = io.ReadFull(c.in, head[:8])
			size = int64(binary.BigEndian.Uint64(head[:8]))
		}
		if err == nil && !c.isClient {
			c.at = 0
			_, err = io.ReadFull(c.in, c.key[:])
		}
		if err != nil {
			return 0, unexpected(err)
		}
		if size < 0 {
			return 0, errProtocol
		}
		if op == opMore || op == opText || op == opBytes {
			c.left = size
			return op, nil
		}
		if size > maxControl || !c.isLast {
			return 0, errProtocol
		}
		content := make([]byte, size)
		if _, err := io.ReadFull(c.in, content); err != nil {
			return 0, unexpected(err)
		}
		c.unmask(content)
		switch op {
		case opPing:
			if err := c.send(opPong|lastPart, content); err != nil {
				return 0, err
			}
		case opPong:
		case opClose:
			closed := &CloseError{Code: NoStatus}
			if len(content) >= 2 {
				closed.Code, closed.Reason = int(binary.BigEndian.Uint16(content)), strings.ToValidUTF8(string(content[2:]), "")
			}
			_ = c.end(closed)       // Close waits for it
			c.closeOnce.Do(func() { // or this is the answer to ours
				_ = c.send(opClose|lastPart, content[:min(2, len(content))])
				_ = c.stream.Close()
			})
			return 0, closed
		default:
			return 0, errProtocol
		}
	}
}

// Write sends one message.
func (c *Conn) Write(text []byte) error { return c.WritePart(text, true) }

// WritePart sends a part of a message, which goes on until the last one.
func (c *Conn) WritePart(text []byte, last bool) error {
	c.writing.Lock()
	defer c.writing.Unlock()
	op := byte(opText)
	if c.follows {
		op = opMore
	}
	if c.follows = !last; last {
		op |= lastPart
	}
	return c.sendLocked(op, text)
}

func (c *Conn) send(first byte, content []byte) error {
	c.writing.Lock()
	defer c.writing.Unlock()
	return c.sendLocked(first, content)
}

func (c *Conn) sendLocked(first byte, content []byte) error {
	var second byte
	if c.isClient {
		second = masked
	}
	head := []byte{first}
	switch n := len(content); {
	case n <= maxControl:
		head = append(head, second|byte(n))
	case n <= 0xffff:
		head = binary.BigEndian.AppendUint16(append(head, second|126), uint16(n))
	default:
		head = binary.BigEndian.AppendUint64(append(head, second|127), uint64(n))
	}
	if !c.isClient {
		_, _ = c.out.Write(head)
		_, _ = c.out.Write(content)
		return c.out.Flush()
	}
	var key [4]byte
	_, _ = rand.Read(key[:])
	_, _ = c.out.Write(append(head, key[:]...))
	for i, b := range content {
		if err := c.out.WriteByte(b ^ key[i%4]); err != nil {
			return err
		}
	}
	return c.out.Flush()
}

// Close tells the other side why, waits a moment for its answer, and ends the connection. The
// answer needs somebody who calls Next.
func (c *Conn) Close(code int, reason string) error {
	var err error
	c.closeOnce.Do(func() {
		for len(reason) > maxControl-2 || !utf8.ValidString(reason) {
			reason = reason[:min(len(reason)-1, maxControl-2)]
		}
		told := make(chan struct{})
		go func() { // a Write can hang
			defer close(told)
			_ = c.send(opClose|lastPart, append(binary.BigEndian.AppendUint16(nil, uint16(code)), reason...))
		}()
		limit := time.NewTimer(closeLimit)
		defer limit.Stop()
		select {
		case <-told:
			select {
			case <-c.ended:
			case <-limit.C:
			}
		case <-limit.C:
		}
		err = c.stream.Close()
	})
	return err
}
