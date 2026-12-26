package saltimbanque

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const recordInput = `() => {
	window.log = [];
	for (const type of ['keydown', 'keyup', 'mousedown', 'mouseup'])
		addEventListener(type, e => log.push(type + ' ' + (e.key || e.button)), true);
}`

// What the test holds down stays down for the next try of an action, and is let go when an
// action of the mouse or the keyboard fails.
func TestKeysThatStayDown(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	fresh(t, p, `<button id=b>Go</button>`)
	do(t, p.Evaluate(testContext(t), recordInput, nil))
	keyboard, button := p.Keyboard(), p.Locator("#b")
	do(t, keyboard.Down(testContext(t), "Shift"))
	failsWith(t, p.Locator("#none").Click(within(t, time.Second), Modifiers("Alt")), ErrNotFound, "")

	// The first press misses, because the button moves just before it.
	p.hooks.beforePress = func() {
		p.hooks.beforePress = nil
		do(t, p.Evaluate(context.Background(), "() => { b.style.marginTop = '100px'; }", nil))
	}
	do(t, button.Click(testContext(t), Modifiers("Alt")))
	do(t, keyboard.Press(testContext(t), "KeyA"))
	do(t, keyboard.Up(testContext(t), "Shift"))
	equal(t, "last events", script[string](t, p, "log.slice(-3).join()"), "keydown A,keyup A,keyup Shift")

	do(t, p.Evaluate(testContext(t), "log.length = 0", nil))
	do(t, keyboard.Down(testContext(t), "x"))
	failsWith(t, button.Click(within(t, 300*time.Millisecond), Delay(time.Minute)), context.DeadlineExceeded, "while Delay held the button")
	eventually(t, "everything is let go", func() bool {
		return script[string](t, p, "log.join()") == "keydown x,mousedown 0,mouseup 0,keyup x"
	})
	do(t, button.Click(testContext(t)))
	failsWith(t, keyboard.Type(within(t, 100*time.Millisecond), "ab", Delay(time.Minute)), context.DeadlineExceeded, "while Delay held the button")
}

// Without scrolling, an element that only its iframe hides stays where it is too.
func TestNoScrollInIframe(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	fresh(t, p, `<div style="height: 3000px"></div><iframe srcdoc="<button>Go</button>"></iframe>`)
	button := p.FrameLocator("iframe").Locator("button")
	failsWith(t, button.Click(within(t, 500*time.Millisecond), NoScroll()), ErrNotReady, "outside of the viewport")
	equal(t, "scrolled", script[int](t, p, "scrollY"), 0)
	do(t, button.Click(testContext(t)))
	do(t, button.Click(testContext(t), NoScroll()))
}

func TestFilesOfDrop(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	do(t, os.WriteFile(path, []byte("a"), 0o600))
	large := filepath.Join(dir, "large")
	f, err := os.Create(large)
	do(t, err)
	do(t, f.Truncate(maxUpload+1))
	do(t, f.Close())
	for name, tt := range map[string]struct {
		data DropData
		want string
	}{
		"nothing":        {DropData{}, "needs Files or Text"},
		"no type":        {DropData{Text: map[string]string{"": "a"}}, "needs a type"},
		"a directory":    {DropData{Files: []File{{Path: dir}}}, "only files can be dropped"},
		"no such file":   {DropData{Files: []File{{Path: path + "x"}}}, "no such file"},
		"path and body":  {DropData{Files: []File{{Path: path, Body: strings.NewReader("")}}}, "a Path or a Body"},
		"too large":      {DropData{Files: []File{{Path: path}, {Path: large}}}, "more than 50 MB"},
		"without a name": {DropData{Files: []File{{Body: strings.NewReader("")}}}, "needs a Name"},
	} {
		t.Run(name, func(t *testing.T) { failsWith(t, p.Locator("body").Drop(testContext(t), tt.data), ErrInvalid, tt.want) })
	}
}
