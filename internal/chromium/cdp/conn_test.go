package cdp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// browser is the other end of a connection, driven by the test.
type browser struct {
	in  *bufio.Reader
	inW *io.PipeWriter
	out *io.PipeWriter
}

func connect(t *testing.T) (*Conn, *browser) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := NewConn(outR, inW, nil)
	b := &browser{in: bufio.NewReader(inR), inW: inW, out: outW}
	t.Cleanup(func() {
		outW.Close()
		inR.Close()
		<-c.Done()
	})
	return c, b
}

func (b *browser) receive(t *testing.T) (id int64, method, session string, params string) {
	t.Helper()
	raw, err := b.in.ReadBytes(0)
	if err != nil {
		t.Fatal(err)
	}
	var m message
	if err := json.Unmarshal(raw[:len(raw)-1], &m); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return m.ID, m.Method, m.SessionID, string(m.Params)
}

func (b *browser) send(messages ...string) {
	_, _ = io.WriteString(b.out, strings.Join(messages, "\x00")+"\x00")
}

func TestCall(t *testing.T) {
	c, b := connect(t)
	go func() {
		id, method, session, params := b.receive(t)
		if method != "A.b" || session != "s1" || params != `{"x":1}` {
			t.Errorf("sent %s %s %s", method, session, params)
		}
		b.send(fmt.Sprintf(`{"id":%d,"sessionId":"s1","result":{"y":2}}`, id))
		id, _, _, params = b.receive(t)
		if params != "{}" {
			t.Errorf("no parameters were sent as %s", params)
		}
		b.send(fmt.Sprintf(`{"id":%d,"error":{"code":-32000,"message":"bad","data":"why"}}`, id))
		id, _, _, _ = b.receive(t)
		b.send(fmt.Sprintf(`{"id":%d,"error":{"code":-32001,"message":"Session with given id not found."}}`, id))
	}()
	var out struct{ Y int }
	if err := c.Session("s1").Call(t.Context(), "A.b", map[string]int{"x": 1}, &out); err != nil || out.Y != 2 {
		t.Errorf("%v, %v", out, err)
	}
	err := c.Root().Call(t.Context(), "A.c", nil, nil)
	if e, ok := errors.AsType[*Error](err); !ok || e.Code != -32000 || e.Error() != "A.c: bad (why)" {
		t.Errorf("got %v", err)
	}
	if err := c.Root().Call(t.Context(), "A.d", nil, nil); !errors.Is(err, ErrSessionClosed) {
		t.Errorf("got %v", err)
	}
	if err := c.Root().Call(t.Context(), "A.e", func() {}, nil); err == nil {
		t.Error("a function was encoded")
	}
}

// Callbacks and events run one at a time, in the order of the pipe.
func TestOrder(t *testing.T) {
	c, b := connect(t)
	var log []string
	done := make(chan struct{})
	s := c.Session("s")
	s.Handle(func(method string, _ json.RawMessage) {
		log = append(log, method)
		if method == "E.last" {
			close(done)
		}
	})
	for i := range 3 {
		s.Send("M", nil, func(json.RawMessage, error) { log = append(log, fmt.Sprint("reply", i)) })
	}
	for range 3 {
		b.receive(t)
	}
	event := func(name string) string { return fmt.Sprintf(`{"method":"E.%s","sessionId":"s","params":{}}`, name) }
	b.send(event("one"), `{"id":2,"sessionId":"s","result":{}}`, event("two"), `{"id":1,"sessionId":"s","result":{}}`,
		`{"method":"E.lost","sessionId":"unknown"}`, `not json`, `{"id":99,"result":{}}`, event("three"), `{"id":3,"sessionId":"s","result":{}}`, event("last"))
	<-done
	if got := strings.Join(log, " "); got != "E.one reply1 E.two reply0 E.three reply2 E.last" {
		t.Errorf("order: %s", got)
	}
}

func TestSessionClose(t *testing.T) {
	c, b := connect(t)
	s := c.Session("s")
	order := make(chan string, 4)
	s.Send("M", nil, func(_ json.RawMessage, err error) { order <- fmt.Sprint("first ", errors.Is(err, ErrCrashed)) })
	s.Send("M", nil, func(_ json.RawMessage, err error) { order <- fmt.Sprint("second ", errors.Is(err, ErrCrashed)) })
	other := c.Root().Start("M", nil)
	for range 3 {
		b.receive(t)
	}
	s.Close(ErrCrashed)
	s.Close(ErrSessionClosed) // the first reason counts
	for _, want := range []string{"first true", "second true"} {
		if got := <-order; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	<-s.Done()
	if err := s.Call(t.Context(), "M", nil, nil); !errors.Is(err, ErrCrashed) {
		t.Errorf("later call: %v", err)
	}
	b.send(`{"id":3,"result":{}}`)
	if r := <-other.Reply(); r.Err != nil {
		t.Errorf("another session: %v", r.Err)
	}
}

func TestDisconnect(t *testing.T) {
	c, b := connect(t)
	results := make(chan error, 5)
	for i := range 4 {
		s := c.Session(fmt.Sprint(i % 2))
		go func() { results <- s.Call(context.Background(), "M", nil, nil) }()
		b.receive(t)
	}
	got := make(chan string, 1)
	c.Session("0").Handle(func(method string, _ json.RawMessage) { got <- method })
	b.send(`{"method":"E.last","sessionId":"0"}`)
	b.out.Close()
	for range 4 {
		if err := <-results; !errors.Is(err, ErrDisconnected) {
			t.Errorf("got %v", err)
		}
	}
	<-c.Done()
	if m := <-got; m != "E.last" {
		t.Errorf("the last message is lost: %s", m)
	}
	if err := c.Root().Call(context.Background(), "M", nil, nil); !errors.Is(err, ErrDisconnected) {
		t.Errorf("call after the end: %v", err)
	}
	c.Root().Send("M", nil, func(_ json.RawMessage, err error) { results <- err })
	if err := <-results; !errors.Is(err, ErrDisconnected) {
		t.Errorf("callback after the end: %v", err)
	}
}

// What is posted after the end uses the same state as the dispatcher before it.
func TestPostAfterTheEnd(t *testing.T) {
	c, b := connect(t)
	const posts = 100
	seen := map[int]bool{} // nothing guards it: the race detector watches
	done := make(chan struct{}, posts)
	b.out.Close()
	for i := range posts {
		c.Post(func() { seen[i] = true; done <- struct{}{} })
	}
	<-c.Done()
	for i := range posts {
		c.Post(func() { seen[posts+i] = true; done <- struct{}{} })
	}
	for range 2 * posts {
		<-done
	}
}

func TestCancel(t *testing.T) {
	c, b := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	go func() { _, _ = io.Copy(io.Discard, b.in) }()
	if err := c.Root().Call(ctx, "M", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pending) != 0 {
		t.Error("the call is still pending")
	}
}

// A handler may send while the browser reads nothing and writes a lot.
func TestFullPipes(t *testing.T) {
	c, b := connect(t)
	big := strings.Repeat("x", 1<<20)
	var handled sync.WaitGroup
	handled.Add(100)
	c.Root().Handle(func(string, json.RawMessage) {
		c.Root().Send("M", big, nil)
		handled.Done()
	})
	for range 100 {
		b.send(`{"method":"E","params":{"big":"` + big[:1<<16] + `"}}`)
	}
	handled.Wait() // nothing of what we sent was read
}

// A message over the limit is not kept, and the messages around it arrive.
func TestTooLongMessages(t *testing.T) {
	c, b := connect(t)
	log := make(chan string, 9)
	s := c.Session("AB12")
	s.Handle(func(method string, params json.RawMessage) {
		text := string(params)
		if len(text) > 100 {
			text = "whole"
		}
		log <- method + " " + text
	})
	// send writes a message with a text of n bytes that is never whole in memory.
	send := func(head string, n int, tail string) {
		_, _ = io.WriteString(b.out, head)
		for part := []byte(strings.Repeat(`\"sessionId\":`, 1<<12)); n > 0; n -= len(part) {
			_, _ = b.out.Write(part)
		}
		_, _ = io.WriteString(b.out, tail+"\x00")
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	send(`{"method":"E.long","params":{"text":"`, 20*maxEvent, `"},"sessionId":"AB12"}`)
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > 6*maxEvent {
		t.Errorf("%d MiB for a message of %d MiB", used>>20, 20*maxEvent>>20)
	}
	send(`{"method":"E.fits","params":{"text":"`, maxEvent/2, `"},"sessionId":"AB12"}`)
	send(`{"method":"E.request","params":{"requestId":"7.1","text":"`, 2*maxEvent, `"},"sessionId":"AB12"}`)
	send(`{"method":"Fetch.requestPaused","params":{"requestId":"job-1.0","request":{"url":"`, maxEvent+1, `"},"frameId":"F0","resourceType":"Fetch","networkId":"8.2"},"sessionId":"AB12"}`)
	send(`{"method":"Fetch.requestPaused","params":{"requestId":"job-1.0","request":{"url":"`, maxRequest+1, `"},"frameId":"F0","resourceType":"Fetch","networkId":"8.2"},"sessionId":"AB12"}`)
	send(`{"garbage":"`, 2*maxEvent, `"}`)
	b.send(`{"method":"E.last","params":{},"sessionId":"AB12"}`)
	for _, want := range []string{
		"E.long ", "E.fits whole", `E.request {"requestId":"7.1"}`,
		"Fetch.requestPaused whole", `Fetch.requestPaused {"requestId":"job-1.0","networkId":"8.2"}`, "E.last {}",
	} {
		if got := <-log; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	for _, size := range []int{maxReply / 2, maxReply + 1} {
		call := s.Start("M", nil)
		id, _, _, _ := b.receive(t)
		send(fmt.Sprintf(`{"id":%d,"result":{"text":"`, id), size, `"},"sessionId":"AB12"}`)
		if r := <-call.Reply(); errors.Is(r.Err, ErrTooLong) != (size > maxReply) {
			t.Errorf("a reply of %d bytes: %v", size, r.Err)
		}
	}
}

// When the dispatcher is slower than the browser, the browser waits.
func TestSlowDispatcher(t *testing.T) {
	c, b := connect(t)
	release, last := make(chan struct{}), make(chan struct{})
	c.Root().Handle(func(method string, _ json.RawMessage) {
		<-release
		if method == "E.last" {
			close(last)
		}
	})
	go func() {
		event := `{"method":"E","params":{"text":"` + strings.Repeat("x", 1<<20) + `"}}`
		for range 3 * maxWaiting >> 20 {
			b.send(event)
		}
		b.send(`{"method":"E.last","params":{}}`)
	}()
	for c.waiting.Load() <= maxWaiting {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // nothing more may come
	if waiting := c.waiting.Load(); waiting > maxWaiting+2<<20 {
		t.Errorf("%d MiB wait", waiting>>20)
	}
	close(release)
	<-last
}
