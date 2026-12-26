package saltimbanque

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestStateFileOfPlaywright reads a file that Playwright wrote, sets it, saves it and compares.
func TestStateFileOfPlaywright(t *testing.T) {
	t.Parallel()
	const file = "testdata/playwright-state.json"
	state, err := LoadStorageState(file)
	do(t, err)
	b := launchBrowser(t)
	for name, open := range map[string]func() *BrowserContext{
		"WithStorageState": func() *BrowserContext {
			c, err := b.NewContext(t.Context(), WithStorageState(state))
			do(t, err)
			return c
		},
		"SetStorageState": func() *BrowserContext {
			c, err := b.NewContext(t.Context())
			do(t, err)
			do(t, c.SetStorageState(t.Context(), state))
			return c
		},
	} {
		saved, err := open().StorageState(t.Context(), IncludeIndexedDB(), IncludeOPFS())
		do(t, err)
		path := filepath.Join(t.TempDir(), "state.json")
		do(t, saved.Save(path))
		if got, want := readJSONFile(t, path), readJSONFile(t, file); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v\nwant %v", name, got, want)
		}
	}
}

func readJSONFile(t *testing.T, path string) (v any) {
	t.Helper()
	text, err := os.ReadFile(path)
	do(t, err)
	do(t, json.Unmarshal(text, &v))
	return v
}

func TestStatesThatAreRefused(t *testing.T) {
	t.Parallel()
	b := launchBrowser(t)
	wrong := &StorageState{Origins: []OriginStorage{{Origin: "shop.test", LocalStorage: []NameValue{{"a", "b"}}}}}
	_, err := b.NewContext(t.Context(), WithStorageState(wrong))
	failsWith(t, err, ErrInvalid, `the origin "shop.test" of the storage state: write one such as https://shop.test`)

	c, err := b.NewContext(t.Context())
	do(t, err)
	do(t, c.AddCookies(t.Context(), Cookie{Name: "kept", Value: "1", URL: "https://shop.test"}))
	failsWith(t, c.SetStorageState(t.Context(), wrong), ErrInvalid, "set the storage state: ")
	cookies, err := c.Cookies(t.Context())
	do(t, err)
	equal(t, "cookies after a state that was refused", len(cookies), 1)
	do(t, c.Close())
	failsWith(t, c.SetStorageState(t.Context(), nil), ErrClosed)
}

// A database that a page holds open cannot be replaced. Without a word of it, the call would
// wait until its limit.
func TestStateWithADatabaseInUse(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	c, err := launchBrowser(t).NewContext(t.Context())
	do(t, err)
	p, err := c.NewPage(t.Context())
	do(t, err)
	openAt(t, p, s.Prefix+"/empty.html")
	script[any](t, p, `new Promise(done => {
		const request = indexedDB.open('shop', 1);
		request.onupgradeneeded = () => request.result.createObjectStore('carts').put('apples', 'ada');
		request.onsuccess = () => done(null);
		window.held = request;
	})`)
	state, err := c.StorageState(t.Context(), IncludeIndexedDB())
	do(t, err)
	err = c.SetStorageState(t.Context(), state)
	if err == nil || !strings.Contains(err.Error(), `a page holds the database "shop" open: close it, or go to about:blank first`) {
		t.Fatalf("got %v", err)
	}
	openAt(t, p, "about:blank")
	do(t, c.SetStorageState(t.Context(), state))
	again, err := c.StorageState(t.Context(), IncludeIndexedDB())
	do(t, err)
	if !reflect.DeepEqual(again, state) {
		t.Errorf("got %+v\nwant %+v", again, state)
	}
}

func TestWebStorageWithoutAnOrigin(t *testing.T) {
	t.Parallel()
	p := openPage(t)
	err := p.LocalStorage().Set(t.Context(), "theme", "dark")
	if want := "set localStorage theme: the script threw Error: a page like about: has no storage: go to an address of a site first"; err == nil || err.Error() != want {
		t.Errorf("got %v\nwant %s", err, want)
	}
}
