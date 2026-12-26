package chromium

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// Find returns the program that SALTIMBANQUE_CHROMIUM names, else the browser that
// "saltimbanque install" downloaded, else one of the system. A channel is one place only.
func (Kind) Find(headed bool, channel string) (string, error) {
	const withWindow = "run \"saltimbanque install --headed\""
	switch channel {
	case "":
	case "chromium":
		if path := installedBrowser(fullNames); path != "" {
			return path, nil
		}
		return "", errors.New("the full Chromium is not installed: " + withWindow)
	default:
		return findChannel(channel)
	}
	if path := os.Getenv("SALTIMBANQUE_CHROMIUM"); path != "" {
		return driver.Program("SALTIMBANQUE_CHROMIUM", path)
	}
	names := slices.Concat(shellNames, fullNames)
	if headed {
		names = fullNames
	}
	if path := installedBrowser(names); path != "" {
		return path, nil
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	for _, path := range knownPlaces() {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	if headed {
		return "", errors.New("no browser with a window is installed: " + withWindow)
	}
	return "", errors.New("no Chromium found: run \"saltimbanque install\", set SALTIMBANQUE_CHROMIUM or use the Executable option")
}

// installedBrowser looks below <user cache>/saltimbanque, where each version has its
// own directory. The newest one wins.
func installedBrowser(names []string) string {
	cache, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	root := filepath.Join(cache, "saltimbanque")
	versions, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	slices.SortFunc(versions, func(a, b fs.DirEntry) int { return compareVersions(b.Name(), a.Name()) })
	for _, v := range versions {
		best := len(names)
		found := ""
		_ = filepath.WalkDir(filepath.Join(root, v.Name()), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil //nolint:nilerr // look at the rest
			}
			name := strings.TrimSuffix(d.Name(), ".exe")
			if i := slices.Index(names, name); i >= 0 && i < best {
				if info, err := d.Info(); err == nil && (runtime.GOOS == "windows" || info.Mode()&0o111 != 0) {
					best, found = i, path
				}
			}
			return nil
		})
		if found != "" {
			return found
		}
	}
	return ""
}

// compareVersions orders names by the numbers in them.
func compareVersions(a, b string) int {
	number := func(s string) []int {
		var out []int
		for part := range strings.FieldsFuncSeq(s, func(r rune) bool { return r < '0' || r > '9' }) {
			n := 0
			for _, r := range part {
				n = n*10 + int(r-'0')
			}
			out = append(out, n)
		}
		return out
	}
	return slices.Compare(number(a), number(b))
}

// The names of the program: the first one that is there wins.
var (
	shellNames = []string{"chrome-headless-shell", "headless_shell"} // without a window
	fullNames  = []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "chrome", "Chromium", "Google Chrome for Testing", "Google Chrome"}
)

func knownPlaces() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		}
	case "windows":
		var places []string
		for _, v := range []string{"PROGRAMFILES", "PROGRAMFILES(X86)", "LOCALAPPDATA"} {
			if dir := os.Getenv(v); dir != "" {
				places = append(places, filepath.Join(dir, `Google\Chrome\Application\chrome.exe`), filepath.Join(dir, `Chromium\Application\chrome.exe`))
			}
		}
		return places
	}
	return nil
}
