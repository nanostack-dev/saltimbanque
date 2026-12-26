package saltimbanque

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// AddSecrets covers a text that nobody types: in errors, their notes, the log and pictures.
func TestAddSecrets(t *testing.T) {
	const secret = "tok-hunter2"
	s := startServer(t)
	var log syncBuffer
	b := launchBrowser(t, Logger(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	p := pageOf(t, b)
	content(t, p, "<body style='margin:0;font:40px monospace'><p>"+secret+"</p>")
	open := darkPixels(shot(t, p))
	p.Context().AddSecrets("", "other", secret)
	covered := shot(t, p)
	if darkPixels(covered) != 0 || open == 0 {
		t.Errorf("%d dark pixels before, %d after", open, darkPixels(covered))
	}
	other, err := p.Context().NewPage(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	content(t, other, "<p>"+secret+"</p>")
	equal(t, "in another page of the context", darkPixels(shot(t, other)), 0)

	p.OnDialog(func(*Dialog) error { return errors.New("no idea what to do with " + secret) })
	script[any](t, p, "alert(1)")
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	first := p.GetByText(secret).Nth(3).Click(short)
	errorHas(t, first, "***", "note: ")
	_, notFound := p.Goto(testContext(t), "http://"+secret+".localhost:1/reset/"+secret)
	errorHas(t, notFound, "***.localhost:1/reset/***")
	if _, err := p.Goto(testContext(t), s.Prefix+"/empty.html/"+secret); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{first.Error(), notFound.Error(), log.String()} {
		if strings.Contains(text, "hunter2") {
			t.Errorf("found the secret in %.2000s", text)
		}
	}
	if !strings.Contains(log.String(), "http://***.localhost:1") || !strings.Contains(log.String(), "no idea what to do with ***") {
		t.Errorf("the log misses what it should have: %s", log.String())
	}
	m, err := Next(testContext(t), p.OnConsole, func(ctx context.Context) error { return p.Evaluate(ctx, "text => console.log(text)", nil, secret) }, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "what the program asks for", m.Text, secret)
}

// What comes close to a locator can be an element with a part of a secret.
func TestSecretOverSeveralElements(t *testing.T) {
	p := openPage(t)
	content(t, p, `<label for=i>horse</label><input id=i value=a><p>cor<wbr>rect <b>horse</b> battery</p><p>a <i>horses</i>`)
	p.Context().AddSecrets("correct horse battery")
	short, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	err := p.GetByText("horse!").Click(short)
	errorHas(t, err, `"***"`, `"horses"`)
	if strings.Contains(err.Error(), `getByText("horse")`) {
		t.Error(err)
	}
}

// So can the element that is in the way.
func TestCoverWithAPartOfASecret(t *testing.T) {
	p := openPage(t)
	content(t, p, `<button>Pay</button><p style="position:fixed; inset:0; margin:0">correct <b style="position:absolute; inset:0">horse</b> battery</p>`)
	click := func() error {
		short, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		return p.GetByRole("button").Click(short)
	}
	errorHas(t, click(), `<b>horse</b>`)
	p.Context().AddSecrets("correct horse battery")
	errorHas(t, click(), `<b>***</b>`)
}

// A page can name its elements at any length. The error is short, and a secret that the
// cut goes through is not in it.
func TestLongNamesOfElements(t *testing.T) {
	t.Parallel()
	const secret = "sk_live_9f8e7d6c5b4a"
	p := openPage(t)
	p.Context().AddSecrets(secret)
	for _, name := range []string{"id", "class", "data-testid", "title"} {
		for _, before := range []int{40, 85, 95, 280, 285, 290} {
			fresh(t, p, `<button></button><button></button>`)
			script[any](t, p, "([name, value]) => { for (const e of document.querySelectorAll('button')) e.setAttribute(name, value) }", []string{name, strings.Repeat("x", before) + secret + strings.Repeat("y", 100_000)})
			for _, l := range []*Locator{p.Locator("button"), p.GetByRole("button", Name("other"))} {
				err := l.Click(within(t, 100*time.Millisecond))
				if err == nil {
					t.Fatal("no error")
				}
				if text := err.Error(); len(text) > 2000 || strings.Contains(text, secret[:4]) {
					t.Errorf("%s after %d: %d bytes: %.900s", name, before, len(text), text)
				}
			}
		}
	}
}
