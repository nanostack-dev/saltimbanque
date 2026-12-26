package saltimbanque

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSlowMo(t *testing.T) {
	t.Parallel()
	const pace = 200 * time.Millisecond
	p := pageOf(t, launchBrowser(t, SlowMo(pace)))
	content(t, p, `<button>a</button><input id=i><input id=c type=checkbox><select><option>a</select><input type=file id=f><p draggable=true>x</p>`)
	button, input, box, list := p.Locator("button"), p.Locator("#i"), p.Locator("#c"), p.Locator("select")
	key, mouse := p.Keyboard(), p.Mouse()
	took := func(run func(context.Context) error) time.Duration {
		begin := time.Now()
		do(t, run(testContext(t)))
		return time.Since(begin)
	}
	for name, run := range map[string]func(context.Context) error{
		"click": func(ctx context.Context) error { return button.Click(ctx) }, "double click": func(ctx context.Context) error { return button.DblClick(ctx) },
		"hover": func(ctx context.Context) error { return button.Hover(ctx) }, "focus": button.Focus, "blur": button.Blur, "scroll": button.ScrollIntoViewIfNeeded,
		"fill": func(ctx context.Context) error { return input.Fill(ctx, "a") }, "clear": func(ctx context.Context) error { return input.Clear(ctx) },
		"press": func(ctx context.Context) error { return input.Press(ctx, "a") }, "type": func(ctx context.Context) error { return input.PressSequentially(ctx, "a") },
		"select text": func(ctx context.Context) error { return input.SelectText(ctx) },
		"check":       func(ctx context.Context) error { return box.Check(ctx) }, "uncheck": func(ctx context.Context) error { return box.Uncheck(ctx) },
		"select":   func(ctx context.Context) error { _, err := list.SelectOption(ctx, Value("a")); return err },
		"upload":   func(ctx context.Context) error { return p.Locator("#f").SetInputFiles(ctx) },
		"dispatch": func(ctx context.Context) error { return button.DispatchEvent(ctx, "click", nil) },
		"drag":     func(ctx context.Context) error { return p.Locator("p").DragTo(ctx, button) },
		"key down": func(ctx context.Context) error { return key.Down(ctx, "a") }, "key up": func(ctx context.Context) error { return key.Up(ctx, "a") },
		"keys": func(ctx context.Context) error { return key.Type(ctx, "a") }, "insert text": func(ctx context.Context) error { return key.InsertText(ctx, "a") },
		"mouse move": func(ctx context.Context) error { return mouse.Move(ctx, 1, 1) }, "mouse click": func(ctx context.Context) error { return mouse.Click(ctx, 1, 1) },
		"mouse wheel": func(ctx context.Context) error { return mouse.Wheel(ctx, 1, 1) },
	} {
		if d := took(run); d < pace {
			t.Errorf("%s took %v", name, d)
		}
	}
	if d := took(func(ctx context.Context) error { _, err := p.Reload(ctx); return err }); d < pace {
		t.Errorf("reload took %v", d)
	}
	content(t, p, `<b>a</b>`)
	begin := time.Now()
	for range 20 {
		if n, err := p.Locator("b").Count(testContext(t)); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		do(t, Expect(p.Locator("b")).ToHaveText(testContext(t), "a"))
	}
	if d := time.Since(begin); d > 20*pace {
		t.Errorf("reads and expectations wait too: %v", d)
	}
}

// The end of the context ends the pause, and the action has worked.
func TestSlowMoEndsWithTheContext(t *testing.T) {
	t.Parallel()
	p := pageOf(t, launchBrowser(t, SlowMo(time.Minute)))
	short, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	begin := time.Now()
	do(t, p.Mouse().Move(short, 5, 5))
	if d := time.Since(begin); d < 2*time.Second || d > 30*time.Second {
		t.Errorf("the pause took %v", d)
	}
}

func TestWorkDir(t *testing.T) {
	t.Parallel()
	work := filepath.Join(t.TempDir(), "a", "work")
	b := launchBrowser(t, WorkDir(work))
	p := pageOf(t, b, RecordVideo())
	content(t, p, "a")
	if !strings.HasPrefix(p.Video().path, work) || !strings.HasPrefix(processOf(b).profile.userData(), work) {
		t.Errorf("the files are in %s", p.Video().path)
	}
	do(t, b.Close())
	if left, err := os.ReadDir(work); err != nil || len(left) > 0 {
		t.Errorf("left: %v, %v", left, err)
	}
	file := filepath.Join(t.TempDir(), "file")
	do(t, os.WriteFile(file, nil, 0o600))
	_, err := Launch(testContext(t), WorkDir(file))
	errorHas(t, err, "launch", "prepare the profile")
}
