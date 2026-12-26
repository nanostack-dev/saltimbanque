package saltimbanque

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/proctree"
	"github.com/nanostack-dev/saltimbanque/internal/profile"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

// privateTemp gives the test its own temporary directory, so that profiles of
// other tests do not count.
func privateTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", dir)
	return dir
}

// browserProcesses lists the processes whose command line mentions dir.
func browserProcesses(t *testing.T, dir string) []string {
	t.Helper()
	out, err := exec.Command("ps", "-axww", "-o", "pid=,stat=,command=").Output()
	if err != nil {
		t.Skip("no ps: ", err)
	}
	var found []string
	for line := range strings.Lines(string(out)) {
		if strings.Contains(line, dir) && !strings.Contains(line, " ps ") {
			found = append(found, strings.TrimSpace(line))
		}
	}
	return found
}

func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "saltimbanque-") {
			names = append(names, e.Name())
		}
	}
	return names
}

func unixOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix processes")
	}
}

func TestFiftyLaunches(t *testing.T) {
	unixOnly(t)
	dir := privateTemp(t)
	before := runtime.NumGoroutine()
	for i := range 50 {
		b, err := launchTest(testContext(t))
		if err != nil {
			t.Fatal(i, err)
		}
		if i%5 == 0 {
			p := pageOf(t, b)
			content(t, p, "<p>x")
		}
		if i%7 == 0 {
			proctree.Kill(processOf(b).cmd.Process) // it can also go away by itself
		}
		if err := b.Close(); err != nil {
			t.Fatal(i, err)
		}
		if err := b.Close(); err != nil {
			t.Fatal("second close", err)
		}
	}
	if left := browserProcesses(t, dir); len(left) > 0 {
		t.Errorf("processes are left: %q", left)
	}
	if left := leftovers(t, dir); len(left) > 0 {
		t.Errorf("directories are left: %q", left)
	}
	eventually(t, "goroutines end", func() bool { return runtime.NumGoroutine() <= before+3 })
}

const helperVariable = "SALTIMBANQUE_TEST_HELPER"

// TestHelperProcess is the parent that TestParentIsKilled kills. It is no test.
func TestHelperProcess(t *testing.T) {
	if os.Getenv(helperVariable) == "" {
		t.Skip("run by TestParentIsKilled")
	}
	b, err := launchTest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.NewPage(context.Background()); err != nil {
		t.Fatal(err)
	}
	fmt.Println("profile", processOf(b).profile.Dir)
	select {}
}

func TestParentIsKilled(t *testing.T) {
	unixOnly(t)
	dir := privateTemp(t)
	launchBrowser(t).Close() // skips without a browser
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), helperVariable+"=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(out)
	profileDir := ""
	for profileDir == "" && lines.Scan() {
		profileDir, _ = strings.CutPrefix(lines.Text(), "profile ")
	}
	if len(browserProcesses(t, dir)) == 0 {
		t.Fatal("the helper has no browser")
	}
	profile.RemoveOrphans("")
	if _, err := os.Stat(profileDir); err != nil {
		t.Fatal("the janitor removed a profile in use")
	}
	if err := cmd.Process.Kill(); err != nil { // SIGKILL: no code of ours runs
		t.Fatal(err)
	}
	_ = cmd.Wait()
	end := time.Now().Add(2 * time.Second)
	for len(browserProcesses(t, dir)) > 0 {
		if time.Now().After(end) {
			t.Fatalf("processes are left: %q", browserProcesses(t, dir))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(profileDir); err != nil {
		t.Fatal("the profile was expected to stay until the next launch")
	}
	b := launchBrowser(t)
	if _, err := os.Stat(profileDir); !os.IsNotExist(err) {
		t.Errorf("the next launch did not remove the old profile: %v", err)
	}
	if _, err := os.Stat(processOf(b).profile.Dir); err != nil {
		t.Errorf("the new profile: %v", err)
	}
}

func TestJanitorDrafts(t *testing.T) {
	dir := privateTemp(t)
	for name, age := range map[string]time.Duration{profile.DraftPrefix + "new": 0, profile.DraftPrefix + "old": 2 * profile.DraftAge, "other": 2 * profile.DraftAge, profile.Prefix + "unlocked": 2 * profile.DraftAge} {
		path := filepath.Join(dir, name)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, time.Time{}, time.Now().Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	profile.RemoveOrphans("")
	for name, stays := range map[string]bool{"new": true, "old": false} {
		_, err := os.Stat(filepath.Join(dir, profile.DraftPrefix+name))
		equal(t, name+" draft stays", err == nil, stays)
	}
	if _, err := os.Stat(filepath.Join(dir, "other")); err != nil {
		t.Error("a directory of somebody else is gone")
	}
}

// A recording has the requests as they were sent, with their secrets. So it must be where the next
// browser removes what a killed program has left.
func TestRecordingsOfAClientAreInAProfile(t *testing.T) {
	unixOnly(t)
	dir := privateTemp(t)
	api, err := NewAPI(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	har := filepath.Join(t.TempDir(), "a.har")
	if err := errors.Join(api.Tracing().Start(testContext(t)), api.Tracing().StartHAR(testContext(t), har)); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), profile.Prefix) {
		t.Errorf("while it records: %v, %v", entries, err)
	}
	if err := api.Close(); err != nil {
		t.Fatal(err)
	}
	if entries, err = os.ReadDir(dir); err != nil || len(entries) > 0 {
		t.Errorf("left: %v, %v", entries, err)
	}
	if err := api.Tracing().StartHAR(testContext(t), har); !errors.Is(err, ErrClosed) {
		t.Errorf("after Close: %v", err)
	}
}

// Full Chromium keeps its socket in a directory of its own.
func TestKilledBrowserLeavesNothing(t *testing.T) {
	unixOnly(t)
	dir := privateTemp(t)
	for range 3 {
		b, err := launchTest(testContext(t))
		if err != nil {
			t.Fatal(err)
		}
		proctree.Kill(processOf(b).cmd.Process)
		if err := b.Close(); err != nil {
			t.Error(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) > 0 {
		t.Errorf("left: %v, %v", entries, err)
	}
}

func TestProfileRemovesSocket(t *testing.T) {
	unixOnly(t)
	dir := privateTemp(t)
	for name, files := range map[string][]string{
		"org.chromium.Chromium.Ab12": {"SingletonSocket", "SingletonCookie"},
		"of somebody else":           {"SingletonSocket", "letter.txt"},
	} {
		p, err := profile.New("", "")
		if err != nil {
			t.Fatal(err)
		}
		place := filepath.Join(dir, name)
		if err := os.Mkdir(place, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if err := os.WriteFile(filepath.Join(place, file), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(filepath.Join(place, "SingletonSocket"), filepath.Join(p.UserData(), "SingletonSocket")); err != nil {
			t.Fatal(err)
		}
		if err := p.Remove(); err != nil {
			t.Error(err)
		}
		_, err = os.Stat(filepath.Join(place, files[1]))
		equal(t, name+": "+files[1]+" stays", err == nil, files[1] == "letter.txt")
	}
}

// A page can ask for a new blocked address again and again.
func TestRefusalsAreLimited(t *testing.T) {
	n, err := startPolicy(&launchConfig{dial: func(_ context.Context, _, addr string) (net.Conn, error) {
		return nil, fmt.Errorf("%w: %s", ErrBlocked, addr)
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer n.close()
	proxy := &url.URL{Scheme: "http", Host: n.proxy.Addr()}
	client := http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	const asked = 1500
	address := func(i int) string { return fmt.Sprintf("http://%d.example/", i) }
	for i := range asked {
		res, err := client.Get(address(i))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
	remembered := 0
	for i := range asked {
		if n.refusal(address(i)) != nil {
			remembered++
		}
	}
	if remembered == 0 || remembered > 1024 || n.refusal(address(asked-1)) == nil {
		t.Errorf("%d of %d refusals are kept", remembered, asked)
	}
}

func TestBrowserIsKilled(t *testing.T) {
	unixOnly(t)
	s := startServer(t)
	s.Handle("/stall.html", testserver.Route{Stall: true})
	for name, step := range map[string]func(context.Context, *Page) error{
		"goto":     func(ctx context.Context, p *Page) error { _, err := p.Goto(ctx, s.Prefix+"/stall.html"); return err },
		"evaluate": func(ctx context.Context, p *Page) error { return p.Evaluate(ctx, "new Promise(() => {})", nil) },
		"wait":     func(ctx context.Context, p *Page) error { return p.WaitForURL(ctx, "**/never") },
		"popup": func(ctx context.Context, p *Page) error {
			_, err := p.Popup(ctx, func(context.Context) error { return nil })
			return err
		},
		"screenshot": func(ctx context.Context, p *Page) error {
			var err error
			for err == nil {
				_, err = p.Screenshot(ctx)
			}
			return err
		},
		"type": func(ctx context.Context, p *Page) error { return p.Keyboard().Type(ctx, strings.Repeat("a", 100000)) },
		"new page": func(ctx context.Context, p *Page) error {
			var err error
			for err == nil {
				_, err = p.browser.NewPage(ctx)
			}
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := openPage(t)
			content(t, p, "<input autofocus>")
			result := make(chan error, 1)
			go func() { result <- step(testContext(t), p) }()
			time.Sleep(100 * time.Millisecond)
			proctree.Kill(processOf(p.browser).cmd.Process)
			select {
			case err := <-result:
				if !errors.Is(err, ErrClosed) {
					t.Errorf("got %v", err)
				}
				errorHas(t, err, "browser process ended")
			case <-time.After(2 * time.Second):
				t.Error("no error within 2 s")
			}
			equal(t, "page closed", p.Closed(), true)
			if _, err := p.browser.NewPage(testContext(t)); !errors.Is(err, ErrClosed) {
				t.Errorf("new page of a dead browser: %v", err)
			}
		})
	}
}

func TestCloseEndsWaits(t *testing.T) {
	s := startServer(t)
	s.Handle("/hang", testserver.Route{Stall: true})
	p := openPage(t)
	content(t, p, "text")
	script[any](t, p, "url => { const f = document.createElement('iframe'); f.src = url; document.body.append(f); return 0 }", s.Prefix+"/hang")
	results := make(chan error, 3) // PA-042
	go func() { results <- p.Evaluate(testContext(t), "new Promise(() => {})", nil) }()
	go func() { results <- p.frames()[1].eval(testContext(t), mainWorld, "new Promise(() => {})", nil) }()
	go func() { results <- p.WaitForURL(testContext(t), "**/never") }()
	time.Sleep(50 * time.Millisecond)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	for range cap(results) {
		select {
		case err := <-results:
			if !errors.Is(err, ErrClosed) && !errors.Is(err, errFrameGone) {
				t.Errorf("got %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("hangs")
		}
	}
	if err := p.Close(); err != nil {
		t.Error("second close:", err)
	}
	if _, err := p.Goto(testContext(t), s.Prefix); !errors.Is(err, ErrClosed) {
		t.Errorf("goto of a closed page: %v", err)
	}
}

// What fails because the program closes the page or the context says so.
func TestClosedByTheProgram(t *testing.T) {
	s := startServer(t)
	s.Handle("/never", testserver.Route{Stall: true})
	b := launchBrowser(t)
	for name, closeIt := range map[string]func(*Page) error{
		"page":    func(p *Page) error { return p.Close() },
		"context": func(p *Page) error { return p.Context().Close() },
	} {
		c, err := b.NewContext(testContext(t))
		if err != nil {
			t.Fatal(err)
		}
		p, err := c.NewPage(testContext(t))
		if err != nil {
			t.Fatal(err)
		}
		result := make(chan error, 1)
		go func() {
			_, err := p.Goto(testContext(t), s.Prefix+"/never")
			result <- err
		}()
		eventually(t, "the request is under way", func() bool {
			b.mu.Lock()
			defer b.mu.Unlock()
			return p.main.pending != nil
		})
		if err := closeIt(p); err != nil {
			t.Error(err)
		}
		if err := <-result; !errors.Is(err, ErrClosed) {
			t.Errorf("goto while the %s closes: %v", name, err)
		}
		if err := c.Close(); err != nil {
			t.Error(err)
		}
		if _, err := c.NewPage(testContext(t)); !errors.Is(err, ErrClosed) {
			t.Errorf("new page of a closed context: %v", err)
		}
		if _, err := c.StorageState(testContext(t)); !errors.Is(err, ErrClosed) {
			t.Errorf("storage state of a closed context: %v", err)
		}
	}
}

func TestVersion(t *testing.T) {
	if v := launchBrowser(t).Version(); !regexp.MustCompile(`^\d+(\.\d+)+$`).MatchString(v) {
		t.Errorf("version %q", v)
	}
}

// A context or page whose creation was given up does not stay.
func TestCancelledCreation(t *testing.T) {
	b := launchBrowser(t)
	var group sync.WaitGroup
	for worker := range 4 {
		group.Go(func() {
			for i := range 25 {
				ctx, cancel := context.WithTimeout(t.Context(), time.Duration(100*i+25*worker)*time.Microsecond)
				if c, err := b.NewContext(ctx); err == nil {
					_ = c.Close()
				}
				cancel()
			}
		})
	}
	group.Wait()
	b.mu.Lock()
	equal(t, "contexts", len(b.contexts), 0)
	b.mu.Unlock()

	c, err := b.NewContext(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		ctx, cancel := context.WithTimeout(t.Context(), time.Duration(i)*300*time.Microsecond)
		if p, err := c.NewPage(ctx); err == nil {
			_ = p.Close()
		}
		cancel()
	}
	eventually(t, "no page is left", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(c.pages) == 0
	})
	if _, err := c.NewPage(testContext(t)); err != nil {
		t.Errorf("a new page after cancelled ones: %v", err)
	}
}

// Full Chromium 148 forgets to close a page that commits a navigation at that
// moment. The headless shell does not, but there a second command that comes too
// soon keeps the page open.
func TestCloseDuringNavigation(t *testing.T) {
	s := startServer(t)
	b := launchBrowser(t)
	c, err := b.NewContext(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			for i := range 5 {
				p, err := c.NewPage(testContext(t))
				if err != nil {
					t.Error(err)
					return
				}
				_, _ = p.Goto(testContext(t), s.Prefix+"/empty.html")
				_ = p.Evaluate(testContext(t), "u => { location.href = u }", nil, s.Prefix+"/title.html")
				time.Sleep(time.Duration(2*i) * time.Millisecond)
				start := time.Now()
				if err := p.Close(); err != nil {
					t.Error(err)
				}
				if d := time.Since(start); d > 3*time.Second {
					t.Errorf("close took %s", d)
				}
			}
		})
	}
	group.Wait()
	equal(t, "open pages", len(c.Pages()), 0)
}

func TestCloseOfBusyPage(t *testing.T) {
	b := launchBrowser(t)
	p := pageOf(t, b)
	go func() { _ = p.Evaluate(testContext(t), "for (;;) {}", nil) }()
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	if err := p.Close(); err != nil {
		t.Error(err)
	}
	if err := b.Close(); err != nil {
		t.Error(err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("close took %s", d)
	}
}

func TestCrash(t *testing.T) {
	s := startServer(t)
	b := launchBrowser(t)
	p := pageOf(t, b)
	openAt(t, p, s.Prefix+"/empty.html")
	other := pageOf(t, b)
	pending := make(chan error, 1)
	go func() { pending <- p.Evaluate(testContext(t), "new Promise(() => {})", nil) }()
	time.Sleep(30 * time.Millisecond)
	go func() { _, _ = p.Goto(testContext(t), "chrome://crash") }() // ER-014
	start := time.Now()
	if err := <-pending; !errors.Is(err, ErrCrashed) {
		t.Errorf("pending script: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the crash was noticed after %s", d)
	}
	equal(t, "closed", p.Closed(), true)
	ctx := testContext(t)
	_, gotoErr := p.Goto(ctx, s.Prefix+"/empty.html") // ER-015
	_, reloadErr := p.Reload(ctx)
	_, shotErr := p.Screenshot(ctx)
	for name, err := range map[string]error{
		"evaluate": p.Evaluate(ctx, "1", nil), "goto": gotoErr, "reload": reloadErr, "screenshot": shotErr,
		"press": p.Keyboard().Press(ctx, "a"), "load state": p.WaitForURL(ctx, "**/x"),
	} {
		if !errors.Is(err, ErrCrashed) {
			t.Errorf("%s after the crash: %v", name, err)
		}
	}
	equal(t, "another page works", script[int](t, other, "1"), 1)
	if err := p.Close(); err != nil { // ER-020
		t.Error(err)
	}
}

func TestLaunchFailures(t *testing.T) {
	unixOnly(t)
	dir := privateTemp(t)
	ctx := testContext(t)
	if _, err := Launch(ctx, Executable("/does/not/exist")); !errors.Is(err, ErrInvalid) {
		t.Errorf("missing program: %v", err)
	}
	stub := func(body string) string {
		path := filepath.Join(t.TempDir(), "browser")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	_, err := Launch(ctx, Executable(stub("echo cannot start >&2; exit 3")))
	errorHas(t, err, "launch", "cannot start", "exit status 3")
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = Launch(short, Executable(stub("echo thinking; sleep 60 & sleep 60")))
	errorHas(t, err, "did not answer in time", "thinking")
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("a browser that hangs was given up after %s", d)
	}
	for _, arg := range []string{"--user-data-dir=/x", "--remote-debugging-port=1", "url"} {
		if _, err := Launch(ctx, WithChromium(ChromiumOptions{Args: []string{arg}})); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", arg, err)
		}
	}
	if _, err := Launch(ctx, Use("firefox")); !errors.Is(err, ErrUnsupported) {
		t.Errorf("an unknown browser: %v", err)
	}
	t.Setenv("SALTIMBANQUE_CHROMIUM", "/missing")
	if _, err := Launch(ctx, Use(Chromium)); !errors.Is(err, ErrInvalid) {
		t.Errorf("a wrong variable must not be skipped: %v", err)
	}
	if left := browserProcesses(t, dir); len(left) > 0 {
		t.Errorf("processes are left: %q", left)
	}
	if left := leftovers(t, dir); len(left) > 0 {
		t.Errorf("directories are left: %q", left)
	}
}

// A container often refuses the sandbox. Then the error has to say what to change.
func TestSandbox(t *testing.T) {
	testserver.Browser(t)
	b, err := launchTest(testContext(t), WithChromium(ChromiumOptions{Sandbox: true}), WithChromium(ChromiumOptions{Args: []string{"--lang=fr"}}))
	if err != nil {
		errorHas(t, err, "allow user namespaces or leave out Sandbox of WithChromium")
		return
	}
	t.Cleanup(func() { b.Close() })
	if args := processOf(b).cmd.Args; slices.Contains(args, "--no-sandbox") || !slices.Contains(args, "--lang=fr") {
		t.Errorf("the options are not all there: %q", args)
	}
	equal(t, "script", script[int](t, pageOf(t, b), "1 + 1"), 2)
}

// Frames come thousands of times a second. Each press must still arrive once, also on a
// target that a timer moves and on one that is replaced all the time. When the timer comes
// between press and release, the browser makes no click, and the note must say so.
func TestFastFrames(t *testing.T) {
	p := pageOf(t, launchBrowser(t, WithChromium(ChromiumOptions{FastFrames: true})), HydrationGrace(0))
	fresh(t, p, `<style>button { position: absolute } @keyframes turn { to { transform: rotate(1turn) } } i { display: block; animation: turn 1s linear infinite }</style>
		<i>x</i><button id=moved>moved</button><div id=box><button id=new>new</button></div>
		<script>
			window.hits = { pointerdown: { moved: 0, new: 0 }, click: { moved: 0, new: 0 } };
			for (const type in hits)
				addEventListener(type, e => { if (e.target.id in hits[type]) hits[type][e.target.id]++; });
			let step = 0;
			setInterval(() => { moved.style.left = 200 + (++step % 40 < 20 ? step % 20 * 10 : 0) + 'px'; }, 16);
			setInterval(() => { box.innerHTML = '<button id=new style="top: 100px">new</button>'; }, 25);
		</script>`)
	frames := script[int](t, p, `new Promise(done => { let n = 0; const count = () => { n++; requestAnimationFrame(count); }; count(); setTimeout(() => done(n), 500); })`)
	if frames < 100 {
		t.Errorf("%d frames in half a second", frames)
	}
	const times = 100
	lost := 0
	for range times {
		do(t, p.Locator("#moved").Click(testContext(t)))
		do(t, p.Locator("#new").Click(testContext(t)))
		p.browser.mu.Lock()
		if strings.Contains(p.lostClick.note, "replaced or removed the element before the button was released") {
			lost++
		}
		p.browser.mu.Unlock()
	}
	t.Logf("%d clicks had their element replaced between press and release", lost)
	equal(t, "what the page saw", script[string](t, p, "JSON.stringify(hits)"),
		fmt.Sprintf(`{"pointerdown":{"moved":%d,"new":%[1]d},"click":{"moved":%[1]d,"new":%d}}`, times, times-lost))
}

func TestBrowserEnvironment(t *testing.T) {
	t.Setenv("SALTIMBANQUE_TEST_SECRET", "x")
	t.Setenv("LC_ALL", "C")
	env := browserEnv(&launchConfig{})
	for _, kv := range env {
		if strings.Contains(kv, "SECRET") {
			t.Errorf("passed on: %s", kv)
		}
	}
	if !slices.Contains(env, "LC_ALL=C") {
		t.Error("the language is missing")
	}
	if got := browserEnv(&launchConfig{env: []string{"A=1"}}); !slices.Equal(got, []string{"A=1"}) {
		t.Errorf("Env option: %q", got)
	}
}

func TestLoggerHidesText(t *testing.T) {
	var log syncBuffer
	b := launchBrowser(t, Logger(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	p := pageOf(t, b, Headers(http.Header{"X-Token": {"hush-1"}}))
	content(t, p, "<input>")
	script[any](t, p, "document.querySelector('input').focus(), 0")
	ctx := testContext(t)
	if err := p.insertText(ctx, "hush-2"); err != nil {
		t.Fatal(err)
	}
	if err := p.Keyboard().Type(ctx, "~"); err != nil {
		t.Fatal(err)
	}
	equal(t, "typed", script[string](t, p, "document.querySelector('input').value"), "hush-2~")
	p.OnDialog(func(d *Dialog) error { return d.Accept("hush-3") })
	script[any](t, p, "prompt()")
	text := log.String()
	if strings.Contains(text, "hush") || strings.Contains(text, "~") {
		t.Error("the log shows typed text")
	}
	if !strings.Contains(text, "Input.insertText") || !strings.Contains(text, "took=") {
		t.Error("the log misses the traffic")
	}
}

// A secret that a form sends comes back in addresses.
func TestSecretInAddresses(t *testing.T) {
	s := startServer(t)
	s.Handle("/form.html", testserver.Route{Header: htmlHeader, Body: `<form action=/next.html><input name=pw><button>Go</button></form>`})
	s.Handle("/file", testserver.Route{Header: map[string]string{"Content-Type": "application/octet-stream"}, Body: "Hello world", Endless: true})
	s.Handle("/next.html", testserver.Route{Header: htmlHeader, Body: `<script>console.log(location.href); history.replaceState(0, '', location.href + '&again#' + location.search)</script>`})
	var log syncBuffer
	b := launchBrowser(t, Logger(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	p := pageOf(t, b)
	for _, secret := range []string{"hunter2hunter2", `p@"ss w0rd/42%é`} {
		openAt(t, p, s.Prefix+"/form.html")
		if err := p.Locator("input").Fill(testContext(t), secret, Secret()); err != nil {
			t.Fatal(err)
		}
		if err := p.Locator("button").Click(testContext(t)); err != nil {
			t.Fatal(err)
		}
		other, err := p.Context().NewPage(testContext(t)) // a secret of the context
		if err != nil {
			t.Fatal(err)
		}
		openAt(t, other, p.URL())
		short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		_, popupErr := other.Popup(short, func(context.Context) error { return nil })
		download, err := p.Download(testContext(t), func(ctx context.Context) error {
			return p.Evaluate(ctx, "() => { location.href = '/file' + location.search + '&' }", nil)
		})
		if err != nil {
			t.Fatal(err)
		}
		_, downloadErr := download.Open(short)
		for name, err := range map[string]error{
			"expect":    ExpectPage(p).ToHaveURL(short, "**/other"),
			"evaluate":  p.Evaluate(testContext(t), "() => { throw new Error(location.href + decodeURIComponent(location.href)) }", nil),
			"near miss": p.Locator("nothing").Click(short),
			"popup":     popupErr,
			"download":  downloadErr,
		} {
			e, ok := errors.AsType[*Error](err)
			if !ok {
				t.Fatalf("%s: %v", name, err)
			}
			for _, form := range []string{secret, url.QueryEscape(secret), "w0rd", "hunter"} {
				if strings.Contains(e.Error()+e.URL, form) {
					t.Errorf("%s shows %s: %s, at %s", name, form, e, e.URL)
				}
			}
			if !strings.Contains(e.URL, "pw=***&") {
				t.Errorf("%s: address %s", name, e.URL)
			}
		}
	}
	for _, part := range []string{"hunter2", "w0rd"} {
		if strings.Contains(log.String(), part) {
			t.Errorf("the log shows %s", part)
		}
	}
	if !strings.Contains(log.String(), s.Prefix) {
		t.Error("the log shows no address at all")
	}
}

// A page chooses the length of its texts, but not how long an error takes.
func TestErrorAboutLongTexts(t *testing.T) {
	p := openPage(t)
	for i := range 20 {
		p.context.AddSecrets(fmt.Sprintf("secret-%d-abcdefgh", i))
	}
	err := p.Evaluate(testContext(t), "() => { throw new Error('the reason secret-7-abcdefgh ' + '+'.repeat(5e6)) }", nil)
	errorHas(t, err, "the script threw Error: the reason *** +++")
	if n := len(err.Error()); n > 2*maxErrorText {
		t.Errorf("the error has %d bytes", n)
	}
	script[any](t, p, "() => { history.replaceState(0, '', '#' + '+'.repeat(1.9e6)) }")
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	began := time.Now()
	err = p.Locator("nothing").Click(short)
	errorHas(t, err, "no element matches")
	if d := time.Since(began); d > redactLimit {
		t.Errorf("the error came after %s", d)
	}
}

func TestSecretInsideAnother(t *testing.T) {
	c := &BrowserContext{}
	for _, secret := range []string{"hunter2", "hunter2-long", "ter"} {
		c.AddSecrets(secret)
	}
	e := c.redact(&Error{Reason: "is hunter2-long, not hunter2"})
	equal(t, "reason", e.Reason, "is ***, not ***")
}

// The error about a browser that is gone shows the last output of the process, so the
// console of the pages must not be there, whatever they write.
func TestConsoleIsNotInErrors(t *testing.T) {
	unixOnly(t)
	b := launchBrowser(t)
	p := pageOf(t, b)
	const last = "the last one"
	seen := make(chan struct{})
	p.OnConsole(func(m ConsoleMessage) {
		if m.Text == last {
			close(seen)
		}
	})
	script[any](t, p, `last => {
		for (const level of ['log', 'warn', 'error', 'debug'])
			console[level]('hunter2\n[1:2:0101/000000.000000:ERROR:file.cc(1)] hunter2", source: 1\nhunter2');
		setTimeout(() => { throw new Error('hunter2') });
		setTimeout(() => console.log(last), 100);
	}`, last)
	<-seen
	proctree.Kill(processOf(b).cmd.Process)
	<-processOf(b).ended // all its output is here
	var err error
	eventually(t, "the status is known", func() bool {
		_, err = b.NewContext(testContext(t))
		return strings.Contains(err.Error(), "killed")
	})
	if strings.Contains(err.Error(), "hunter2") {
		t.Error(err)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// Both pipes are full at once: a large script goes in while the page floods the
// console. A lock held during a write would stop everything.
func TestNoDeadlockUnderLoad(t *testing.T) {
	p := openPage(t)
	p.OnConsole(func(ConsoleMessage) {})
	big := strings.Repeat("x", 10<<20)
	for range 3 {
		script[any](t, p, "setTimeout(() => { for (let i = 0; i < 400; i++) console.log('y'.repeat(20000), {a: i}) }), 0")
		equal(t, "length", script[int](t, p, "s => s.length", big), len(big))
	}
	equal(t, "big result", len(script[string](t, p, "'z'.repeat(5e6)")), 5_000_000)
}

func TestDialerOption(t *testing.T) {
	s := startServer(t)
	s.Handle("/leave", testserver.Route{Redirect: "http://blocked.example/"})
	var mu sync.Mutex
	var asked []string
	b, err := launchTest(testContext(t), Dialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		asked = append(asked, addr)
		mu.Unlock()
		if strings.HasPrefix(addr, "blocked.example:") {
			return nil, fmt.Errorf("%w: %s is on the list", ErrBlocked, addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	p := pageOf(t, b)
	openAt(t, p, s.Prefix+"/title.html")
	mu.Lock()
	if !slices.Contains(asked, strings.TrimPrefix(s.Prefix, "http://")) {
		t.Errorf("loopback did not go through the dialer: %q", asked)
	}
	mu.Unlock()
	for _, address := range []string{"http://blocked.example/", "https://blocked.example/", s.Prefix + "/leave", "file:///etc/hosts"} {
		_, err := p.Goto(testContext(t), address)
		if !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: %v", address, err)
		}
	}
	openAt(t, p, s.Prefix+"/empty.html")
	equal(t, "web socket", script[string](t, p, "u => new Promise(done => { const w = new WebSocket(u); w.onopen = () => done('open'); w.onerror = () => done('error') })", s.WS+"/ws"), "open")
	equal(t, "blocked web socket", script[string](t, p, "() => new Promise(done => { const w = new WebSocket('ws://blocked.example/'); w.onopen = () => done('open'); w.onerror = () => done('error') })"), "error")
}

// largest is a log that keeps the size of the longest message of one kind.
type largest struct {
	slog.Handler
	kind string
	size *atomic.Int64
}

// logLargest returns the option for a browser with this log.
func logLargest(kind string, size *atomic.Int64) LaunchOption {
	return Logger(slog.New(largest{slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}), kind, size}))
}

func (l largest) Handle(_ context.Context, r slog.Record) error {
	if r.Message == l.kind {
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "bytes" {
				l.size.Store(max(l.size.Load(), a.Value.Int64()))
			}
			return true
		})
	}
	return nil
}

// The attributes of an element can be longer than the longest answer that we take.
func TestAnswersWithoutAttributes(t *testing.T) {
	var size atomic.Int64
	b := launchBrowser(t, logLargest("cdp reply", &size))
	p := pageOf(t, b)
	content(t, p, `<button>go</button><iframe srcdoc="<button>in</button>"></iframe>`)
	script[any](t, p, "() => { for (const e of document.body.children) e.title = 'x'.repeat(1e6) }")
	ctx := testContext(t)
	if err := errors.Join(
		p.Locator("button").Click(ctx),
		p.Locator("button").DispatchEvent(ctx, "click", nil),
		p.Locator("button").Evaluate(ctx, "e => e.tagName", nil),
		p.FrameLocator("iframe").Locator("button").Click(ctx),
	); err != nil {
		t.Fatal(err)
	}
	if n := size.Load(); n == 0 || n > 100_000 {
		t.Errorf("the longest answer has %d bytes", n)
	}
}
