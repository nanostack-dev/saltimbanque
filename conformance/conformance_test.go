package conformance

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

const (
	softLimit = 26 * time.Second // the context of a case ends
	hardLimit = 30 * time.Second // the case is stuck: dump goroutines, give up
)

// These cases need Go code, because they are about processes or contexts.
func init() {
	register(area{native: map[string]func(*testing.T){
		"LIF-06": testParentKilled,
		"LIF-07": testProfileRemoved,
		"TMO-05": testCancelCause,
	}})
}

// helperEnv makes the test binary act as a program that owns a browser.
const helperEnv = "SALTIMBANQUE_CONFORMANCE_HELPER"

// browserEnv names the browser of the cases. The flag -browser does so too.
const browserEnv = "SALTIMBANQUE_TEST_BROWSER"

var browserName = flag.String("browser", cmp.Or(os.Getenv(browserEnv), string(saltimbanque.Chromium)), "run the cases in this browser")

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		os.Exit(helper(mode))
	}
	os.Exit(run(m))
}

// run gives the browsers a temporary directory of their own, so that what they
// leave behind is easy to see.
func run(m *testing.M) int {
	flag.Parse()
	if err := os.Setenv(browserEnv, *browserName); err != nil { // for the helpers
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	dir, err := os.MkdirTemp("", "saltimbanque-conformance-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		if err := os.Setenv(name, dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return m.Run()
}

// TestConformance runs every case, then checks that nothing is left.
func TestConformance(t *testing.T) {
	if testing.Short() {
		t.Skip("needs a browser")
	}
	missing := loadGaps(t)
	t.Run("cases", func(t *testing.T) {
		for _, s := range loadScripts(t) {
			t.Run(name(s.id, s.title), func(t *testing.T) {
				if hasExtension(s) {
					testserver.FullBrowser(t) // or the case is skipped
				}
				if _, err := exec.LookPath("ffmpeg"); err != nil && needsFFmpeg(s) {
					t.Skip(err)
				}
				t.Parallel()
				guard(t, func(ctx context.Context) error { return judge(missing[s.id], runScript(ctx, t, s)) })
			})
		}
		for _, entry := range loadCatalogue(t) {
			if run := nativeCases[entry.ID]; run != nil {
				t.Run(name(entry.ID, entry.Title), func(t *testing.T) {
					t.Parallel()
					run(t)
				})
			}
		}
	})
	t.Run("nothing left", checkNothingLeft)
}

// loadGaps returns the reasons why cases fail in this browser, by case.
func loadGaps(tb testing.TB) map[string]string {
	return readJSON[map[string]string](tb, filepath.Join("gaps", *browserName+".json"))
}

// judge expects a failure from a case in the list of gaps, so that no gap stays there after
// it has closed.
func judge(gap string, err error) error {
	switch {
	case gap == "":
		return err
	case err == nil:
		return fmt.Errorf("the case passes now, so take it out of gaps/%s.json: %s", *browserName, gap)
	}
	return nil
}

func name(id, title string) string { return id + " " + strings.ReplaceAll(title, "/", " or ") }

// guard ends a case that hangs and shows where.
func guard(t *testing.T, run func(context.Context) error) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	soft := time.AfterFunc(softLimit, func() { cancel(errors.New("the case took too long")) })
	defer soft.Stop()
	hard := time.NewTimer(hardLimit)
	defer hard.Stop()
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-hard.C:
		var dump strings.Builder
		_ = pprof.Lookup("goroutine").WriteTo(&dump, 1)
		t.Fatalf("no end after %s\n%s", hardLimit, dump.String())
	}
}

// pool shares one browser between the cases that start it in the same way.
var pool = struct {
	sync.Mutex
	browsers map[string]*lazyBrowser
}{browsers: map[string]*lazyBrowser{}}

type lazyBrowser struct {
	once    sync.Once
	browser *saltimbanque.Browser
	err     error
}

func sharedBrowser(args []string) *saltimbanque.Browser {
	key := strings.Join(args, " ")
	pool.Lock()
	entry := pool.browsers[key]
	if entry == nil {
		entry = &lazyBrowser{}
		pool.browsers[key] = entry
	}
	pool.Unlock()
	entry.once.Do(func() { entry.browser, entry.err = launch(args) })
	if entry.err != nil {
		check(fmt.Errorf("launch: %w", entry.err))
	}
	if entry.browser == nil {
		check(errNotImplemented)
	}
	return entry.browser
}

func launchBrowser(t *testing.T, args []string, more ...saltimbanque.LaunchOption) *saltimbanque.Browser {
	t.Helper()
	b, err := launch(args, more...)
	if err != nil {
		check(fmt.Errorf("launch: %w", err))
	}
	return b
}

func launch(args []string, more ...saltimbanque.LaunchOption) (b *saltimbanque.Browser, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	opts := append([]saltimbanque.LaunchOption{saltimbanque.Use(saltimbanque.BrowserName(*browserName))}, more...)
	if len(args) > 0 {
		opts = append(opts, saltimbanque.WithChromium(saltimbanque.ChromiumOptions{Args: args}))
	}
	failed := attempt(func() {
		b, err = testserver.Launch(func() (*saltimbanque.Browser, error) { return saltimbanque.Launch(ctx, opts...) })
	})
	return b, errors.Join(failed, err)
}

// checkNothingLeft closes the shared browsers and looks for processes, files
// and goroutines that outlive them.
func checkNothingLeft(t *testing.T) {
	before := descendants(processes(t), os.Getpid())
	for key, entry := range pool.browsers {
		if entry.browser == nil {
			continue
		}
		if err := attempt(func() { check(entry.browser.Close()) }); err != nil {
			t.Errorf("close browser %q: %v", key, err)
		}
	}
	clear(pool.browsers) // the next round of -count starts its own
	eventually(t, 5*time.Second, func() error {
		if left := survivors(t, before); len(left) > 0 {
			return fmt.Errorf("%d processes are left, the first is %+v", len(left), left[0])
		}
		return nil
	})
	eventually(t, 5*time.Second, func() error {
		entries, err := os.ReadDir(os.TempDir())
		if err != nil || len(entries) == 0 {
			return err
		}
		return fmt.Errorf("%d files are left in the temporary directory, the first is %s", len(entries), entries[0].Name())
	})
	eventually(t, 5*time.Second, func() error {
		var dump strings.Builder
		_ = pprof.Lookup("goroutine").WriteTo(&dump, 2)
		for stack := range strings.SplitSeq(dump.String(), "\n\n") {
			if strings.Contains(stack, "nanostack-dev/saltimbanque") && !strings.Contains(stack, "saltimbanque/conformance.") {
				return fmt.Errorf("a goroutine is left:\n%s", stack)
			}
		}
		return nil
	})
}

func eventually(t *testing.T, limit time.Duration, try func() error) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		err := try()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Error(err)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// helper is a program with an open browser. Mode "wait" keeps it open until
// somebody kills the program, mode "close" closes it when standard input ends.
func helper(mode string) int {
	browser, err := launch(nil)
	if err != nil {
		fmt.Println("failed:", err)
		return 1
	}
	if _, err := browser.NewPage(context.Background()); err != nil {
		fmt.Println("failed:", err)
		return 1
	}
	fmt.Println("ready")
	if mode == "wait" {
		select {}
	}
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	go func() {
		_, _ = os.Stdin.Read(make([]byte, 1))
		cancel()
	}()
	<-stop.Done()
	if err := browser.Close(); err != nil {
		return 1
	}
	return 42
}

// startHelper returns the running helper, its processes and its own temporary
// directory.
func startHelper(t *testing.T, mode string) (cmd *exec.Cmd, input func(), browser []process, dir string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	cmd = exec.Command(self)
	cmd.Env = append(os.Environ(), helperEnv+"="+mode, "TMPDIR="+dir, "TMP="+dir, "TEMP="+dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line := make([]byte, 200)
	n, _ := stdout.Read(line)
	if got := strings.TrimSpace(string(line[:n])); got != "ready" {
		t.Fatalf("helper: %s", got)
	}
	browser = descendants(processes(t), cmd.Process.Pid)
	return cmd, func() { _ = stdin.Close() }, browser, dir
}

// testParentKilled ports SI-001: the browser goes away when the program that
// owns it is killed.
func testParentKilled(t *testing.T) {
	cmd, _, browser, _ := startHelper(t, "wait")
	if len(browser) == 0 {
		t.Skip("cannot list processes here")
	}
	t.Cleanup(func() {
		for _, p := range survivors(t, browser) {
			if left, err := os.FindProcess(p.pid); err == nil {
				_ = left.Kill()
			}
		}
	})
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, func() error {
		if left := survivors(t, browser); len(left) > 0 {
			return fmt.Errorf("%d of %d browser processes are left, the first is %+v", len(left), len(browser), left[0])
		}
		return nil
	})
}

// testProfileRemoved ports SI-002. Go has no exit hook, so the program closes
// the browser before it ends.
func testProfileRemoved(t *testing.T) {
	cmd, end, _, dir := startHelper(t, "close")
	if entries, err := os.ReadDir(dir); err != nil || len(entries) == 0 {
		t.Fatalf("the running browser has no profile in %s: %v", dir, err)
	}
	end()
	_ = cmd.Wait()
	if code := cmd.ProcessState.ExitCode(); code != 42 {
		t.Errorf("exit code %d, want 42", code)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("left in the temporary directory: %v, %v", entries, err)
	}
}

// testCancelCause ports CL-091: a cancelled call returns the reason of the
// caller and is not a timeout.
func testCancelCause(t *testing.T) {
	guard(t, func(ctx context.Context) error {
		return attempt(func() {
			page, err := sharedBrowser(nil).NewPage(ctx)
			check(err)
			defer func() { _ = page.Close() }()
			check(page.SetContent(ctx, `<button style="display:none">click me</button>`))
			check(saltimbanque.Expect(page.Locator("button")).ToBeHidden(ctx)) // the first look takes longest
			reason := errors.New("the caller changed its mind")
			// On a very busy machine the page has not run once in a second. That says nothing yet.
			for _, wait := range []time.Duration{time.Second, 5 * time.Second} {
				short, cancel := context.WithCancelCause(ctx)
				timer := time.AfterFunc(wait, func() { cancel(reason) })
				err = page.Locator("button").Click(short)
				timer.Stop()
				cancel(nil)
				if err == nil || !strings.Contains(err.Error(), "the page did not answer") {
					break
				}
			}
			switch {
			case err == nil:
				failf("the click passed")
			case errors.Is(err, context.DeadlineExceeded):
				failf("it says that time ran out: %v", err)
			case !errors.Is(err, context.Canceled) && !errors.Is(err, reason):
				failf("it does not say that the caller cancelled: %v", err)
			case !strings.Contains(err.Error(), "visible") && !strings.Contains(err.Error(), "hidden"):
				failf("it does not say why the click was still waiting: %v", err)
			}
		})
	})
}
