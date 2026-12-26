package testserver

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
)

var discardLog = log.New(io.Discard, "", 0)

var contentTypes = map[string]string{
	".html":  "text/html; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".json":  "application/json; charset=utf-8",
	".txt":   "text/plain; charset=utf-8",
	".png":   "image/png",
	".woff2": "font/woff2",
}

func (s *Server) handle(w http.ResponseWriter, req *http.Request) {
	if s.throughProxy(w, req) {
		return
	}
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
		s.webSocket(w, req)
	case req.URL.Path == "/ws/closed":
		s.mu.Lock()
		defer s.mu.Unlock()
		_, _ = io.WriteString(w, s.lastClose)
	case req.URL.Path == "/sse":
		s.eventStream(w, req)
	case strings.HasPrefix(req.URL.Path, "/echo"):
		echo(w, req)
	default:
		serveAsset(w, req.URL.Path)
	}
}

// echo answers with the request as it came in: {"method", "url", "headers", "body"}. The names
// of the headers are in small letters. Pages of other sites may read it.
func echo(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return // the client has gone
	}
	headers := map[string]string{"host": req.Host}
	for name, values := range req.Header {
		headers[strings.ToLower(name)] = strings.Join(values, ", ")
	}
	if origin := req.Header.Get("Origin"); origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Credentials", "true")
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"method": req.Method, "url": req.RequestURI, "headers": headers, "body": string(body)})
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
	breaks := r.asked.Add(1) <= int64(r.Breaks)
	if r.Destroy || breaks && !r.Cut {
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
		w.Header()[http.CanonicalHeaderKey(k)] = strings.Split(v, "\n")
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
	body := r.Body
	if r.Encoding != "" {
		w.Header().Set("Content-Encoding", strings.TrimPrefix(r.Encoding, "raw-"))
		body = compressed(body, r.Encoding, r.Damaged)
	}
	if breaks {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		body = body[:len(body)/2]
	}
	w.WriteHeader(status)
	if body != "" {
		_, _ = io.WriteString(w, body)
	}
	if breaks {
		_ = http.NewResponseController(w).Flush()
		panic(http.ErrAbortHandler)
	}
	if r.Endless {
		_ = http.NewResponseController(w).Flush()
		s.wait(req.Context(), nil, nil)
		panic(http.ErrAbortHandler) // never end the body cleanly
	}
}

func compressed(text, encoding string, damaged bool) string {
	var b bytes.Buffer
	var to io.WriteCloser
	switch strings.ToLower(encoding) {
	case "gzip", "x-gzip":
		to = gzip.NewWriter(&b)
	case "deflate":
		to = zlib.NewWriter(&b)
	default:
		to, _ = flate.NewWriter(&b, flate.DefaultCompression) // the level is a known one
	}
	_, _ = io.WriteString(to, text)
	_ = to.Close()
	data := b.Bytes()
	if damaged {
		for i := range data {
			data[i] ^= 0x55
		}
	}
	return string(data)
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
