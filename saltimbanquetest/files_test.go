package saltimbanquetest

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nanostack-dev/saltimbanque"
)

const (
	blueBox = `<body style="margin:0"><button style="width:100px;height:100px;border:0;background:blue">Buy</button>`
	redBox  = `<body style="margin:0"><button style="width:100px;height:100px;border:0;background:red">Sell</button>`
)

// inFiles runs the test in an empty directory, and returns what reads the files there.
func inFiles(t *testing.T, update string) func() map[string]string {
	t.Helper()
	needBrowser(t)
	t.Chdir(t.TempDir())
	t.Setenv(updateVariable, update)
	return func() map[string]string {
		files := map[string]string{}
		err := filepath.WalkDir("testdata", func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			files[filepath.ToSlash(path)] = string(data)
			return err
		})
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return files
	}
}

func passes(t *testing.T, run func(testing.TB)) string {
	t.Helper()
	text, failed := pretend(t, run)
	if failed {
		t.Fatalf("the test failed: %s", text)
	}
	return text
}

func says(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("%q is not in: %s", part, text)
		}
	}
}

func TestScreenshotFiles(t *testing.T) {
	files := inFiles(t, "")
	picture := "testdata/screenshots/TestScreenshotFiles/box-chromium-" + runtime.GOOS + ".png"
	went := 0
	check := func(html string, opts ...saltimbanque.CompareOption) func(testing.TB) {
		return func(t testing.TB) {
			p := New(t, saltimbanque.Viewport(200, 200))
			p.SetContent(html)
			p.Expect(p.Locator("button")).ToHaveScreenshot("box", opts...)
			went++
		}
	}

	text := failure(t, check(blueBox))
	says(t, text, filepath.FromSlash(picture)+" was missing and is written now")
	if went != 1 {
		t.Error("the test did not go on after a missing file")
	}
	first := files()
	if len(first) != 1 || !strings.HasPrefix(first[picture], "\x89PNG") {
		t.Fatalf("wrote %d files", len(first))
	}

	passes(t, check(blueBox))
	went = 0
	text = failure(t, check(redBox))
	says(t, text, "pixels differ", "expected: "+filepath.FromSlash(picture), updateVariable+"=1")
	if went != 0 {
		t.Error("the test went on after a picture that differs")
	}
	for _, what := range []string{"got", "diff"} {
		path := regexp.MustCompile(what + `: (\S+box-` + what + `\.png)`).FindStringSubmatch(text)
		if path == nil {
			t.Fatalf("no file %s in %s", what, text)
		}
		if data, err := os.ReadFile(path[1]); !bytes.HasPrefix(data, []byte("\x89PNG")) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if files()[picture] != first[picture] {
		t.Error("a failure changed the file")
	}

	t.Setenv(updateVariable, "1")
	passes(t, check(blueBox))
	if files()[picture] != first[picture] {
		t.Error("the file of a picture that is equal was written")
	}
	// A mistake in the test is no reason to write.
	says(t, failure(t, check(redBox, saltimbanque.Threshold(2))), "Threshold")
	if files()[picture] != first[picture] {
		t.Error("an option that is wrong changed the file")
	}
	says(t, passes(t, check(redBox)), "wrote "+filepath.FromSlash(picture))
	if files()[picture] == first[picture] {
		t.Error("the file was not updated")
	}
	t.Setenv(updateVariable, "")
	passes(t, check(redBox))

	t.Setenv(updateVariable, "yes")
	says(t, failure(t, check(redBox)), `SALTIMBANQUE_UPDATE is "yes": use 1`)
}

// A file must never come from a page that is not at rest, from Not, or twice from one test.
func TestScreenshotFilesThatAreNotWritten(t *testing.T) {
	for _, update := range []string{"", "1"} {
		files := inFiles(t, update)
		on := func(html string, check func(*Page)) func(testing.TB) {
			return func(t testing.TB) {
				p := New(t, saltimbanque.Viewport(200, 200))
				p.SetContent(html)
				check(p)
			}
		}
		for name, c := range map[string]struct {
			run  func(testing.TB)
			says string
		}{
			"not":     {on(blueBox, func(p *Page) { p.ExpectPage().Not().ToHaveScreenshot("a") }), "is missing, and a check with Not does not write it"},
			"missing": {on(blueBox, func(p *Page) { p.Timeout(300 * time.Millisecond).Expect(p.Locator("i")).ToHaveScreenshot("a") }), "is not written: "},
			"moving": {on(blueBox+`<p style="background:red;height:9px"><script>let i = 0; setInterval(() => { document.querySelector('p').style.width = i++ * 7 % 190 + 'px' }, 10)</script>`, func(p *Page) {
				p.Timeout(time.Second).ExpectPage().ToHaveScreenshot("a")
			}), "is not written: "},
			"full page": {on(blueBox, func(p *Page) { p.Expect(p.Locator("button")).ToHaveScreenshot("a", saltimbanque.FullPage()) }), "FullPage does not work with an element"},
			"no name":   {on(blueBox, func(p *Page) { p.ExpectPage().ToHaveScreenshot("..") }), "is no name for a file"},
		} {
			says(t, failure(t, c.run), c.says)
			if n := len(files()); n != 0 {
				t.Errorf("%s, update %q: wrote %d files", name, update, n)
			}
		}
		// The second picture of one name is compared with the first.
		text := failure(t, on(blueBox, func(p *Page) {
			p.ExpectPage().ToHaveScreenshot("a")
			p.SetContent(redBox)
			p.ExpectPage().ToHaveScreenshot("a")
		}))
		says(t, text, map[string]string{"": "pixels differ", "1": "was written by this test already"}[update])
		// Eventually tries again, and the file is there then. The test must still fail.
		if update == "" {
			failure(t, on(blueBox, func(p *Page) {
				p.Eventually(func(p *Page) { p.ExpectPage().ToHaveScreenshot("b") })
			}))
		}
	}
}

func TestAriaFiles(t *testing.T) {
	files := inFiles(t, "")
	const button, page = "testdata/aria/TestAriaFiles/button.yml", "testdata/aria/TestAriaFiles/page.yml"
	check := func(html string) func(testing.TB) {
		return func(t testing.TB) {
			p := New(t)
			p.SetContent(html)
			quick := p.Timeout(500 * time.Millisecond)
			quick.Expect(p.Locator("button")).ToMatchAriaSnapshotFile("button")
			quick.ExpectPage().ToMatchAriaSnapshotFile("page.yml")
		}
	}
	text := failure(t, check(blueBox))
	says(t, text, filepath.FromSlash(button)+" was missing", filepath.FromSlash(page)+" was missing")
	if got := files(); len(got) != 2 || got[button] != "- button \"Buy\"\n" || got[page] != got[button] {
		t.Fatalf("wrote %q", got)
	}
	passes(t, check(blueBox))
	says(t, failure(t, check(redBox)), "Sell", "expected: "+filepath.FromSlash(button))

	// What a person wrote in the file stays, as long as it matches.
	if err := os.WriteFile(button, []byte("- button /Buy|Sell/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(updateVariable, "1")
	passes(t, check(redBox))
	if got := files(); got[button] != "- button /Buy|Sell/\n" || got[page] != "- button \"Sell\"\n" {
		t.Errorf("updated to %q", got)
	}
}

func TestAriaFilesHoldNoSecret(t *testing.T) {
	files := inFiles(t, "1")
	for _, secret := range []string{"sk_live_9f8e7d", `pass"word: 'x'`, "two  spaces\there", `back\slash`, "Ünïcode-😀-x"} {
		for name, html := range map[string]string{
			"text":      `<p></p><script>document.querySelector('p').textContent = %</script>`,
			"name":      `<button></button><script>document.querySelector('button').setAttribute('aria-label', %)</script>`,
			"link":      `<a>go</a><script>document.querySelector('a').href = '/?token=' + encodeURIComponent(%)</script>`,
			"field":     `<input><script>document.querySelector('input').value = %</script>`,
			"two parts": `<p><b></b><i></i></p><script>{ const s = %; document.querySelector('b').textContent = s.slice(0, 4); document.querySelector('i').textContent = s.slice(4) }</script>`,
		} {
			text := failure(t, func(t testing.TB) {
				p := New(t)
				p.Context().AddSecrets(secret)
				p.SetContent("<body>")
				p.Evaluate("(html, secret) => { document.open(); document.write(html.replace('%', () => JSON.stringify(secret))); document.close() }", nil, html, secret)
				p.ExpectPage().ToMatchAriaSnapshotFile("page")
			})
			if !strings.Contains(text, "has a secret of the context") {
				t.Errorf("%s with %q: %s", name, secret, text)
			}
			if got := files(); len(got) != 0 {
				t.Errorf("%s: wrote %q", name, got)
			}
		}
	}
}

func TestFileNames(t *testing.T) {
	seen := map[string]string{}
	for _, name := range []string{
		"TestA", "TestA/a_b", "TestA/a:b", "TestA/a?b", `TestA/a\b`, "a.", "a ", "a", "../a", "../../a", "/a/b", "a/../b", "a//c",
		"TestA/" + strings.Repeat("é", 200), "TestA/" + strings.Repeat("é", 201), "a\nb", "a\x00b",
	} {
		got := fileName(name)
		if !filepath.IsLocal(got) || regexp.MustCompile(`[<>:"\\|?*\x00-\x1f]|[. ](/|$)`).MatchString(filepath.ToSlash(got)) {
			t.Errorf("%q gives %q", name, got)
		}
		for _, part := range strings.Split(filepath.ToSlash(got), "/") {
			if len(part) > 200 {
				t.Errorf("%q gives a name of %d bytes", name, len(part))
			}
		}
		if other, taken := seen[got]; taken {
			t.Errorf("%q and %q both give %q", name, other, got)
		}
		seen[got] = name
	}
	if got := filepath.ToSlash(fileName("TestCart/two items")); got != "TestCart/two items" {
		t.Errorf("a plain name became %q", got)
	}
}
