package chromium

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

// channels are the places of the browsers that people install, for Linux, macOS and Windows.
// From Playwright's registry (server/registry/index.ts).
var channels = map[string][3]string{
	"chrome":        {"/opt/google/chrome/chrome", "Google Chrome", `Google\Chrome\Application\chrome.exe`},
	"chrome-beta":   {"/opt/google/chrome-beta/chrome", "Google Chrome Beta", `Google\Chrome Beta\Application\chrome.exe`},
	"chrome-dev":    {"/opt/google/chrome-unstable/chrome", "Google Chrome Dev", `Google\Chrome Dev\Application\chrome.exe`},
	"chrome-canary": {"/opt/google/chrome-canary/chrome", "Google Chrome Canary", `Google\Chrome SxS\Application\chrome.exe`},
	"msedge":        {"/opt/microsoft/msedge/msedge", "Microsoft Edge", `Microsoft\Edge\Application\msedge.exe`},
	"msedge-beta":   {"/opt/microsoft/msedge-beta/msedge", "Microsoft Edge Beta", `Microsoft\Edge Beta\Application\msedge.exe`},
	"msedge-dev":    {"/opt/microsoft/msedge-dev/msedge", "Microsoft Edge Dev", `Microsoft\Edge Dev\Application\msedge.exe`},
	"msedge-canary": {"", "Microsoft Edge Canary", `Microsoft\Edge SxS\Application\msedge.exe`},
}

func findChannel(name string) (string, error) {
	at, ok := channels[name]
	if !ok {
		names := slices.Sorted(maps.Keys(channels))
		return "", &driver.PathError{Source: fmt.Sprintf("the channel %q", name), Err: errors.New("use chromium, " + strings.Join(names, ", "))}
	}
	places := placesOf(at)
	for _, path := range places {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	if len(places) == 0 {
		return "", fmt.Errorf("there is no %s for this system", name)
	}
	return "", fmt.Errorf("%s is not installed: it is not at %s", name, strings.Join(places, " or "))
}

func placesOf(at [3]string) (places []string) {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Applications/" + at[1] + ".app/Contents/MacOS/" + at[1]}
	case "windows":
		for _, v := range []string{"LOCALAPPDATA", "PROGRAMFILES", "PROGRAMFILES(X86)"} {
			if dir := os.Getenv(v); dir != "" {
				places = append(places, filepath.Join(dir, at[2]))
			}
		}
	default:
		if at[0] != "" {
			places = []string{at[0]}
		}
	}
	return places
}
