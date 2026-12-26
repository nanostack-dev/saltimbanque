package saltimbanque

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "made", "user.json")
	no := false
	state := &StorageState{
		Cookies: []Cookie{{Name: "a", Value: "1", Domain: "foo.com", Path: "/", Expires: -1, SameSite: "Lax", PartitionKey: "https://foo.com", CrossSiteAncestor: &no}},
		Origins: []OriginStorage{{Origin: "https://foo.com", LocalStorage: []NameValue{{"k", "v"}}}},
	}
	if err := state.Save(path); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("others can read the file: %v, %v", info, err)
	}
	got, err := LoadStorageState(path)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "state", got, state)

	// As Playwright 1.66.1 writes it.
	upstream := `{"cookies":[{"name":"a","value":"1","domain":"foo.com","path":"/","expires":-1,"httpOnly":false,"secure":false,"sameSite":"Lax",
		"_crHasCrossSiteAncestor":false,"partitionKey":"https://foo.com"}],"origins":[{"origin":"https://foo.com","localStorage":[{"name":"k","value":"v"}]}]}`
	for text, want := range map[string]string{
		upstream: "",
		strings.Replace(upstream, `"origins"`, `"secrets":[],"origins"`, 1): `something else than cookies, the storage of origins and passkeys: json: unknown field "secrets"`,
		"":  "EOF",
		"[": "load the state",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := LoadStorageState(path)
		if want == "" {
			same(t, "state of Playwright", got, state)
			continue
		}
		errorHas(t, err, "load the state", path, want)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("not ErrInvalid: %v", err)
		}
	}
	if _, err := LoadStorageState(path + "x"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file that is not there: %v", err)
	}
	errorHas(t, state.Save(filepath.Join(path, "below")), "save the state")
}

func TestCookiesOfAContext(t *testing.T) {
	s := startServer(t)
	b := launchBrowser(t)
	p := pageOf(t, b, BaseURL(s.Prefix+"/shop/"))
	c, ctx := p.Context(), testContext(t)
	// A relative address starts from BaseURL, and 0 is no time.
	if err := c.AddCookies(ctx, Cookie{Name: "a", Value: "1", URL: "cart"}, Cookie{Name: "b", Value: "2", URL: "/"}); err != nil {
		t.Fatal(err)
	}
	list, err := c.Cookies(ctx, "cart")
	if err != nil || len(list) != 2 || list[0].Path != "/shop" || list[0].Expires != -1 || list[0].URL != "" {
		t.Errorf("cookies %+v, %v", list, err)
	}
	state, err := c.StorageState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "cookies of the state", state.Cookies, list)
	for what, err := range map[string]error{
		"no URL":     second(c.Cookies(ctx, "about:blank")),
		"type":       c.ClearCookies(ctx, CookieFilter{Name: 7}),
		"expression": c.ClearCookies(ctx, CookieFilter{Domain: Regex{Source: "(?=x)"}}),
		"nothing":    c.AddCookies(ctx, Cookie{}),
		"refused":    c.AddCookies(ctx, Cookie{Name: "x", Value: "a;b", URL: "/"}),
	} {
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
	}
	errorHas(t, c.ClearCookies(ctx, CookieFilter{Domain: Regex{Source: "(?=x)"}}), "clear cookies", "Domain: only a page can run /(?=x)/")
	if err := c.ClearCookies(ctx, CookieFilter{Name: "a", Path: "/other"}, CookieFilter{Name: "b"}); err != nil {
		t.Error(err)
	}
	if list, err = c.Cookies(ctx); len(list) != 1 || list[0].Name != "a" || err != nil {
		t.Errorf("left: %+v, %v", list, err)
	}
	other := pageOf(t, b).Context()
	if list, err := other.Cookies(ctx); len(list) != 0 || err != nil {
		t.Errorf("another context has %+v, %v", list, err)
	}
	if err := other.Close(); err != nil {
		t.Error(err)
	}
	for what, err := range map[string]error{
		"read": second(other.Cookies(ctx)), "add": other.AddCookies(ctx, Cookie{Name: "a", URL: s.Prefix}), "clear": other.ClearCookies(ctx),
	} {
		if !errors.Is(err, ErrClosed) {
			t.Errorf("%s in a closed context: %v", what, err)
		}
	}
}

func TestCookieAddresses(t *testing.T) {
	for _, c := range []struct {
		address, host, path string
		secure              bool
	}{
		{"https://Foo.com", "foo.com", "/", true}, {"http://foo.com/a/b?c=/d", "foo.com", "/a", false},
		{"http://foo.com/a/", "foo.com", "/a", false}, {"http://[::1]:8080/a", "[::1]", "/", false}, {"http://foo.com/a%2Fb/c", "foo.com", "/a%2Fb", false},
	} {
		k, err := (&BrowserContext{}).placed(Cookie{Name: "x", URL: c.address})
		if err != nil || k.Domain != c.host || k.Path != c.path || k.Secure != c.secure {
			t.Errorf("%s: %+v, %v", c.address, k, err)
		}
	}
	for address, want := range map[string]bool{
		"http://127.0.0.1/": true, "http://127.9.9.9": true, "http://[::1]": true, "http://a.localhost": true,
		"http://127.example.com": false, "http://foo.com": false, "https://foo.com": true,
	} {
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if got := (Cookie{Domain: hostOf(u), Path: "/", Secure: true}).goesTo(&url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/"}); got != want {
			t.Errorf("a secure cookie goes to %s: %v", address, got)
		}
	}
}

// What a script has set right before is there too, also from an iframe.
func TestCookiesOfAScriptThatJustRan(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	p := openPage(t)
	openAt(t, p, s.Prefix+"/empty.html")
	do(t, p.SetContent(testContext(t), `<iframe name="inner" src="`+s.Prefix+`/empty.html"></iframe>`))
	for i := range 100 {
		value, from := strconv.Itoa(i), p.MainFrame()
		if i%2 == 1 {
			from = p.Frame("inner")
		}
		do(t, from.Evaluate(testContext(t), "v => { document.cookie = 'n=' + v }", nil, value))
		list, err := p.Context().Cookies(testContext(t))
		do(t, err)
		if len(list) != 1 || list[0].Value != value {
			t.Fatalf("round %d: %+v", i, list)
		}
	}
}
