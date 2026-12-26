// Package install downloads the Chromium build that saltimbanque is tested with.
package install

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Version is the pinned version of Chrome for Testing. It is the one that
// Playwright 1.66.1 uses, whose page script saltimbanque embeds.
const Version = "161.0.8219.4"

// Name tells people what is installed.
const Name = "Chromium " + Version

const (
	source   = "https://storage.googleapis.com/chrome-for-testing-public/" + Version
	attempts = 3
	// A download that receives nothing for this long is broken.
	stallLimit = time.Minute
)

// build is an archive of Chrome for Testing, the official builds for automation.
type build struct {
	name     string // of the program: chrome-headless-shell, or chrome, which has a window
	platform string
	sha256   string
}

// platforms have the sums of both archives.
var platforms = map[string]struct{ name, shell, chrome string }{
	"darwin/amd64": {
		"mac-x64",
		"92462e2436870bcefffb92ddcfc02d3f6132cd121761d48aa97819ba984b321a",
		"4409170ff479014c6404d35de9bb9cee90406d3b3454dfadb5a367981fc27c5b",
	},
	"darwin/arm64": {
		"mac-arm64",
		"e83e1a940a6cda44cdc72a07c85da0452997723018761cf560de28cb7d3535c7",
		"8a19ebf4f00a0c1a45565d5bdba8d256dcdca26c1abc467515b01e0ad95a85bf",
	},
	"linux/amd64": {
		"linux64",
		"5a72bbd73f9031eaca95a604d8e0c2a88286bf35109f2036928ca28c0152a430",
		"bab3d35844e4db61a3393fef2347fb6c8f41d2e8a5eaafb2aa87e4696684d859",
	},
	"linux/arm64": {
		"linux-arm64",
		"92677b97e77ff53aea4b4711b03521179adb880d199b90ba0b838e17273ec5e9",
		"bf01cb7c4e50570e919d53017cd5f546c65879fe7c68ff84698ef836b2944174",
	},
	"windows/386": {
		"win32",
		"963e9fe02cb2a147a24877128b48eadce465ffff4757f46dd20b7b105ab5789f",
		"77fb38f7958dc7ddc290b7dc7863c583a20075d519e6ef8bacf17be444c98f2e",
	},
	"windows/amd64": {
		"win64",
		"2a8b03eba5c794105abffad9547d80c92264b30057a6191925bfe45e582234f3",
		"9d85b561e6bcf0e5997a7abc86ace7187acfa6aca82f7808e21434bd16044af9",
	},
	// There is no build for Windows on ARM, which runs x64 programs.
	"windows/arm64": {
		"win64",
		"2a8b03eba5c794105abffad9547d80c92264b30057a6191925bfe45e582234f3",
		"9d85b561e6bcf0e5997a7abc86ace7187acfa6aca82f7808e21434bd16044af9",
	},
}

func (b build) archive() string { return b.name + "-" + b.platform }

func (b build) program() string {
	const app = "Google Chrome for Testing"
	switch {
	case strings.HasPrefix(b.platform, "win"):
		return filepath.Join(b.archive(), b.name+".exe")
	case strings.HasPrefix(b.platform, "mac") && b.name == "chrome":
		return filepath.Join(b.archive(), app+".app", "Contents", "MacOS", app)
	}
	return filepath.Join(b.archive(), b.name)
}

// Progress receives the number of bytes downloaded and expected.
type Progress func(done, total int64)

// Install returns the path of the pinned browser below the cache directory of the
// user, and downloads it when it is not there. Launch looks in the same place. With headed it
// is the full browser, which is beside the other one.
func Install(ctx context.Context, headed bool, progress Progress) (path string, downloaded bool, err error) {
	p, ok := platforms[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return "", false, fmt.Errorf("there is no official Chromium build for %s/%s: install Chromium another way and set SALTIMBANQUE_CHROMIUM to its path", runtime.GOOS, runtime.GOARCH)
	}
	if onlyMusl("/") {
		return "", false, errors.New("the official Chromium builds need glibc and this system has musl: install the package of the distribution (on Alpine: apk add chromium), saltimbanque finds it by itself")
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", false, fmt.Errorf("find the cache directory: %w", err)
	}
	b := build{"chrome-headless-shell", p.name, p.shell}
	if headed {
		b = build{"chrome", p.name, p.chrome}
	}
	return install(ctx, b, source, cache, progress)
}

func install(ctx context.Context, b build, source, cache string, progress Progress) (string, bool, error) {
	home := filepath.Join(cache, "saltimbanque", Version)
	program := filepath.Join(home, b.program())
	if isProgram(program) {
		return program, false, nil
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		return "", false, err
	}
	// Beside the saltimbanque directory, not in it: Launch searches there, and must not
	// find a browser that is not complete.
	work, err := os.MkdirTemp(cache, "saltimbanque-install-")
	if err != nil {
		return "", false, err
	}
	defer os.RemoveAll(work)

	archive := filepath.Join(work, "browser.zip")
	url := source + "/" + b.platform + "/" + b.archive() + ".zip"
	if err := downloadAgain(ctx, url, b.sha256, archive, progress); err != nil {
		return "", false, err
	}
	unpacked := filepath.Join(work, "browser")
	if err := unzip(archive, unpacked); err != nil {
		return "", false, fmt.Errorf("unpack %s: %w", url, err)
	}
	if !isProgram(filepath.Join(unpacked, b.program())) {
		return "", false, fmt.Errorf("%s does not contain %s", url, b.program())
	}
	if err := moveInto(filepath.Join(unpacked, b.archive()), filepath.Join(home, b.archive()), program); err != nil {
		return "", false, err
	}
	return program, true, nil
}

// moveInto puts the finished directory in place in one step. Another process may
// have done the same a moment ago; its result is as good.
func moveInto(unpacked, home, program string) error {
	err := os.Rename(unpacked, home)
	if err == nil || isProgram(program) {
		return nil
	}
	// The directory exists but is damaged, for example cleaned up by hand.
	if removeErr := os.RemoveAll(home); removeErr != nil {
		return errors.Join(err, removeErr)
	}
	if err = os.Rename(unpacked, home); err == nil || isProgram(program) {
		return nil
	}
	return err
}

func isProgram(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode()&0o111 != 0)
}

// onlyMusl reports whether the system has the loader of musl and not that of glibc.
func onlyMusl(root string) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	return hasFile(root, "lib/ld-musl-*") && !hasFile(root, "lib*/ld-linux-*")
}

func hasFile(root, pattern string) bool {
	found, err := filepath.Glob(filepath.Join(root, pattern))
	return err == nil && len(found) > 0
}

// errChecksum is final: the same file would come again.
var errChecksum = errors.New("the download is not the expected file")

func downloadAgain(ctx context.Context, url, sum, path string, progress Progress) error {
	var err error
	for i := range attempts {
		if err = download(ctx, url, sum, path, progress); err == nil || errors.Is(err, errChecksum) || ctx.Err() != nil {
			return err
		}
		if i < attempts-1 {
			select {
			case <-ctx.Done():
				return err
			case <-time.After(time.Second << i):
			}
		}
	}
	return err
}

func download(ctx context.Context, url, sum, path string, progress Progress) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("download %s: %w", url, err)
		}
	}()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stalled := time.AfterFunc(stallLimit, func() { cancel(fmt.Errorf("nothing arrived for %v", stallLimit)) })
	defer stalled.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.Join(err, context.Cause(ctx))
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the server answered %s", res.Status)
	}
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	defer out.Close()
	hash := sha256.New()
	counter := &counter{total: res.ContentLength, tell: progress, alive: func() { stalled.Reset(stallLimit) }}
	if _, err := io.Copy(io.MultiWriter(out, hash, counter), res.Body); err != nil {
		return errors.Join(err, context.Cause(ctx))
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != sum {
		return fmt.Errorf("%w: sha256 is %s, want %s", errChecksum, got, sum)
	}
	return out.Close()
}

type counter struct {
	done, total int64
	tell        Progress
	alive       func()
}

func (c *counter) Write(b []byte) (int, error) {
	c.done += int64(len(b))
	c.alive()
	if c.tell != nil {
		c.tell(c.done, c.total)
	}
	return len(b), nil
}
