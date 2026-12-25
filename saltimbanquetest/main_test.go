package saltimbanquetest

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

// childVariable makes this test program run childMain in place of its tests.
const childVariable = "SALTIMBANQUETEST_CHILD"

func childMain(m *testing.M, what string) {
	var state *saltimbanque.StorageState
	c := Config{
		Context: []saltimbanque.ContextOption{saltimbanque.BaseURL(os.Getenv("CHILD_URL")), saltimbanque.Locale("fr-CA")},
		Setup: func(p *Page) {
			p.Goto("/")
			if what == "setup" {
				p.Timeout(100*time.Millisecond).GetByRole("button", saltimbanque.Name("Missing")).Click()
			}
			p.Evaluate(`localStorage.setItem("user", "Ada")`, nil)
			state = p.Context().StorageState()
			fmt.Println("signed in")
		},
		Teardown: func(p *Page) {
			fmt.Println("teardown")
			if what == "teardown" {
				p.Fatalf("cannot clean up")
			}
		},
	}
	child = func(t *testing.T) {
		p := New(t, saltimbanque.WithStorageState(state), saltimbanque.Timezone("Asia/Tokyo"))
		p.Goto("/")
		var got string
		p.Evaluate(`[localStorage.user, navigator.language, Intl.DateTimeFormat().resolvedOptions().timeZone].join()`, &got)
		fmt.Println("test of", got)
		if what == "test" {
			t.Error("a check failed")
		}
	}
	Main(m, c)
	fmt.Println("after Main")
}

var child func(t *testing.T)

func TestChild(t *testing.T) {
	if child == nil {
		t.Skip("runs in a program of its own, see TestMainWithConfig")
	}
	child(t)
}

func TestMainWithConfig(t *testing.T) {
	t.Parallel()
	url := needBrowser(t)
	for _, c := range []struct {
		what string
		arg  string
		fine bool
		want string // in this order
	}{
		{"pass", "-test.run=^TestChild$", true, `signed in\n(?s:.*)test of Ada,fr-CA,Asia/Tokyo\n(?s:.*)teardown\n(?s:.*)after Main`},
		{"test", "-test.run=^TestChild$", false, `a check failed\n(?s:.*)screenshot: (?s:.*)teardown\n(?s:.*)after Main`},
		{"setup", "-test.run=^TestChild$", false, `^Setup: click getByRole\("button", Name\("Missing"\)\)(?s:.*)\npage: http.*\nscreenshot: \S+\n$`},
		{"teardown", "-test.run=^TestChild$", false, `test of (?s:.*)teardown\nTeardown: cannot clean up\npage: about:blank\nscreenshot: \S+\n$`},
		{"list", "-test.list=^TestChild$", true, `^TestChild\nafter Main\n$`},
	} {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			cmd := exec.CommandContext(t.Context(), os.Args[0], c.arg)
			cmd.Env = append(os.Environ(), childVariable+"="+c.what, "CHILD_URL="+url)
			out, err := cmd.CombinedOutput()
			if _, exited := errors.AsType[*exec.ExitError](err); err != nil && !exited {
				t.Fatal(err)
			}
			if (err == nil) != c.fine || !regexp.MustCompile(c.want).Match(out) {
				t.Errorf("%v\n%s", err, out)
			}
			if path := regexp.MustCompile(`screenshot: (\S+)\n`).FindSubmatch(out); path != nil {
				if err := os.RemoveAll(filepath.Dir(string(path[1]))); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

func TestKeepScreenshot(t *testing.T) {
	url := needBrowser(t)
	fine := func(t testing.TB) { New(t).Goto(url) }
	failing := func(t testing.TB) { New(t).Fatalf("no") }
	failingLater := func(t testing.TB) {
		New(t).Goto(url)
		t.Error("no")
	}
	for _, c := range []struct {
		keep     string
		run      func(testing.TB)
		pictures int
	}{
		{"", fine, 0}, {"", failing, 1}, {"", failingLater, 1},
		{"failure", fine, 0}, {"failure", failing, 1},
		{"off", fine, 0}, {"off", failing, 0}, {"off", failingLater, 0},
		{"on", fine, 1}, {"on", failing, 1}, {"on", failingLater, 1},
	} {
		t.Setenv("SALTIMBANQUE_SCREENSHOT", c.keep)
		text, _ := pretend(t, c.run)
		if n := strings.Count(text, "screenshot: "); n != c.pictures {
			t.Errorf("%q: %d pictures, want %d: %s", c.keep, n, c.pictures, text)
		}
	}
	t.Setenv("SALTIMBANQUE_SCREENSHOT", "yes")
	if text := failure(t, fine); !strings.Contains(text, `SALTIMBANQUE_SCREENSHOT is "yes": use off, failure or on`) {
		t.Error(text)
	}
}
