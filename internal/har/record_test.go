package har

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRecordingCoversWhatItCanRead(t *testing.T) {
	png := "\x89PNG\r\n\x1a\nrest"
	clean := func(s string) string { return strings.ReplaceAll(s, "secret", "***") }
	for _, mode := range []string{Embed, Attach, Omit} {
		dir := t.TempDir()
		r, err := New(dir, Options{Bodies: mode})
		if err != nil {
			t.Fatal(err)
		}
		at := time.Unix(1000, 0)
		add := func(after time.Duration, kind, body string) {
			e := &Entry{Request: Request{URL: "http://a.test/secret", PostData: &PostData{MimeType: "text/plain"}}}
			e.Response.Content.MimeType = kind
			r.Add(e, at.Add(after), []byte("say secret"), &Body{Bytes: []byte(body)})
		}
		add(3, "image/png", png)
		add(2, "application/zip", "PK\x00secret")
		add(1, "text/html; charset=utf-8", "<b>secret</b>")
		add(4, "application/octet-stream", "plain secret")
		files := map[string]string{}
		err = r.Write(t.Context(), []Page{{Title: "a secret"}}, clean, func(name string, write func(io.Writer) error) error {
			var out bytes.Buffer
			err := write(&out)
			files[name] = out.String()
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		for name, text := range files {
			if strings.Contains(text, "secret") && !strings.Contains(text, left) {
				t.Errorf("%s: %s has the secret: %q", mode, name, text)
			}
		}
		if !strings.Contains(files[MainFile], "<b>") && mode == Embed {
			t.Errorf("a person cannot read %s", files[MainFile])
		}
		var log struct {
			Log struct {
				Pages   []Page
				Entries []Entry
			}
		}
		if err := json.Unmarshal([]byte(files[MainFile]), &log); err != nil {
			t.Fatalf("%v in %s", err, files[MainFile])
		}
		if log.Log.Pages[0].Title != "a ***" {
			t.Errorf("title %q", log.Log.Pages[0].Title)
		}
		var got []string
		for _, e := range log.Log.Entries {
			c := e.Response.Content
			text := files[c.File]
			if c.File == "" && c.Text != nil {
				text = *c.Text
			}
			if c.Encoding != "" {
				b, err := base64.StdEncoding.DecodeString(text)
				if err != nil {
					t.Error(err)
				}
				text = string(b)
			}
			if c.File == "" && c.Comment != "" {
				text = "none"
			}
			got = append(got, text)
		}
		want := []string{"<b>***</b>", "none", png, "plain ***"}
		if mode == Omit {
			want = []string{"none", "none", "none", "none"}
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: %q", mode, got)
		}
		over, cancel := context.WithCancel(t.Context())
		cancel()
		if err := r.Write(over, nil, clean, func(_ string, write func(io.Writer) error) error { return write(io.Discard) }); !errors.Is(err, context.Canceled) {
			t.Errorf("after the end of the context: %v", err)
		}
		if err := errors.Join(r.Remove(), r.Remove()); err != nil {
			t.Error(err)
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the directory is still there: %v", err)
		}
	}
}

func TestRecordingThatCannotWrite(t *testing.T) {
	r, err := New(t.TempDir(), Options{Bodies: Attach})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(r.dir); err != nil {
		t.Skip("the system keeps open files:", err)
	}
	r.Add(&Entry{}, time.Now(), nil, &Body{Bytes: []byte("x")})
	err = r.Write(t.Context(), nil, nil, func(string, func(io.Writer) error) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "keep the requests") {
		t.Errorf("a full disk is told as %v", err)
	}
	_ = r.Remove()
}
