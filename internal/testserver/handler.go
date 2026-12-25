package testserver

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net/http"
	"path"
	"strings"
	"time"
)

var discardLog = log.New(io.Discard, "", 0)

var contentTypes = map[string]string{
	".html":  "text/html; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".txt":   "text/plain; charset=utf-8",
	".png":   "image/png",
	".woff2": "font/woff2",
}

func (s *Server) handle(w http.ResponseWriter, req *http.Request) {
	route := s.record(req)
	// Chromium asks for it on its own; a 404 would show up in the console.
	if route == nil && req.URL.Path == "/favicon.ico" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	switch {
	case route != nil:
		s.answer(w, req, route)
	case req.URL.Path == "/ws":
		s.echoWebSocket(w, req)
	case req.URL.Path == "/sse":
		s.eventStream(w, req)
	default:
		serveAsset(w, req.URL.Path)
	}
}

func serveAsset(w http.ResponseWriter, pathname string) {
	data, err := Asset(pathname)
	if err != nil {
		http.Error(w, "File not found: "+pathname, http.StatusNotFound)
		return
	}
	setDefault(w.Header(), "Content-Type", contentTypes[path.Ext(pathname)])
	if strings.HasPrefix(pathname, "/cached/") {
		setDefault(w.Header(), "Cache-Control", "public, max-age=31536000, no-cache")
	} else {
		setDefault(w.Header(), "Cache-Control", "no-cache, no-store")
	}
	_, _ = w.Write(data)
}

func setDefault(h http.Header, key, value string) {
	if h.Get(key) == "" && value != "" {
		h.Set(key, value)
	}
}

func (s *Server) answer(w http.ResponseWriter, req *http.Request, r *override) {
	if r.Destroy {
		destroy(w)
		return
	}
	if r.Stall && !s.wait(req.Context(), r.release, nil) {
		return
	}
	if r.Delay > 0 {
		timer := time.NewTimer(r.Delay)
		defer timer.Stop()
		if !s.wait(req.Context(), nil, timer.C) {
			return
		}
	}
	if r.Auth != "" {
		user, password, ok := req.BasicAuth()
		if !ok || user+":"+password != r.Auth {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			http.Error(w, "HTTP Error 401 Unauthorized", http.StatusUnauthorized)
			return
		}
	}
	for k, v := range r.Header {
		w.Header().Set(k, v)
	}
	status := r.Status
	if r.Redirect != "" {
		w.Header().Set("Location", r.Redirect)
		if status == 0 {
			status = http.StatusFound
		}
	}
	if r.Asset != "" {
		serveAsset(w, "/"+strings.TrimPrefix(r.Asset, "/"))
		return
	}
	setDefault(w.Header(), "Content-Type", contentTypes[".html"])
	setDefault(w.Header(), "Cache-Control", "no-cache, no-store")
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if r.Body != "" {
		_, _ = io.WriteString(w, r.Body)
	}
	if r.Endless {
		_ = http.NewResponseController(w).Flush()
		s.wait(req.Context(), nil, nil)
		panic(http.ErrAbortHandler) // never end the body cleanly
	}
}

// wait blocks until one of the channels is ready, or returns false when the
// client or the server went away. A nil channel is never ready.
func (s *Server) wait(ctx context.Context, released <-chan struct{}, tick <-chan time.Time) bool {
	select {
	case <-released:
		return true
	case <-tick:
		return true
	case <-s.closed:
	case <-ctx.Done():
	}
	return false
}

func destroy(w http.ResponseWriter) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

func (s *Server) eventStream(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = io.WriteString(w, "data: hello\n\n")
	_ = http.NewResponseController(w).Flush()
	s.wait(req.Context(), nil, nil)
}

// webSocketGUID is the constant of RFC 6455, section 1.3.
const webSocketGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// echoWebSocket greets with "incoming" and returns every frame of up to 125
// bytes, which is all the tests send.
func (s *Server) echoWebSocket(w http.ResponseWriter, req *http.Request) {
	key := req.Header.Get("Sec-WebSocket-Key")
	if !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") || key == "" {
		http.Error(w, "expected a WebSocket handshake", http.StatusBadRequest)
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
		"Sec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n")
	if err := writeFrame(rw, opText, []byte("incoming")); err != nil || rw.Flush() != nil {
		return
	}
	for {
		op, payload, err := readFrame(rw)
		if err != nil {
			return
		}
		if writeFrame(rw, op, payload) != nil || rw.Flush() != nil || op == opClose {
			return
		}
	}
}

const (
	opText  = 1
	opClose = 8
)

var errFrameTooLong = errors.New("frame is longer than 125 bytes")

func readFrame(r io.Reader) (op byte, payload []byte, err error) {
	var head [6]byte // two header bytes and the mask that every client frame has
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	size := int(head[1] & 0x7f)
	if size > 125 {
		return 0, nil, errFrameTooLong
	}
	payload = make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	for i := range payload {
		payload[i] ^= head[2+i%4]
	}
	return head[0] & 0x0f, payload, nil
}

func writeFrame(w io.Writer, op byte, payload []byte) error {
	if len(payload) > 125 {
		return errFrameTooLong
	}
	_, err := w.Write(append([]byte{0x80 | op, byte(len(payload))}, payload...))
	return err
}
