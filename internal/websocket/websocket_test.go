package websocket

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var client = &http.Client{Transport: &http.Transport{}}

// pair returns both ends of a connection.
func pair(t *testing.T) (mine, theirs *Conn) {
	t.Helper()
	accepted := make(chan *Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !Wants(r) || r.Header.Get("X-Test") != "yes" {
			http.Error(w, "no", http.StatusTeapot)
			return
		}
		c, err := Accept(w, r, http.Header{"X-Answer": {"hello"}})
		if err != nil {
			t.Error(err)
		}
		accepted <- c
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	mine, header, err := Dial(ctx, client, "ws"+strings.TrimPrefix(server.URL, "http"), http.Header{"x-test": {"yes"}})
	cancel() // it was only for the handshake
	if err != nil {
		t.Fatal(err)
	}
	if header.Get("X-Answer") != "hello" {
		t.Error(header)
	}
	theirs = <-accepted
	t.Cleanup(func() { _, _ = mine.stream.Close(), theirs.stream.Close() })
	return mine, theirs
}

func read(t *testing.T, c *Conn) string {
	t.Helper()
	m, err := c.Next()
	if err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestMessages(t *testing.T) {
	mine, theirs := pair(t)
	for _, ends := range [][2]*Conn{{mine, theirs}, {theirs, mine}} {
		for _, size := range []int{0, 1, 125, 126, 65535, 65536, 5 << 20} {
			text := strings.Repeat("abcdefg", size/7+1)[:size]
			go func() {
				if err := ends[0].Write([]byte(text)); err != nil {
					t.Error(err)
				}
			}()
			if got := read(t, ends[1]); got != text {
				t.Errorf("%d characters came as %d", size, len(got))
			}
		}
		go func() {
			err := errors.Join(ends[0].WritePart([]byte("one "), false), ends[0].send(opPing|lastPart, []byte("x")), ends[0].WritePart([]byte("two "), false), ends[0].WritePart(nil, true), ends[0].Write([]byte("next")))
			if err != nil {
				t.Error(err)
			}
		}()
		if got := read(t, ends[1]) + "|" + read(t, ends[1]); got != "one two |next" {
			t.Errorf("%q", got)
		}
	}
}

func TestClose(t *testing.T) {
	mine, theirs := pair(t)
	told := make(chan error, 1)
	go func() { _, err := theirs.Next(); told <- err }()
	go func() { _, _ = mine.Next() }()
	began := time.Now()
	if err := mine.Close(Broken, strings.Repeat("é", 100)); err != nil {
		t.Error(err)
	}
	err, ok := errors.AsType[*CloseError](<-told)
	if !ok || err.Code != Broken || err.Reason != strings.Repeat("é", 61) {
		t.Errorf("%+v", err)
	}
	if took := time.Since(began); took > closeLimit/2 {
		t.Errorf("%v", took)
	}
	if theirs.Write(nil) == nil || mine.Close(Normal, "") != nil {
		t.Error("after the end")
	}
	if err.Error() == (&CloseError{Code: 1}).Error() {
		t.Error("the reason is missing")
	}
}

// Nobody reads on the other side, so that a Write hangs.
func TestCloseBesideAWriteThatHangs(t *testing.T) {
	mine, _ := pair(t)
	failed := make(chan error, 1)
	go func() { failed <- mine.Write(make([]byte, 64<<20)) }()
	time.Sleep(100 * time.Millisecond)
	_ = mine.Close(Normal, "")
	select {
	case err := <-failed:
		if err == nil {
			t.Error("it was written")
		}
	case <-time.After(5 * time.Second):
		t.Error("Write still hangs")
	}
}

func TestConnectionThatBreaks(t *testing.T) {
	mine, theirs := pair(t)
	go func() {
		_ = theirs.WritePart([]byte("half"), false)
		_ = theirs.stream.Close()
	}()
	m, err := mine.Next()
	if err != nil {
		t.Fatal(err)
	}
	if text, err := io.ReadAll(m); string(text) != "half" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("%q, %v", text, err)
	}
}

func TestWrongFrames(t *testing.T) {
	for name, frame := range map[string][]byte{
		"not masked":         {0x81, 0x01, 'a'},
		"an extension":       {0xc1, 0x81, 0, 0, 0, 0, 'a'},
		"an unknown kind":    {0x83, 0x81, 0, 0, 0, 0, 'a'},
		"a start in between": {0x80, 0x81, 0, 0, 0, 0, 'a'},
		"a long ping":        {0x89, 0xfe, 0, 126, 0, 0, 0, 0},
		"a ping in parts":    {0x09, 0x80, 0, 0, 0, 0},
		"a size below zero":  {0x81, 0xff, 0xff, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	} {
		a, b := net.Pipe()
		go func() { _, _ = a.Write(frame) }()
		if _, err := newConn(b, bufio.NewReader(b), false).Next(); !errors.Is(err, errProtocol) {
			t.Errorf("%s: %v", name, err)
		}
		_, _ = a.Close(), b.Close()
	}
}

func TestDialFailures(t *testing.T) {
	answers := map[string]http.HandlerFunc{
		"/gone": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "all are in use", http.StatusServiceUnavailable)
		},
		"/lies": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Upgrade", "websocket")
			w.Header().Set("Connection", "Upgrade")
			w.Header().Set("Sec-WebSocket-Accept", "nothing")
			w.WriteHeader(http.StatusSwitchingProtocols)
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answers[r.URL.Path](w, r) }))
	defer server.Close()
	address := strings.Replace(server.URL, "http", "ws", 1)
	_, _, err := Dial(t.Context(), client, address+"/gone", nil)
	if e, ok := errors.AsType[*StatusError](err); !ok || e.Status != http.StatusServiceUnavailable || !strings.Contains(e.Error(), "all are in use") {
		t.Error(err)
	}
	if _, _, err := Dial(t.Context(), client, address+"/lies", nil); !errors.Is(err, errProtocol) {
		t.Error(err)
	}
	if _, _, err := Dial(t.Context(), client, "ws://[", nil); err == nil {
		t.Error("no address")
	}
	if acceptOf("dGhlIHNhbXBsZSBub25jZQ==") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Error("the example of the RFC")
	}
}
