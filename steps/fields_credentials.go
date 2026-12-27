package steps

import (
	"cmp"
	"context"
	"errors"
	"regexp"

	"github.com/nanostack-dev/saltimbanque"
	"gopkg.in/yaml.v3"
)

// HTTPCredentials answer a site that asks for a login before it shows a page, as many test
// sites do.
type HTTPCredentials struct {
	Username string `json:"username"`
	Password string `json:"password"`         // the name of an input, such as {{password}}
	Origin   string `json:"origin,omitempty"` // that of base_url, or of the first goto, when empty
}

const wholeTemplate = `^\{\{[^{}]+\}\}$`

var isWholeTemplate = regexp.MustCompile(wholeTemplate)

var credentialKeys = []field[HTTPCredentials]{
	str("username", "Name of the user.", func(c *HTTPCredentials) *string { return &c.Username }).withTemplates(),
	str("password", "Password, always the name of an input: a file is no place for a password.", func(c *HTTPCredentials) *string { return &c.Password }).
		withPattern(wholeTemplate).withTemplates().withCheck(func(v *validator, path string, c *HTTPCredentials) {
		if !isWholeTemplate.MatchString(c.Password) {
			v.report(path, `the password stands in the file: write the name of an input, such as "{{password}}"`)
		}
	}),
	str("origin", "Scheme and host of the site. The default is that of base_url, or else of the first goto.", func(c *HTTPCredentials) *string { return &c.Origin }).
		withTemplates().withCheck(func(v *validator, path string, c *HTTPCredentials) {
		if hasTemplate(c.Origin) {
			return
		}
		if err := checkOrigin(c.Origin); err != nil {
			v.report(path, "%s", err)
		}
	}),
}

var credentialKeyByName = index(credentialKeys)

var errSite = errors.New("an origin is the scheme and host of a site, such as https://shop.example")

// checkOrigin does not repeat the address, which can hold a password.
func checkOrigin(origin string) error {
	if checkBase(origin) != nil {
		return errSite
	}
	if u, err := parseAddress("", origin); err != nil || u.User != nil {
		return errors.New("an origin has no name and no password: give them as username and password")
	}
	return nil
}

var credentialWords = map[string]string{
	"user": "username", "login": "username", "name": "username", "pass": "password", "secret": "password",
	"url": "origin", "site": "origin", "host": "origin", "baseurl": "origin",
}

var credentialFields = []field[Script]{{
	name: "http_credentials", doc: "Login for a site that asks for one before it shows a page.", templates: true,
	schema: ref("credentials"),
	set: func(d *decoder, n *yaml.Node, path string, s *Script) {
		c := &HTTPCredentials{}
		d.mapping(n, path, vocabulary{what: "key", known: names(credentialKeys), words: credentialWords}, func(key string, value *yaml.Node, path string) {
			credentialKeyByName[key].set(d, value, path, c)
		})
		s.HTTPCredentials = c
	},
	get: func(s *Script) any { return unlessNil(s.HTTPCredentials) },
	rewrite: func(r *rewriter, s *Script) {
		if s.HTTPCredentials != nil {
			c := *s.HTTPCredentials
			rewriteAll(r, credentialKeys, &c)
			s.HTTPCredentials = &c
		}
	},
	check: func(v *validator, path string, s *Script) {
		c := s.HTTPCredentials
		v.fields(setFields(credentialKeys, c), path)
		if v.partial[path] || v.failed[path] {
			return
		}
		for name, value := range map[string]string{"username": c.Username, "password": c.Password} {
			if value == "" && !v.failed[path+"."+name] {
				v.report(path, "the username or the password is missing")
				return
			}
		}
	},
}}

func (c *HTTPCredentials) flow() string { return flowFields(credentialKeys, c) }

// logIn gives the browser the login at the top of the file, until the end of the run.
func (r *runner) logIn(ctx context.Context) error {
	c := r.script.HTTPCredentials
	if c == nil {
		return nil
	}
	r.hide(c.Password)
	site, err := r.siteOfLogin()
	if err != nil {
		return Problems{{Path: "http_credentials", Message: r.short(err.Error(), maxReason)}}
	}
	stop, err := r.root.authenticate(ctx, saltimbanque.HTTPCredentials{Username: c.Username, Password: c.Password, Origin: site})
	if err != nil {
		return Problems{{Path: "http_credentials", Message: r.short(err.Error(), maxReason)}}
	}
	r.stops = append(r.stops, stop)
	return nil
}

func (r *runner) siteOfLogin() (string, error) {
	origin := r.script.HTTPCredentials.Origin
	if origin != "" {
		if err := checkOrigin(origin); err != nil {
			return "", err
		}
	}
	if site := cmp.Or(origin, r.script.BaseURL); site != "" {
		if checkBase(site) != nil {
			return "", errSite
		}
		u, err := parseAddress("", site)
		if err != nil {
			return "", errSite
		}
		return u.Scheme + "://" + u.Host, nil
	}
	for _, s := range r.script.Steps {
		if s.Goto == "" {
			continue
		}
		s, _, err := r.fillIn(s)
		if err != nil {
			break // its address is known only later
		}
		if u, err := parseAddress("", s.Goto); err == nil && u.Host != "" {
			return u.Scheme + "://" + u.Host, nil
		}
	}
	return "", errors.New("nothing says which site they are for: add an origin, such as https://shop.example")
}
