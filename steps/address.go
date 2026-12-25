package steps

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const aboutBlank = "about:blank"

// Chromium encodes a path in another way than net/url and leaves the query alone. goto and
// "expect: page" share this encoder, see TestAddressAfterGotoLinkAndForm.

// resolveAddress turns an address of goto into an absolute URL, written as the
// browser writes it. It accepts only http, https and about:blank.
func resolveAddress(base, address string) (string, error) {
	u, err := parseAddress(base, address)
	if err != nil {
		return "", err
	}
	fragment := u.RawFragment
	u.Fragment, u.RawFragment = "", "" // String would encode it in another way
	if fragment == "" {
		return u.String(), nil
	}
	return u.String() + "#" + fragment, nil
}

func parseAddress(base, address string) (*url.URL, error) {
	u, err := splitAddress(address)
	if err != nil || address == aboutBlank {
		return u, err
	}
	if u.IsAbs() {
		if err := checkAbsolute(u, address); err != nil {
			return nil, err
		}
		return u.ResolveReference(u), nil // removes /../ from the path, as the browser does
	}
	if base == "" {
		if first, _, _ := strings.Cut(address, "/"); strings.Contains(first, ".") {
			return nil, fmt.Errorf("write the whole address: https://%s", address)
		}
		return nil, fmt.Errorf("%s is a relative address: set base_url at the top of the file, or write the whole address", quote(address))
	}
	root, err := splitAddress(base)
	if err != nil {
		return nil, errors.New("base_url is not an address")
	}
	full := root.ResolveReference(u)
	return full, checkAbsolute(full, address)
}

// The characters below 0x7F that Chromium encodes, besides control characters.
// See "percent-encode sets" in the URL standard. A \ in a path is a / for
// Chromium. Here it is text, so it is encoded.
const (
	pathSet     = " \"#<>?^`{|}\\"
	querySet    = " \"#<>'"
	fragmentSet = " \"<>`"
)

// splitAddress is url.Parse with each part encoded as the browser does. Go
// encodes a path in another way and leaves the query as it is.
func splitAddress(address string) (*url.URL, error) {
	u, err := url.Parse(address)
	if err != nil {
		if parse, ok := errors.AsType[*url.Error](err); ok {
			err = parse.Err // the outer text repeats the address
		}
		return nil, &addressError{address, err}
	}
	u.RawPath = encode(cmp.Or(u.RawPath, u.EscapedPath()), pathSet)
	u.RawQuery = encode(u.RawQuery, querySet)
	u.RawFragment = encode(cmp.Or(u.RawFragment, u.EscapedFragment()), fragmentSet)
	return u, nil
}

func encode(s, set string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c <= 0x1F || c >= 0x7F || strings.IndexByte(set, c) >= 0 {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// addressError does not show the reason that url.Parse gives: it quotes a part
// of the address, and a part of a secret is not recognised as the secret. Only
// Validate shows it, because no template has a value there.
type addressError struct {
	address string
	reason  error
}

func (e *addressError) Error() string {
	return quote(e.address) + " is not an address: characters such as / # ? : and % in a name, a password or a value must be URL-encoded"
}

var otherSchemes = []string{"about", "blob", "chrome", "data", "file", "ftp", "javascript", "mailto", "ws", "wss"}

func checkAbsolute(u *url.URL, address string) error {
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		if u.Opaque != "" && regexp.MustCompile(`^\d+(/|$)`).MatchString(u.Opaque) {
			return fmt.Errorf("write http:// or https:// before %s", quote(address)) // localhost:3000
		}
		seen := address // an unknown scheme can be the start of a secret
		if slices.Contains(otherSchemes, u.Scheme) {
			seen = u.Scheme + ":"
		}
		return fmt.Errorf("goto accepts only http, https and about:blank, not %s", quote(seen))
	case u.Hostname() == "":
		return fmt.Errorf("%s has no host", quote(address))
	}
	return nil
}

// checkHost refuses a host that the browser shows in another form. That form needs
// Unicode tables that the standard library does not export.
func checkHost(u *url.URL) error {
	if strings.ContainsFunc(u.Host, func(r rune) bool { return r >= utf8.RuneSelf }) {
		return errors.New("the browser writes this host name with xn-- and plain letters: write it in that form, in url and in base_url")
	}
	return nil
}

// addressPattern builds a pattern for the page address. It ignores the query and
// the fragment unless want has them.
func addressPattern(base, want string) (string, error) {
	u, err := parseAddress(base, want)
	if err != nil {
		return "", err
	}
	if want == aboutBlank {
		return "^about:blank$", nil
	}
	if err := checkHost(u); err != nil {
		return "", err
	}
	host := strings.ToLower(u.Host)
	host = strings.TrimSuffix(host, map[string]string{"http": ":80", "https": ":443"}[u.Scheme])
	pattern := "^" + regexp.QuoteMeta(u.Scheme+"://"+host+cmp.Or(u.EscapedPath(), "/"))
	if u.RawQuery != "" || u.ForceQuery {
		pattern += `\?` + queryPattern(u.RawQuery)
	} else {
		pattern += `(?:\?[^#]*)?`
	}
	if u.RawFragment != "" {
		pattern += regexp.QuoteMeta("#" + u.RawFragment)
	} else {
		pattern += `(?:#.*)?`
	}
	return pattern + "$", nil
}

// partPattern matches an address that contains a text, which can be of any part of it.
func partPattern(text string) string {
	var either []string
	for _, sign := range "?#^`{|}\\'" { // encoded in some parts only
		plain := regexp.QuoteMeta(string(sign))
		either = append(either, plain, fmt.Sprintf("(?:%s|%%%02X)", plain, sign))
	}
	return strings.NewReplacer(either...).Replace(queryPattern(encode(text, " \"<>")))
}

// queryPattern matches a query. A space is %20 in an address and + when a form
// sends it.
func queryPattern(encoded string) string {
	s := regexp.QuoteMeta(strings.ReplaceAll(encoded, "%20", "+"))
	return strings.ReplaceAll(s, `\+`, `(?:\+|%20)`)
}
