package har

import (
	"archive/zip"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var noSecrets = Secrets{Clean: func(s string) string { return s }}

func recording(entries ...string) string {
	return `{"log": {"entries": [` + strings.Join(entries, ",") + `]}}`
}

func recorded(method, address, request, response string) string {
	return fmt.Sprintf(`{"request": {"method": %q, "url": %q%s}, "response": {%s}}`, method, address, request, response)
}

func open(t *testing.T, text string) *File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dir", "a.har")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestFind(t *testing.T) {
	post := func(body string) string { return `, "postData": {"text": "` + body + `"}` }
	form := `, "headers": [{"name": "content-type", "value": "multipart/form-data; boundary=abc"}], "postData": {"text": "--abc\r\nx\r\n--abc--"}`
	f := open(t, recording(
		recorded("GET", "http://a.test/", "", `"status": 200, "content": {"text": "page"}`),
		recorded("POST", "http://a.test/form", post("a=1"), `"status": 200, "content": {"text": "one"}`),
		recorded("POST", "http://a.test/form", post("a=2"), `"status": 200, "content": {"text": "two"}`),
		recorded("POST", "http://a.test/files", form, `"status": 200, "content": {"text": "stored"}`),
		recorded("POST", "http://a.test/login", post("key=***"), `"status": 303, "headers": [{"name": "location", "value": "/#top"}]`),
		recorded("POST", "http://a.test/keep", "", `"status": 307, "headers": [{"name": "location", "value": "/form"}]`),
		recorded("GET", "http://a.test/size", "", `"status": 200, "content": {"size": 7}`),
		recorded("GET", "http://a.test/out", "", `"status": 200, "content": {"_file": "../secret.txt"}`),
		recorded("GET", "http://a.test/gone", "", `"status": 200, "content": {"_file": "none.txt"}`),
		recorded("GET", "http://a.test/h2", "", `"status": 200, "headers": [{"name": ":status", "value": "200"}, {"name": "x", "value": "1"}], "content": {}`),
		recorded("GET", "http://a.test/refused", "", `"status": -1, "_failureText": "net::ERR_CONNECTION_REFUSED"`),
	))
	secrets := Secrets{Count: 1, Clean: func(s string) string { return strings.ReplaceAll(s, "hunter2", "***") }}
	for _, c := range []struct {
		method, url, kind, body string
		status                  int
		at, want                string // or the start of the error
	}{
		{"GET", "http://a.test/", "", "", 200, "http://a.test/", "page"},
		{"HEAD", "http://a.test/", "", "", 0, "", ""},
		{"POST", "http://a.test/form", "", "a=2", 200, "http://a.test/form", "two"},
		{"POST", "http://a.test/form", "", "a=3", 0, "", ""},
		{"POST", "http://a.test/files", "multipart/form-data; boundary=xyz", "--xyz\r\nx\r\n--xyz--", 200, "http://a.test/files", "stored"},
		{"POST", "http://a.test/files", "multipart/form-data; boundary=xyz", "--xyz\r\ny\r\n--xyz--", 0, "", ""},
		{"POST", "http://a.test/login", "", "key=hunter2", 200, "http://a.test/", "page"},
		{"POST", "http://a.test/keep", "", "a=1", 200, "http://a.test/form", "one"},
		{"GET", "http://a.test/size", "", "", 0, "", "does not have the content of http://a.test/size: it was recorded without contents"},
		{"GET", "http://a.test/out", "", "", 0, "", `names the file "../secret.txt", which is not beside it`},
		{"GET", "http://a.test/gone", "", "", 0, "", "none.txt"},
		{"GET", "http://a.test/h2", "", "", 200, "http://a.test/h2", ""},
		{"GET", "http://a.test/refused", "", "", -1, "http://a.test/refused", ""},
	} {
		q := Question{Method: c.method, URL: c.url, Headers: http.Header{"Content-Type": {c.kind}}, Body: []byte(c.body), HasBody: c.body != ""}
		got, err := f.Find(q, secrets)
		switch {
		case err != nil:
			if c.want == "" || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s %s: %v", c.method, c.url, err)
			}
		case got == nil:
			if c.status != 0 || c.want != "" {
				t.Errorf("%s %s %q: no answer", c.method, c.url, c.body)
			}
		case got.Status != c.status || got.URL != c.at || string(got.Body) != c.want:
			t.Errorf("%s %s: %d %s %q", c.method, c.url, got.Status, got.URL, got.Body)
		case got.Headers[":status"] != nil:
			t.Errorf("headers %v", got.Headers)
		}
	}
	// One secret more is another index.
	if got, err := f.Find(Question{Method: "GET", URL: "http://a.test/"}, noSecrets); err != nil || got == nil {
		t.Errorf("without secrets: %v, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(f.path), "none.txt"), []byte("now"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := f.Find(Question{Method: "GET", URL: "http://a.test/gone"}, noSecrets); err != nil || string(got.Body) != "now" {
		t.Errorf("a file: %v, %v", got, err)
	}
}

func TestOpen(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	pack := func(name string, files ...string) string {
		path := filepath.Join(dir, name)
		out, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(out)
		for i := 0; i < len(files); i += 2 {
			w, err := z.Create(files[i])
			if err == nil {
				_, err = w.Write([]byte(files[i+1]))
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
		return path
	}
	answer := recording(recorded("GET", "http://a.test/", "", `"status": 200, "content": {"_file": "b.txt"}`))
	for _, c := range []struct{ path, want string }{
		{write("text.har", "<html>"), "is no HAR file"},
		{write("other.har", "{}"), "it has no log"},
		{write("bom.har", "\uFEFF"+recording()), ""},
		{pack("none.zip", "a.txt", "x"), "has no .har file"},
		{pack("a.ZIP", "b.txt", "in the zip", "Recording.HAR", answer), ""},
		{filepath.Join(dir, "missing.har"), "no such file|cannot find"},
	} {
		f, err := Open(c.path)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.path, err)
			} else if strings.HasSuffix(c.path, ".ZIP") {
				if got, err := f.Find(Question{Method: "GET", URL: "http://a.test/"}, noSecrets); err != nil || string(got.Body) != "in the zip" {
					t.Errorf("a file of the zip: %v, %v", got, err)
				}
			}
			continue
		}
		first, second, _ := strings.Cut(c.want, "|")
		if err == nil || !strings.Contains(err.Error(), first) && (second == "" || !strings.Contains(err.Error(), second)) {
			t.Errorf("%s: %v", c.path, err)
		}
	}
}
