package egress

import (
	"bufio"
	"context"
	"crypto/sha1"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

//go:embed testdata/visit.html
var visitPage []byte

// TestChromium lets a real browser use the proxy through its switch alone. The page
// runs every kind of request and reports what it saw.
func TestChromium(t *testing.T) {
	browser := testserver.Browser(t)
	report := make(chan []byte, 1)
	web := webSite(report)
	plain := httptest.NewServer(web)
	defer plain.Close()
	secure := httptest.NewTLSServer(web)
	defer secure.Close()
	http1, https1 := plain.Listener.Addr().String(), secure.Listener.Addr().String()
	p, n := start(t, map[string]string{
		"a.test:80": http1, "b.test:80": http1, "a.test:443": https1, "localhost:7777": http1, "127.0.0.1:7777": http1,
	})

	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--no-sandbox", "--disable-quic", "--ignore-certificate-errors",
		"--no-first-run", "--disable-background-networking", "--disable-component-update", "--disable-sync",
		"--user-data-dir="+t.TempDir(), "--remote-debugging-port=0",
		"--proxy-server=http://"+p.Addr(), "--proxy-bypass-list=<-loopback>", "http://a.test/")
	cmd.WaitDelay = 5 * time.Second
	cmd.Stderr = io.Discard // a pipe: Wait returns when the helpers, which write to the profile, have ended too
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()

	var saw map[string]string
	select {
	case body := <-report:
		if err := json.Unmarshal(body, &saw); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatalf("no report; dialed %v", n.requests())
	}
	for name, want := range map[string]string{
		"fetch":                      "200 hello",
		"fetch https":                "200 hello",
		"fetch other site":           "200 hello",
		"fetch loopback":             "200 hello",
		"fetch localhost":            "200 hello",
		"fetch blocked":              "failed",
		"fetch blocked https":        "failed",
		"fetch redirect to blocked":  "failed",
		"fetch down":                 "failed",
		"fetch opaque blocked":       "opaque",
		"upload":                     "200 6000000",
		"stream":                     "first|second",
		"websocket":                  "echo:ping",
		"websocket secure":           "echo:ping",
		"websocket blocked":          "failed",
		"iframe":                     "hello",
		"iframe redirect to blocked": "no access",
		"worker":                     "200 hello",
	} {
		if saw[name] != want {
			t.Errorf("%s: %q, want %q", name, saw[name], want)
		}
		delete(saw, name)
	}
	if len(saw) > 0 {
		t.Errorf("not expected: %v", saw)
	}
	for _, addr := range []string{"blocked.fetch:80", "blocked.fetch:443", "blocked.redirect:80", "blocked.ws:80", "blocked.frame:80"} {
		if p.Failure(addr) == nil {
			t.Errorf("no failure for %s", addr)
		}
	}
	allowed := []string{"a.test:80", "a.test:443", "b.test:80", "localhost:7777", "127.0.0.1:7777", "down.test:80"}
	for _, addr := range n.requests() {
		if !strings.HasPrefix(addr, "blocked.") && !slices.Contains(allowed, addr) {
			t.Errorf("the browser asked for %s", addr)
		}
	}
}

func webSite(report chan<- []byte) http.Handler {
	mux, heard := http.NewServeMux(), make(chan struct{}, 1)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(visitPage)
	})
	mux.HandleFunc("GET /hello", func(w http.ResponseWriter, r *http.Request) {
		for name := range r.Header {
			if strings.HasPrefix(name, "Proxy-") {
				http.Error(w, "got "+name, http.StatusBadRequest)
				return
			}
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		io.WriteString(w, "hello")
	})
	mux.HandleFunc("GET /to/{host}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+r.PathValue("host")+"/", http.StatusFound)
	})
	mux.HandleFunc("GET /worker.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		io.WriteString(w, `fetch('/hello').then(async r => postMessage(r.status + ' ' + await r.text()), e => postMessage('failed'))`)
	})
	mux.HandleFunc("POST /upload", func(w http.ResponseWriter, r *http.Request) {
		size, _ := io.Copy(io.Discard, r.Body)
		fmt.Fprint(w, size)
	})
	mux.HandleFunc("GET /stream", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		select {
		case <-heard:
		case <-r.Context().Done():
		}
		io.WriteString(w, "second")
	})
	mux.HandleFunc("GET /heard", func(http.ResponseWriter, *http.Request) {
		select {
		case heard <- struct{}{}:
		default:
		}
	})
	mux.HandleFunc("GET /ws", echoSocket)
	mux.HandleFunc("POST /report", func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		report <- body
	})
	return mux
}

// echoSocket answers one short WebSocket message with "echo:" in front.
func echoSocket(w http.ResponseWriter, r *http.Request) {
	sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	c, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer c.Close()
	fmt.Fprintf(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
		base64.StdEncoding.EncodeToString(sum[:]))
	message, err := readFrame(buffered.Reader)
	if err != nil {
		return
	}
	answer := append([]byte("echo:"), message...)
	_, _ = c.Write(append([]byte{0x81, byte(len(answer))}, answer...))
	_, _ = io.Copy(io.Discard, c)
}

func readFrame(in *bufio.Reader) ([]byte, error) {
	head := make([]byte, 6) // flags, length, mask
	if _, err := io.ReadFull(in, head); err != nil {
		return nil, err
	}
	message := make([]byte, head[1]&0x7f)
	_, err := io.ReadFull(in, message)
	for i := range message {
		message[i] ^= head[2+i%4]
	}
	return message, err
}
