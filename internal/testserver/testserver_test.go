package testserver

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func get(t *testing.T, client *http.Client, url string) (*http.Response, string) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

func TestTwoSitesOnePort(t *testing.T) {
	s := Start(t)
	for _, origin := range []string{s.Prefix, s.Cross} {
		resp, body := get(t, http.DefaultClient, origin+"/input/button.html")
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Click target") {
			t.Errorf("%s: status %d, body %q", origin, resp.StatusCode, body)
		}
		if got := resp.Header.Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Errorf("content type %q", got)
		}
	}
	if n := s.Requests("/input/button.html"); n != 2 {
		t.Errorf("counted %d requests, want 2", n)
	}
	resp, _ := get(t, http.DefaultClient, s.Prefix+"/cypress/issue-565.html")
	if resp.StatusCode != http.StatusOK {
		t.Errorf("cypress page: status %d", resp.StatusCode)
	}
	if resp, _ := get(t, http.DefaultClient, s.Prefix+"/nope"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("missing page: status %d", resp.StatusCode)
	}
}

func TestHTTPSIsNotTrusted(t *testing.T) {
	s := Start(t)
	if resp, err := http.Get(s.HTTPS + "/empty.html"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("the certificate was trusted")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	defer client.CloseIdleConnections()
	if resp, _ := get(t, client, s.HTTPS+"/empty.html"); resp.StatusCode != http.StatusOK {
		t.Errorf("status %d", resp.StatusCode)
	}
}

func TestRoutes(t *testing.T) {
	s := Start(t)
	s.Handle("/204", Route{Status: http.StatusNoContent})
	s.Handle("/old", Route{Redirect: "/title.html"})
	s.Handle("/slow", Route{Body: "late", Delay: 50 * time.Millisecond})
	s.Handle("/csp", Route{Header: map[string]string{"Content-Security-Policy": "default-src 'self'"}})
	s.Handle("/auth", Route{Auth: "ada:secret", Body: "in"})
	s.Handle("/q?", Route{Body: "query"})
	s.Handle("/broken", Route{Destroy: true})

	if resp, _ := get(t, http.DefaultClient, s.Prefix+"/204"); resp.StatusCode != http.StatusNoContent {
		t.Errorf("204: status %d", resp.StatusCode)
	}
	if resp, _ := get(t, http.DefaultClient, s.Prefix+"/old"); resp.Request.URL.Path != "/title.html" {
		t.Errorf("redirect ended at %s", resp.Request.URL)
	}
	start := time.Now()
	if _, body := get(t, http.DefaultClient, s.Prefix+"/slow"); body != "late" || time.Since(start) < 50*time.Millisecond {
		t.Errorf("slow: %q after %s", body, time.Since(start))
	}
	if resp, _ := get(t, http.DefaultClient, s.Prefix+"/csp"); resp.Header.Get("Content-Security-Policy") == "" {
		t.Error("no CSP header")
	}
	if resp, _ := get(t, http.DefaultClient, s.Prefix+"/auth"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("auth: status %d", resp.StatusCode)
	}
	if _, body := get(t, http.DefaultClient, strings.Replace(s.Prefix, "//", "//ada:secret@", 1)+"/auth"); body != "in" {
		t.Errorf("auth: body %q", body)
	}
	if _, body := get(t, http.DefaultClient, s.Prefix+"/q?a=1"); body != "query" {
		t.Errorf("query route: %q", body)
	}
	if resp, err := http.Get(s.Prefix + "/broken"); err == nil {
		_ = resp.Body.Close()
		t.Error("broken connection gave an answer")
	}
}

func TestStallAndRelease(t *testing.T) {
	s := Start(t)
	s.Handle("/stall", Route{Stall: true, Body: "done"})
	got := make(chan string, 1)
	go func() {
		resp, err := http.Get(s.Prefix + "/stall")
		if err != nil {
			got <- err.Error()
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		got <- string(body)
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := s.WaitRequest(ctx, "/stall"); err != nil {
		t.Fatal(err)
	}
	select {
	case body := <-got:
		t.Fatalf("answered %q before the release", body)
	case <-time.After(30 * time.Millisecond):
	}
	s.Release("/stall")
	s.Release("/stall")
	if body := <-got; body != "done" {
		t.Errorf("body %q", body)
	}
	ctx, cancel = context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if err := s.WaitRequest(ctx, "/never"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("wait for a path nobody asks: %v", err)
	}
}

func TestCloseEndsOpenRequests(t *testing.T) {
	s := Start(t)
	s.Handle("/endless", Route{Body: "part", Endless: true})
	resp, err := http.Get(s.Prefix + "/endless")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	first := make([]byte, 4)
	if _, err := io.ReadFull(resp.Body, first); err != nil || string(first) != "part" {
		t.Fatalf("first bytes %q, %v", first, err)
	}
	s.Close()
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Error("the response ended cleanly")
	}
}

func TestEventStream(t *testing.T) {
	s := Start(t)
	resp, err := http.Get(s.Prefix + "/sse")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || line != "data: hello\n" {
		t.Errorf("first line %q, %v", line, err)
	}
}

func TestWebSocketEcho(t *testing.T) {
	s := Start(t)
	conn, err := net.Dial("tcp", strings.TrimPrefix(s.Cross, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	// Key and answer of the example in RFC 6455, section 1.3.
	_, _ = io.WriteString(conn, "GET /ws HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n")
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("Sec-WebSocket-Accept"); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Errorf("accept %q", got)
	}
	greeting := make([]byte, 10)
	if _, err := io.ReadFull(r, greeting); err != nil || string(greeting[2:]) != "incoming" {
		t.Fatalf("greeting %q, %v", greeting, err)
	}
	_, _ = conn.Write([]byte{0x81, 0x82, 0, 0, 0, 0, 'h', 'i'})
	echo := make([]byte, 4)
	if _, err := io.ReadFull(r, echo); err != nil || string(echo) != "\x81\x02hi" {
		t.Errorf("echo %q, %v", echo, err)
	}
}

func TestAssetsAreListed(t *testing.T) {
	licences, err := assets.ReadFile("assets/LICENSES")
	if err != nil {
		t.Fatal(err)
	}
	err = fs.WalkDir(assets, "assets", func(p string, d fs.DirEntry, err error) error {
		name := strings.TrimPrefix(p, "assets/")
		if err == nil && !d.IsDir() && name != "LICENSES" && !strings.Contains(string(licences), "\n"+name+" ") {
			t.Errorf("%s has no line in LICENSES", name)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Only what the race detector does to a new process is tried again, and not for ever.
func TestLaunch(t *testing.T) {
	const crash = "launch: the browser ended at start: exit status 66\nThreadSanitizer: CHECK failed: tsan_rtl.cpp:94 \"((part)) == ((part1))\" (0x125fe0000, 0x11bac0000) (tid=45746)"
	for text, want := range map[string]int{
		"":    1,
		crash: 3,
		"launch: the browser ended at start: exit status 66":                                         1,
		"launch: the browser ended at start: exit status 1":                                          1,
		crash + "\nWARNING: DATA RACE":                                                               1,
		"launch: the browser ended at start: exit status 66\ncannot open the profile\n" + crash[51:]: 1,
		"launch: the browser ended at start: exit status 66\nThreadSanitizer: CHECK failed: tsan_rtl.cpp:94 \"((a)) == ((b))\" (0x1, 0x2) (tid=1)": 1,
	} {
		tries := 0
		_, err := Launch(func() (int, error) {
			tries++
			if text == "" {
				return 1, nil
			}
			return 0, errors.New(text)
		})
		if tries != want || (err == nil) != (text == "") {
			t.Errorf("%q: %d tries, want %d: %v", text, tries, want, err)
		}
	}
	tries := 0
	if got, err := Launch(func() (int, error) {
		if tries++; tries == 1 {
			return 0, errors.New(crash)
		}
		return 7, nil
	}); got != 7 || err != nil {
		t.Errorf("got %d, %v", got, err)
	}
}
