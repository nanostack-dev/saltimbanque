package trace

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

func record(t *testing.T) *Recording {
	t.Helper()
	r, err := New(t.TempDir(), Start{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Remove() })
	return r
}

func TestLostEventIsAnError(t *testing.T) {
	r := record(t)
	_ = r.events.f.Close()
	for range 1000 { // until the buffer is full
		r.Before(Before{Title: "click"})
	}
	if err := r.WriteZip(t.Context(), io.Discard, nil); !errors.Is(err, os.ErrClosed) {
		t.Errorf("got %v", err)
	}
}

func TestCleanLine(t *testing.T) {
	line := `{"type":"before","time":1012.125,"title":"a \"secret\" before","params":{"type":"secret","list":["secret",7,null,true]}}`
	hide := func(_ context.Context, text string) string {
		return strings.NewReplacer(`"secret"`, "***", "secret", "***", "before", "***").Replace(text)
	}
	got, err := cleanLine(t.Context(), []byte(line), hide)
	want := `{"params":{"list":["***",7,null,true],"type":"***"},"time":1012.125,"title":"a *** ***","type":"before"}` + "\n"
	if string(got) != want || err != nil {
		t.Errorf("got %s, %v", got, err)
	}
}

func TestNothingComesAfterClose(t *testing.T) {
	r := record(t)
	r.Close()
	r.Before(Before{})
	if err := r.events.Flush(); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(r.events.f.Name())
	if err != nil || bytes.Count(text, []byte("\n")) != 1 {
		t.Errorf("got %s, %v", text, err)
	}
}
