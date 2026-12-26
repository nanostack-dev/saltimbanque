package saltimbanque

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFileChooser(t *testing.T) {
	p := openPage(t)
	content(t, p, `<input type=file id=one><input type=file id=dir webkitdirectory><button onclick="const i = document.createElement('input'); i.type = 'file'; window.input = new WeakRef(i); i.click()">Open</button><iframe srcdoc="<input type=file>"></iframe>`)
	ctx := testContext(t)
	open := func(l *Locator) *FileChooser {
		t.Helper()
		c, err := p.FileChooser(ctx, func(ctx context.Context) error { return l.Click(ctx) })
		do(t, err)
		return c
	}

	c := open(p.Locator("#one"))
	equal(t, "text", c.Locator().String(), "fileChooserInput()")
	var id string
	do(t, c.Locator().Evaluate(ctx, "e => e.id", &id))
	equal(t, "input", id, "one")
	failsWith(t, c.SetFiles(ctx, File{Name: "a"}, File{Name: "b"}), ErrInvalid, "takes one file, not 2")
	failsWith(t, c.SetFiles(ctx, File{Path: t.TempDir()}), ErrInvalid, "takes files, not a directory")
	failsWith(t, c.SetFiles(ctx, File{Path: "missing.txt"}), ErrInvalid, "missing.txt")
	failsWith(t, c.SetFiles(ctx, File{Path: "a", Body: strings.NewReader("")}), ErrInvalid, "not both")

	dir := t.TempDir()
	do(t, os.WriteFile(filepath.Join(dir, "in.txt"), []byte("x"), 0o600))
	d := open(p.Locator("#dir"))
	do(t, d.SetFiles(ctx, File{Path: dir}))
	equal(t, "files of the directory", script[int](t, p, "document.querySelector('#dir').files.length"), 1)

	// The page holds this input nowhere else, and SetFiles works. The locator finds nothing.
	loose := open(p.Locator("button"))
	do(t, loose.SetFiles(ctx, File{Name: "a.txt", Body: strings.NewReader("hi")}))
	equal(t, "name", script[string](t, p, "window.input.deref().files[0].name"), "a.txt")
	failsWith(t, loose.Locator().Click(within(t, 300*time.Millisecond)), ErrNotFound)

	inner := open(p.FrameLocator("iframe").Locator("input"))
	content(t, p, "<p>next")
	failsWith(t, inner.SetFiles(ctx, File{Name: "a"}), ErrClosed, "the document that opened the file chooser is gone")

	_, err := p.FileChooser(within(t, 200*time.Millisecond), func(context.Context) error { return nil })
	errorHas(t, err, "file chooser", "timed out")
	p.browser.mu.Lock()
	if p.choosing != 0 || len(p.chooserWaiters) != 0 || p.wanted().Choosers {
		t.Error("the page still waits for file choosers")
	}
	p.browser.mu.Unlock()
}

// A function that waits for what the chooser causes must not stop the page.
func TestOnFileChooser(t *testing.T) {
	p := openPage(t)
	content(t, p, `<input type=file onchange="document.title = this.files[0].name">`)
	done := make(chan error, 8)
	l := p.OnFileChooser(func(c *FileChooser) {
		done <- c.SetFiles(testContext(t), File{Name: "a.txt"})
	})
	do(t, p.Locator("input").Click(testContext(t)))
	do(t, <-done)
	do(t, ExpectPage(p).ToHaveTitle(testContext(t), "a.txt"))
	l.Stop()
	do(t, p.Locator("input").Click(testContext(t)))
	script[any](t, p, "0")
	if len(done) != 0 {
		t.Error("the function was called after Stop")
	}

	// A page that closes ends the wait.
	go func() { _ = p.Close() }()
	_, err := p.FileChooser(testContext(t), func(context.Context) error { return nil })
	failsWith(t, err, ErrClosed)
}
