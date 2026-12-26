package saltimbanque

import (
	"archive/zip"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/har"
)

// Secrets stand in texts, in bytes and in messages that JSON writes with a backslash.
func TestHARHasNoSecretsOfWebSockets(t *testing.T) {
	const secret = `hunter2"abcdef`
	s := startServer(t)
	b := launchBrowser(t)
	for _, name := range []string{"a.har", "b.zip"} {
		p := socketPage(t, b, s)
		ctx, c := testContext(t), p.Context()
		path := filepath.Join(t.TempDir(), name)
		if err := c.Tracing().StartHAR(ctx, path); err != nil {
			t.Fatal(err)
		}
		c.AddSecrets(secret)
		script[any](t, p, `secret => {
			open('/ws?quiet&token=' + encodeURIComponent(secret));
			ws.onopen = () => {
				ws.send('it is ' + secret);
				ws.send(new TextEncoder().encode('as bytes ' + secret));
				ws.send(new Uint8Array([0, 255, ...new TextEncoder().encode(secret)]));
				ws.send('close 3000 ' + secret);
			};
		}`, secret)
		eventually(t, "the end", func() bool { return strings.Contains(logOf(t, p), "close 3000") })
		if err := c.Tracing().StopHAR(ctx); err != nil {
			t.Fatal(err)
		}
		all := ""
		if name == "a.har" {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			all = string(raw)
		} else {
			z, err := zip.OpenReader(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range z.File {
				raw, err := fs.ReadFile(z, f.Name)
				if err != nil {
					t.Fatal(err)
				}
				all += string(raw)
			}
			_ = z.Close()
		}
		for _, wrong := range []string{"hunter2", "aHVudGVyMg", "aHVudGVy", "h1bnRlcj", "odW50ZXIy"} {
			if strings.Contains(all, wrong) {
				t.Errorf("%s has %q", name, wrong)
			}
		}
		for _, want := range []string{`"data":"it is ***"`, `"data":"YXMgYnl0ZXMgKioq"`, `"comment":"left out: it is no text, so it could hold a secret"`} {
			if !strings.Contains(all, want) {
				t.Errorf("%s has no %s:\n%s", name, want, all)
			}
		}
	}
}

func TestHAROfALongWebSocket(t *testing.T) {
	s := startServer(t)
	p := socketPage(t, launchBrowser(t), s)
	ctx := testContext(t)
	dir := t.TempDir()
	all, some := filepath.Join(dir, "all.har"), filepath.Join(dir, "some.har")
	if err := p.Context().Tracing().StartHAR(ctx, all); err != nil {
		t.Fatal(err)
	}
	if err := p.Context().Tracing().StartHAR(ctx, some, HARMatch(func(url string) bool { return !strings.Contains(url, "/ws") })); err != nil {
		t.Fatal(err)
	}
	sizes := []int{5, 125, 126, 65535, 65536, 900000, 900000, 900000}
	script[any](t, p, `sizes => { open('/ws?quiet'); ws.onopen = () => sizes.forEach(n => ws.send('é' + 'x'.repeat(n - 2))); }`, sizes)
	eventually(t, "all answers", func() bool { return strings.Count(logOf(t, p), ",") == len(sizes) })
	if err := p.Context().Tracing().StopHAR(ctx); err != nil {
		t.Fatal(err)
	}
	equal(t, "entries of the filter", len(readHAR(t, some).Entries), 0)
	e := readHAR(t, all).entry(t, "/ws?quiet")
	equal(t, "messages", len(e.Messages), 2*len(sizes))
	transferred, sent := e.Response.HeadersSize, 0
	for _, m := range e.Messages {
		if m.Type == "send" {
			equal(t, "size", len(m.Data), sizes[sent])
			sent++
		}
	}
	for _, n := range sizes {
		transferred += frameSize(n)
	}
	equal(t, "_transferSize", e.Response.TransferSize, transferred)
	equal(t, "time", e.Time > 0 && e.Time >= e.Messages[len(e.Messages)-1].Time-e.Messages[0].Time-0.01, true)
	equal(t, "kind", e.Messages[0].Opcode, har.TextMessage)
}
