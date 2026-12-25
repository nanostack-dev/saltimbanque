package testserver

import (
	"os"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/chromium"
)

// Browser returns the program that Launch starts. Without one, it skips the test, and
// fails it on a CI machine: there, tests that did not run must not look green.
func Browser(tb testing.TB) string {
	tb.Helper()
	path, err := chromium.Kind{}.Find(false)
	switch {
	case err == nil:
	case os.Getenv("CI") != "":
		tb.Fatal(err)
	default:
		tb.Skip(err)
	}
	return path
}
