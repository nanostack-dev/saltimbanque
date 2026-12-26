package saltimbanque

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

var update = flag.Bool("update", false, "write testdata/commands.txt")

const commandsHeader = `# What saltimbanque sends to the browser for each action, written by
#   go test -run TestCommandsOfAScript -update .
# A round trip is a command that the action waits for before it sends the next one.
# Commands that nobody waits for count only by name. A change that adds a round trip or
# a command to an action shows here: it makes the action slower for everybody.
`

// commandLog is a log that records which commands an action sends.
type commandLog struct {
	mu      sync.Mutex
	names   map[string]bool
	open    map[int64]int // commands without an answer, with their place in the chain
	replied map[int64]bool
	depth   int       // answers that the longest chain of commands has waited for
	search  time.Time // the last one for unwanted files
}

func (l *commandLog) Enabled(context.Context, slog.Level) bool { return true }
func (l *commandLog) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *commandLog) WithGroup(string) slog.Handler            { return l }

func (l *commandLog) Handle(_ context.Context, r slog.Record) error {
	var method string
	var id int64
	waited := false
	r.Attrs(func(a slog.Attr) bool {
		switch a.Key {
		case "method":
			method = a.Value.String()
		case "id":
			id = a.Value.Int64()
		case "waited":
			waited = true
		}
		return true
	})
	l.mu.Lock()
	defer l.mu.Unlock()
	switch r.Message {
	case "cdp send":
		l.names[method] = true
		// The caller of these waits too, but the answer goes through the dispatcher.
		waited = waited || strings.HasPrefix(method, "Target.create")
		// The search for unwanted files repeats this for as long as downloads are allowed.
		background := method == "Browser.getVersion" && l.depth > 0
		if background {
			l.search = time.Now()
		}
		place := 0
		if waited && !background {
			place = l.depth + 1
		}
		if l.replied[id] { // the log can turn the two around
			delete(l.replied, id)
			l.depth = max(l.depth, place)
		} else {
			l.open[id] = place
		}
	case "cdp reply":
		if place, ok := l.open[id]; ok {
			delete(l.open, id)
			l.depth = max(l.depth, place)
		} else {
			l.replied[id] = true
		}
	}
	return nil
}

func (l *commandLog) quiet() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.open) == 0
}

func (l *commandLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.names, l.open, l.replied, l.depth = map[string]bool{}, map[int64]int{}, map[int64]bool{}, 0
}

// cost is what one action has sent in one run.
type cost struct {
	trips int
	names map[string]bool
}

// TestCommandsOfAScript compares the commands of a fixed script with testdata/commands.txt.
// The exact list differs from run to run, because polls and late answers depend on time.
// So it takes the names that most of five runs have, and the fewest round trips: commands
// that several goroutines send at once can look like a longer chain, never like a shorter.
func TestCommandsOfAScript(t *testing.T) {
	if raceEnabled {
		t.Skip("with the race detector, commands sent side by side look like one after the other")
	}
	const runs = 5
	var actions []string
	costs := map[string][]cost{}
	for range runs {
		commandsOfARun(t, func(action string, c cost) {
			if !slices.Contains(actions, action) {
				actions = append(actions, action)
			}
			costs[action] = append(costs[action], c)
		})
	}
	var text strings.Builder
	text.WriteString(commandsHeader)
	for _, action := range actions {
		seen := map[string]int{}
		var trips []int
		for _, c := range costs[action] {
			trips = append(trips, c.trips)
			for name := range c.names {
				seen[name]++
			}
		}
		t.Logf("%s: %v", action, trips)
		maps.DeleteFunc(seen, func(_ string, n int) bool { return n <= runs/2 })
		fmt.Fprintf(&text, "\n%s: %d round trips\n", action, slices.Min(trips))
		for _, name := range slices.Sorted(maps.Keys(seen)) {
			fmt.Fprintf(&text, "\t%s\n", name)
		}
	}
	const file = "testdata/commands.txt"
	if *update {
		if err := os.WriteFile(file, []byte(text.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	got, wanted := strings.Split(text.String(), "\n\n"), strings.Split(string(want), "\n\n")
	for i := range max(len(got), len(wanted)) {
		var a, b string
		if i < len(got) {
			a = got[i]
		}
		if i < len(wanted) {
			b = wanted[i]
		}
		if strings.TrimSpace(a) != strings.TrimSpace(b) {
			t.Errorf("got\n%s\nwant\n%s", a, b)
		}
	}
}

func commandsOfARun(t *testing.T, done func(action string, c cost)) {
	s := startServer(t)
	s.Handle("/start", testserver.Route{Header: htmlHeader, Body: `<title>start</title>
		<button onclick="this.textContent = 'clicked'">press</button>
		<input id=name><input id=agree type=checkbox><input id=file type=file>
		<select><option>one</option><option>two</option></select>
		<a href=/empty.html target=_blank>open</a> <a href=/file>get</a>
		<button onclick="this.textContent = confirm('sure?')">ask</button>
		<p>a text</p>`})
	s.Handle("/scripted", testserver.Route{Header: htmlHeader, Body: `<p><button>press</button></p>
		<script>document.querySelector('p').addEventListener('click', e => { e.target.textContent = 'clicked' })</script>`})
	s.Handle("/drag", testserver.Route{Header: htmlHeader, Body: `<p draggable=true ondragstart="event.dataTransfer.setData('text/plain', 'x')">drag</p>
		<div ondragover="event.preventDefault()" ondrop="event.preventDefault(); this.textContent = 'dropped'">here</div>`})
	s.Handle("/outer", testserver.Route{Header: htmlHeader, Body: `<iframe width=300 height=200 src="` + s.Cross + `/inner"></iframe>`})
	s.Handle("/inner", testserver.Route{Header: htmlHeader, Body: `<button onclick="this.textContent = 'clicked'">inside</button><input>`})
	s.Handle("/file", testserver.Route{Header: map[string]string{"Content-Disposition": "attachment; filename=a.txt"}, Body: "content"})
	upload := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(upload, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	log := &commandLog{}
	log.reset()
	step := func(action string, run func(ctx context.Context) error) {
		t.Helper()
		if err := run(testContext(t)); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		eventually(t, "the browser has answered everything", log.quiet)
		log.mu.Lock()
		c := cost{log.depth, log.names}
		log.mu.Unlock()
		done(action, c)
		log.reset()
	}

	var b *Browser
	var p *Page
	step("launch", func(ctx context.Context) (err error) {
		b, err = launchTest(ctx, WithChromium(ChromiumOptions{Args: []string{"--site-per-process"}}), Logger(slog.New(log)))
		return err
	})
	t.Cleanup(func() { b.Close() })
	step("open a page", func(ctx context.Context) (err error) {
		// Then the time since the load does not count: the page with a script waits for its
		// listener, and the others wait for nothing.
		p, err = b.NewPage(ctx, HydrationGrace(time.Minute))
		return err
	})
	visit := func(path string) func(context.Context) error {
		return func(ctx context.Context) error { _, err := p.Goto(ctx, s.Prefix+path); return err }
	}
	clickOn := func(selector string) func(context.Context) error {
		return func(ctx context.Context) error { return p.Locator(selector).Click(ctx) }
	}
	step("goto", visit("/start"))
	step("click", clickOn("button >> nth=0"))
	step("fill", func(ctx context.Context) error { return p.Locator("#name").Fill(ctx, "Ada") })
	step("type", func(ctx context.Context) error { return p.Locator("#name").PressSequentially(ctx, "bc") })
	step("press a chord", func(ctx context.Context) error { return p.Locator("#name").Press(ctx, "Shift+A") })
	step("check", func(ctx context.Context) error { return p.Locator("#agree").Check(ctx) })
	step("select", func(ctx context.Context) error {
		_, err := p.Locator("select").SelectOption(ctx, Label("two"))
		return err
	})
	step("upload", func(ctx context.Context) error { return p.Locator("#file").SetInputFiles(ctx, File{Path: upload}) })
	step("upload with a file chooser", func(ctx context.Context) error {
		c, err := p.FileChooser(ctx, clickOn("#file"))
		if err != nil {
			return err
		}
		return c.SetFiles(ctx, File{Path: upload})
	})
	step("expect", func(ctx context.Context) error { return Expect(p.Locator("p")).ToHaveText(ctx, "a text") })
	overlay := p.AddLocatorHandler(p.GetByRole("dialog"), func(context.Context, *Locator) error { return nil })
	step("expect with an overlay to look for", func(ctx context.Context) error { return Expect(p.Locator("p")).ToHaveText(ctx, "a text") })
	overlay.Stop()
	step("evaluate on an element", func(ctx context.Context) error { return p.Locator("p").Evaluate(ctx, "e => e.id", nil) })
	step("move the mouse", func(ctx context.Context) error { return p.Mouse().Move(ctx, 5, 5) })
	step("screenshot", func(ctx context.Context) error { _, err := p.Screenshot(ctx); return err })
	step("screenshot with a covered text", func(ctx context.Context) error { _, err := p.Screenshot(ctx, MaskText("a text")); return err })
	step("expect a picture", func(ctx context.Context) error {
		return ExpectPage(p).Not().ToHaveScreenshot(ctx, whitePicture(t, 9, 9))
	})
	step("popup", func(ctx context.Context) error {
		popup, err := p.Popup(ctx, clickOn("text=open"))
		if err != nil {
			return err
		}
		return popup.WaitForLoadState(ctx, Load)
	})
	step("download", func(ctx context.Context) error {
		d, err := p.Download(ctx, clickOn("text=get"))
		if err != nil {
			return err
		}
		if err := d.SaveAs(ctx, filepath.Join(t.TempDir(), "a.txt")); err != nil {
			return err
		}
		eventually(t, "the search for unwanted files has ended", func() bool {
			log.mu.Lock()
			defer log.mu.Unlock()
			return !log.search.IsZero() && time.Since(log.search) > time.Second
		})
		return nil
	})
	p.OnDialog(func(d *Dialog) error { return d.Accept() })
	step("click that opens a dialog", clickOn("text=ask"))
	step("goto with an iframe of another site", visit("/outer"))
	step("click in an iframe of another process", func(ctx context.Context) error { return p.FrameLocator("iframe").Locator("button").Click(ctx) })
	step("fill in an iframe of another process", func(ctx context.Context) error {
		return p.FrameLocator("iframe").Locator("input").Fill(ctx, "Ada")
	})
	step("goto a page with a script", visit("/scripted"))
	step("click where a script listens", clickOn("button"))
	step("goto a page with a native drag", visit("/drag"))
	step("drag", func(ctx context.Context) error {
		if err := p.Locator("p").DragTo(ctx, p.Locator("div")); err != nil {
			return err
		}
		return Expect(p.Locator("div")).ToHaveText(ctx, "dropped")
	})
	step("reload", func(ctx context.Context) error { _, err := p.Reload(ctx); return err })
	step("go back", func(ctx context.Context) error { _, err := p.GoBack(ctx); return err })
	step("go forward", func(ctx context.Context) error { _, err := p.GoForward(ctx); return err })
	step("storage state", func(ctx context.Context) error { _, err := p.Context().StorageState(ctx); return err })
	step("close the page", func(context.Context) error { return p.Close() })
	step("open a page with a touch screen", func(ctx context.Context) (err error) {
		if p, err = b.NewPage(ctx, HydrationGrace(time.Minute), Touch()); err != nil {
			return err
		}
		return visit("/start")(ctx)
	})
	step("tap", func(ctx context.Context) error { return p.Locator("button >> nth=0").Tap(ctx) })
}
