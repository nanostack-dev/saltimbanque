package chromium

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
)

const proxy = "127.0.0.1:9"

func commandLine(t *testing.T, o driver.LaunchOptions) []string {
	t.Helper()
	args, err := Kind{}.Command(o)
	if err != nil {
		t.Fatal(err)
	}
	return args
}

func TestCommand(t *testing.T) {
	args := commandLine(t, driver.LaunchOptions{Profile: "/profile", Proxy: proxy, Args: []string{"-disable-features=Mine", "--lang=fr", "--blink-settings=a=1"}})
	only := func(prefix string) string {
		i := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, prefix) })
		if i < 0 || slices.ContainsFunc(args[i+1:], func(a string) bool { return strings.HasPrefix(a, prefix) }) {
			t.Fatalf("not once %s: %q", prefix, args)
		}
		return args[i]
	}
	if features := only("--disable-features="); !strings.HasSuffix(features, ",Mine") || !strings.Contains(features, "PaintHolding") || !strings.Contains(features, "IgnoreDuplicateNavs") {
		t.Error(features)
	}
	if blink := only("--blink-settings="); !strings.HasSuffix(blink, ",a=1") {
		t.Error(blink)
	}
	for _, want := range []string{"--no-sandbox", "--headless", "--proxy-server=http://" + proxy, "--proxy-bypass-list=<-loopback>", "--disable-quic", "--host-resolver-rules=MAP * 255.255.255.255 , EXCLUDE 127.0.0.1", "--user-data-dir=/profile", "--lang=fr"} {
		if !slices.Contains(args, want) {
			t.Errorf("%s is missing", want)
		}
	}
	args = commandLine(t, driver.LaunchOptions{Sandbox: true, Headed: true, Drop: []string{"--disable-extensions", "--disable-features"}, Args: []string{"--load-extension=/x"}})
	for _, gone := range []string{"--no-sandbox", "--headless", "--disable-extensions", "--disable-features"} {
		if slices.ContainsFunc(args, func(a string) bool { return switchName(a) == gone }) {
			t.Errorf("%s is there: %q", gone, args)
		}
	}
}

func TestRefusedSwitches(t *testing.T) {
	for _, o := range []driver.LaunchOptions{
		{Args: []string{"url"}}, {Args: []string{"--"}}, // nothing after it is a switch
		{Args: []string{"--user-data-dir=/x"}}, {Args: []string{"-user-data-dir=/x"}}, {Args: []string{"--remote-debugging-port=1"}},
		{Drop: []string{"--user-data-dir"}}, {Drop: []string{"--remote-debugging-pipe"}}, {Drop: []string{"--unknown"}},
		{Proxy: proxy, Drop: []string{"--host-resolver-rules"}}, {Proxy: proxy, Drop: []string{"--proxy-server"}},
		{Proxy: proxy, Args: []string{"--proxy-server=x"}}, {Proxy: proxy, Args: []string{"-proxy-pac-url=x"}},
		{Proxy: proxy, Args: []string{"--Proxy-Server=x"}}, {Proxy: proxy, Args: []string{"--no-proxy-server"}},
		{Proxy: proxy, Args: []string{"--host-resolver-rules=EXCLUDE *"}}, {Proxy: proxy, Args: []string{"--webrtc-ip-handling-policy=default"}},
		{Proxy: proxy, Args: []string{"--load-extension=/x"}}, {Proxy: proxy, Args: []string{"--disable-extensions-except=/x"}},
	} {
		if args, err := (Kind{}).Command(o); err == nil {
			t.Errorf("%+v is accepted: %q", o, args)
		}
	}
	commandLine(t, driver.LaunchOptions{Args: []string{"--proxy-server=x", "--host-resolver-rules=MAP a b"}}) // without a Dialer
}

func TestFind(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("programs are found in another way")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("SALTIMBANQUE_CHROMIUM", "")
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"chromium-99.0.1", "chromium-161.0.8219.4", "chromium-161.0.900.1"} {
		dir := filepath.Join(cache, "saltimbanque", version, "linux")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, mode := range map[string]os.FileMode{"chrome-headless-shell": 0o700, "LICENSE.headless_shell": 0o600, "chrome": 0o700} {
			if err := os.WriteFile(filepath.Join(dir, name), nil, mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	for headed, name := range map[bool]string{false: "chrome-headless-shell", true: "chrome"} {
		got, err := Kind{}.Find(headed, "")
		if want := filepath.Join(cache, "saltimbanque", "chromium-161.0.8219.4", "linux", name); err != nil || got != want {
			t.Errorf("got %q, %v, want %q", got, err, want)
		}
	}
	t.Setenv("SALTIMBANQUE_CHROMIUM", "/missing") // a channel does not look at it
	if got, err := (Kind{}).Find(false, "chromium"); err != nil || filepath.Base(got) != "chrome" {
		t.Errorf("the channel chromium is %q, %v", got, err)
	}
	for channel, says := range map[string]string{"chrme": "use chromium, chrome, chrome-beta", "msedge-canary": "msedge-canary"} {
		if _, err := (Kind{}).Find(false, channel); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("channel %q: %v", channel, err)
		}
	}
	_, err = Kind{}.Find(false, "")
	if _, ok := errors.AsType[*driver.PathError](err); !ok {
		t.Errorf("a wrong variable must not be skipped: %v", err)
	}
}
