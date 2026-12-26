package testserver

import (
	"io/fs"
	"os"
	"path"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/chromium"
)

// Browser returns the program that Launch starts. Without one, it skips the test, and
// fails it on a CI machine: there, tests that did not run must not look green.
func Browser(tb testing.TB) string {
	tb.Helper()
	return find(tb, false, "")
}

func find(tb testing.TB, headed bool, channel string) string {
	tb.Helper()
	program, err := chromium.Kind{}.Find(headed, channel)
	switch {
	case err == nil:
	case os.Getenv("CI") != "":
		tb.Fatal(err)
	default:
		tb.Skip(err)
	}
	return program
}

// FullBrowser is Browser for a test that needs a window or an extension.
func FullBrowser(tb testing.TB) string {
	tb.Helper()
	return find(tb, true, "chromium")
}

// AssetDir writes an embedded directory to the disk, for example an extension of the browser.
func AssetDir(tb testing.TB, name string) string {
	tb.Helper()
	from, err := fs.Sub(assets, path.Join("assets/playwright", name))
	if err != nil {
		tb.Fatal(err)
	}
	dir := tb.TempDir()
	if err := os.CopyFS(dir, from); err != nil {
		tb.Fatal(err)
	}
	return dir
}
