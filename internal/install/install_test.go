package install

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type entry struct {
	name string
	mode os.FileMode
	data string
}

func archive(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(e.mode)
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func browserZip(t *testing.T) []byte {
	return archive(t,
		entry{"chrome-headless-shell-test/chrome-headless-shell", 0o755, "#!/bin/sh\n"},
		entry{"chrome-headless-shell-test/locales/en.pak", 0o644, "en"})
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

// checkClean fails when anything but the finished browser is left.
func checkClean(t *testing.T, cache string) {
	t.Helper()
	left, _ := filepath.Glob(filepath.Join(cache, "saltimbanque-install-*"))
	if len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestInstall(t *testing.T) {
	data, cache := browserZip(t), filepath.Join(t.TempDir(), "new", "cache")
	var requests atomic.Int32
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/test/chrome-headless-shell-test.zip" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		requests.Add(1)
		_, _ = w.Write(data)
	})
	b := build{"test", sum(data)}
	var done, total int64
	path, downloaded, err := install(t.Context(), b, url, cache, func(d, n int64) { done, total = d, n })
	if err != nil || !downloaded {
		t.Fatalf("downloaded %v, %v", downloaded, err)
	}
	want := filepath.Join(cache, "saltimbanque", Version, "chrome-headless-shell-test", "chrome-headless-shell")
	if path != want || !isProgram(path) {
		t.Errorf("path = %s, want %s", path, want)
	}
	if done != int64(len(data)) || total != done {
		t.Errorf("progress ended at %d of %d", done, total)
	}
	if pak, err := os.ReadFile(filepath.Join(filepath.Dir(path), "locales", "en.pak")); string(pak) != "en" {
		t.Errorf("en.pak: %q, %v", pak, err)
	}
	checkClean(t, cache)

	if again, downloaded, err := install(t.Context(), b, url, cache, nil); again != path || downloaded || err != nil {
		t.Errorf("second install: %s, %v, %v", again, downloaded, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if again, downloaded, err := install(t.Context(), b, url, cache, nil); again != path || !downloaded || err != nil {
		t.Errorf("repair: %s, %v, %v", again, downloaded, err)
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("%d downloads", n)
	}
}

func TestInstallTwiceAtOnce(t *testing.T) {
	data, cache := browserZip(t), t.TempDir()
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) })
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			path, _, err := install(t.Context(), build{"test", sum(data)}, url, cache, nil)
			if err != nil || !isProgram(path) {
				t.Errorf("%s, %v", path, err)
			}
		})
	}
	all.Wait()
	checkClean(t, cache)
}

func TestRefusals(t *testing.T) {
	escape := archive(t, entry{"../evil", 0o755, "x"})
	link := archive(t, entry{"chrome-headless-shell-test/chrome-headless-shell", os.ModeSymlink | 0o777, "/bin/sh"})
	empty := archive(t, entry{"readme", 0o644, "x"})
	for name, c := range map[string]struct {
		data []byte
		sum  string
		want string
	}{
		"other content":      {browserZip(t), strings.Repeat("0", 64), "not the expected file"},
		"path outside":       {escape, sum(escape), "../evil"},
		"link":               {link, sum(link), "not a file"},
		"no browser":         {empty, sum(empty), "does not contain"},
		"not even a zipfile": {[]byte("<html>"), sum([]byte("<html>")), "zip"},
	} {
		t.Run(name, func(t *testing.T) {
			cache := t.TempDir()
			url := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(c.data) })
			_, _, err := install(t.Context(), build{"test", c.sum}, url, cache, nil)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want it to contain %q", err, c.want)
			}
			if found, _ := os.ReadDir(filepath.Join(cache, "saltimbanque")); len(found) > 0 {
				t.Errorf("installed %v", found)
			}
			checkClean(t, cache)
		})
	}
}

func TestDownloadTriesAgain(t *testing.T) {
	data := browserZip(t)
	var requests atomic.Int32
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			w.Header().Set("Content-Length", "1000000")
			_, _ = w.Write(data[:10])
			return
		}
		_, _ = w.Write(data)
	})
	if _, _, err := install(t.Context(), build{"test", sum(data)}, url, t.TempDir(), nil); err != nil {
		t.Error(err)
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("%d requests", n)
	}
}

func TestCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		cancel()
		<-r.Context().Done()
	})
	cache := t.TempDir()
	if _, _, err := install(ctx, build{"test", ""}, url, cache, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	checkClean(t, cache)
}

func TestBuilds(t *testing.T) {
	for platform, b := range builds {
		if len(b.sha256) != 64 {
			t.Errorf("%s: sha256 has %d digits", platform, len(b.sha256))
		}
		if exe := strings.HasSuffix(b.program(), ".exe"); exe != strings.HasPrefix(platform, "windows/") {
			t.Errorf("%s: program %s", platform, b.program())
		}
	}
}

func TestOnlyMusl(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	for want, files := range map[bool][]string{true: {"lib/ld-musl-x86_64.so.1"}, false: {"lib/ld-musl-x86_64.so.1", "lib64/ld-linux-x86-64.so.2"}} {
		root := t.TempDir()
		for _, f := range files {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(root, f)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, f), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if got := onlyMusl(root); got != want {
			t.Errorf("%v: got %v", files, got)
		}
	}
}
