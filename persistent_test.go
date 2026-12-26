package saltimbanque

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque/internal/testserver"
)

func launchPersistent(t *testing.T, dir string, opts ...PersistentOption) *BrowserContext {
	t.Helper()
	testserver.Browser(t)
	c, err := LaunchPersistent(testContext(t), dir, opts...)
	do(t, err)
	t.Cleanup(func() { do(t, c.Close()) })
	return c
}

func TestProfileStays(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	dir := filepath.Join(t.TempDir(), "not", "there")
	c := launchPersistent(t, dir)
	if pages := c.Pages(); len(pages) != 1 || pages[0].URL() != "about:blank" {
		t.Fatalf("%d pages", len(pages))
	}
	p := c.Pages()[0]
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, "() => { localStorage.hey = 'hello'; document.cookie = 'seen=yes; max-age=3600' }")
	openAt(t, p, s.Prefix+"/empty.html") // the browser saves the storage a moment later

	_, err := LaunchPersistent(testContext(t), dir)
	errorHas(t, err, "another browser uses the directory of the profile")

	files := c.downloadDir
	ended := make(chan struct{})
	c.OnClose(func(*BrowserContext) { close(ended) })
	do(t, c.Close())
	<-ended
	<-c.Browser().Done()
	if _, err := os.Stat(files); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temporary files are still there: %v", err)
	}

	again := launchPersistent(t, dir).Pages()[0]
	openAt(t, again, s.Prefix+"/empty.html")
	equal(t, "storage and cookie", script[string](t, again, "() => localStorage.hey + document.cookie"), "helloseen=yes")
}

func TestProfileInRelativeDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	here, err := os.Getwd()
	do(t, err)
	relative, err := filepath.Rel(here, filepath.Join(dir, "a"))
	if err != nil {
		t.Skip(err) // another disk of Windows
	}
	c := launchPersistent(t, relative)
	if files, err := os.ReadDir(filepath.Join(dir, "a")); err != nil || len(files) == 0 {
		t.Errorf("%d files, %v", len(files), err)
	}

	// The browser stays when its last page has gone.
	do(t, c.Pages()[0].Close())
	p, err := c.NewPage(testContext(t))
	do(t, err)
	equal(t, "sum", script[int](t, p, "1 + 1"), 2)
}

// The page that is there from the start has the settings too, and popups and iframes of it.
func TestTemporaryProfile(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	c := launchPersistent(t, "", Viewport(320, 480), Locale("fr-FR"), Headers(map[string][]string{"X-Test": {"1"}}))
	p := c.Pages()[0]
	openAt(t, p, s.Prefix+"/empty.html")
	equal(t, "size and language", script[string](t, p, "() => innerWidth + navigator.language"), "320fr-FR")
	popup, err := p.Popup(testContext(t), func(ctx context.Context) error {
		return p.Evaluate(ctx, "url => { open(url) }", nil, s.Cross+"/empty.html")
	})
	do(t, err)
	equal(t, "the language of a popup", script[string](t, popup, "navigator.language"), "fr-FR")

	// Another context of the same browser is a stranger.
	other, err := c.Browser().NewPage(testContext(t))
	do(t, err)
	openAt(t, other, s.Prefix+"/empty.html")
	script[any](t, other, "() => { document.cookie = 'a=1' }")
	cookies, err := c.Cookies(testContext(t))
	do(t, err)
	equal(t, "cookies", len(cookies), 0)
	do(t, c.AddCookies(testContext(t), Cookie{Name: "b", Value: "2", URL: s.Prefix}))
	equal(t, "a cookie of the context", script[string](t, p, "document.cookie"), "b=2")
	dir := processOf(c.Browser()).profile.dir
	do(t, c.Browser().Close())
	do(t, c.Close())
	equal(t, "pages", len(c.Pages()), 0)
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the profile is still there: %v", err)
	}
}

func TestPersistentWithoutTimeOrSense(t *testing.T) {
	t.Parallel()
	testserver.Browser(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	time.Sleep(2 * time.Millisecond)
	_, err := LaunchPersistent(ctx, "")
	failsWith(t, err, context.DeadlineExceeded)
	_, err = LaunchPersistent(testContext(t), "", Viewport(-1, 5))
	failsWith(t, err, ErrInvalid)
	_, err = LaunchPersistent(testContext(t), "", WithChromium(ChromiumOptions{Channel: "netscape"}))
	failsWith(t, err, ErrInvalid, `the channel "netscape" does not name a program: use chromium`)
}

func TestExecutablePath(t *testing.T) {
	t.Parallel()
	program := testserver.Browser(t)
	path, err := ExecutablePath(Executable(program))
	do(t, err)
	equal(t, "path", path, program)
	_, err = ExecutablePath(Executable(program), WithChromium(ChromiumOptions{Channel: "chrome"}))
	failsWith(t, err, ErrInvalid, "not both")
	_, err = ExecutablePath(Use("firefox"))
	failsWith(t, err, ErrUnsupported)
}
