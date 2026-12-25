package egress_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// TestDownloads uses the public API, because a browser without a driver refuses
// downloads.
func TestDownloads(t *testing.T) {
	testserver.Browser(t)
	content := strings.Repeat("0123456789abcdef", 1<<16)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file":
			w.Header().Set("Content-Disposition", `attachment; filename="report.txt"`)
			io.WriteString(w, content)
		case "/gone":
			http.Redirect(w, r, "http://blocked.test/file", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, `<iframe name="f"></iframe>`)
		}
	}))
	defer site.Close()

	var mu sync.Mutex
	dialed := map[string]int{}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	browser, err := saltimbanque.Launch(ctx, saltimbanque.Dialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		dialed[addr]++
		mu.Unlock()
		if addr != "shop.test:80" {
			return nil, fmt.Errorf("%w: %s", saltimbanque.ErrBlocked, addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, site.Listener.Addr().String())
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	page, err := browser.NewPage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Goto(ctx, "http://shop.test/"); err != nil {
		t.Fatal(err)
	}
	open := func(path string) func(context.Context) error {
		return func(ctx context.Context) error {
			return page.Evaluate(ctx, `path => { frames.f.location = path }`, nil, path)
		}
	}
	file, err := page.Download(ctx, open("/file"))
	if err != nil {
		t.Fatal(err)
	}
	in, err := file.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if got, err := io.ReadAll(in); string(got) != content || err != nil {
		t.Errorf("downloaded %d bytes, %v", len(got), err)
	}

	short, cancelShort := context.WithTimeout(ctx, time.Second)
	defer cancelShort()
	if _, err := page.Download(short, open("/gone")); err == nil {
		t.Error("the redirect to a blocked host gave a file")
	}
	mu.Lock()
	defer mu.Unlock()
	if dialed["blocked.test:80"] == 0 {
		t.Errorf("dialed %v", dialed)
	}
	for addr := range dialed {
		if addr != "shop.test:80" && addr != "blocked.test:80" {
			t.Errorf("the browser asked for %s", addr)
		}
	}
}
