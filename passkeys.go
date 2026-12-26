package saltimbanque

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/nanostack-dev/saltimbanque/internal/driver"
	"github.com/nanostack-dev/saltimbanque/internal/injected"
	"github.com/nanostack-dev/saltimbanque/internal/webauthn"
)

// Passkeys are virtual passkeys of a context: pages make them and sign in with them as with
// those of a phone, and nobody is asked. After Install, navigator.credentials answers with
// them. All pages of the context have the same ones.
//
//	keys := page.Context().Passkeys()
//	if err := keys.Install(ctx); err != nil {
//		return err
//	}
//	if _, err := keys.Create(ctx, saltimbanque.Passkey{RPID: "shop.test"}); err != nil {
//		return err
//	}
//	return page.GetByRole("button", saltimbanque.Name("Sign in with a passkey")).Click(ctx)
//
// A server knows the public keys of its users only. So either the test makes the passkey on the
// page and IncludePasskeys saves it for the next one, or the server gets PublicKey.
//
//saltimbanquetest:wrap
type Passkeys struct{ context *BrowserContext }

// Passkeys returns the virtual passkeys of the context.
func (c *BrowserContext) Passkeys() *Passkeys { return &Passkeys{c} }

// Passkey is one credential, for the algorithm ES256. The texts are base64url without padding,
// as in Playwright's files.
type Passkey struct {
	ID         string `json:"id"`
	RPID       string `json:"rpId"` // the site: its host, or a domain above it
	UserHandle string `json:"userHandle"`
	PrivateKey string `json:"privateKey"` // PKCS#8; a secret
	PublicKey  string `json:"publicKey"`  // SPKI
	SignCount  uint32 `json:"signCount"`  // how often it was used
}

// passkey is one of a context.
type passkey struct {
	Passkey
	key    *webauthn.Key
	hidden bool // a site that does not name it does not find it
}

// passkeyState belongs to a context. browserState.mu guards list.
type passkeyState struct {
	turn      turn
	installed bool // who has the turn reads it
	list      []*passkey
}

// Install lets navigator.credentials answer with the passkeys, in the pages that are open too.
// Call it before Goto: a page can ask as soon as it loads.
func (k *Passkeys) Install(ctx context.Context) error {
	return k.context.do(ctx, "install the passkeys", "", k.context.installPasskeys)
}

// Create adds a passkey and returns it. What p does not have is new, so the RPID is enough. A
// passkey with the ID of another one takes its place.
func (k *Passkeys) Create(ctx context.Context, p Passkey) (*Passkey, error) {
	var made *passkey
	err := k.context.do(ctx, "create a passkey", p.RPID, func(context.Context) (err error) {
		if made, err = p.read(); err != nil {
			return err
		}
		return k.context.addPasskey(made)
	})
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// List returns the passkeys, oldest first, those that pages have made too. With only, it returns
// those that have the ID and the RPID of one of these.
func (k *Passkeys) List(ctx context.Context, only ...Passkey) (list []Passkey, err error) {
	err = k.context.do(ctx, "list the passkeys", "", func(context.Context) error {
		list = k.context.passkeysLike(only)
		return nil
	})
	return list, err
}

// Delete takes a passkey away. Pages cannot use it any more.
func (k *Passkeys) Delete(ctx context.Context, id string) error {
	return k.context.do(ctx, "delete the passkey", id, func(context.Context) error {
		c := k.context
		c.browser.mu.Lock()
		defer c.browser.mu.Unlock()
		before := len(c.passkeys.list)
		c.passkeys.list = slices.DeleteFunc(c.passkeys.list, func(p *passkey) bool { return p.ID == id })
		if len(c.passkeys.list) == before {
			return fmt.Errorf("%w: there is no passkey with this ID: List has them", ErrInvalid)
		}
		return nil
	})
}

// read completes a passkey and checks it.
func (p *Passkey) read() (*passkey, error) {
	fail := func(field string, err error) (*passkey, error) {
		return nil, fmt.Errorf("%w: the %s of the passkey for %q: %w", ErrInvalid, field, p.RPID, err)
	}
	if p.RPID == "" || strings.ContainsAny(p.RPID, ":/") {
		return fail("RPID", errors.New("write the host of the site, such as shop.test"))
	}
	for field, text := range map[string]*string{"ID": &p.ID, "UserHandle": &p.UserHandle} {
		if *text == "" {
			*text = webauthn.NewID()
		} else if _, err := webauthn.Decode(*text); err != nil {
			return fail(field, errors.New("write it as base64url without padding"))
		}
	}
	key, err := webauthn.NewKey()
	if p.PrivateKey != "" {
		key, err = webauthn.ReadKey(p.PrivateKey)
	} else if p.PublicKey != "" {
		err = errors.New("give it together with the public key")
	}
	if err != nil {
		return fail("PrivateKey", err)
	}
	if p.PublicKey != "" && p.PublicKey != key.Public {
		return fail("PublicKey", errors.New("it belongs to another private key: leave it out"))
	}
	p.PrivateKey, p.PublicKey = key.Private, key.Public
	return &passkey{Passkey: *p, key: key}, nil
}

func (c *BrowserContext) addPasskey(p *passkey) error {
	c.AddSecrets(p.PrivateKey)
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	if c.closed {
		return errContextClosed
	}
	if i := slices.IndexFunc(c.passkeys.list, func(other *passkey) bool { return other.ID == p.ID }); i >= 0 {
		c.passkeys.list[i] = p
		return nil
	}
	c.passkeys.list = append(c.passkeys.list, p)
	return nil
}

func (c *BrowserContext) passkeysLike(only []Passkey) []Passkey {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	list := []Passkey{}
	for _, p := range c.passkeys.list {
		if len(only) == 0 || slices.ContainsFunc(only, func(o Passkey) bool {
			return (o.ID == "" || o.ID == p.ID) && (o.RPID == "" || o.RPID == p.RPID)
		}) {
			list = append(list, p.Passkey)
		}
	}
	return list
}

func (c *BrowserContext) restorePasskeys(ctx context.Context, list []Passkey, clear bool) error {
	if clear {
		c.browser.mu.Lock()
		c.passkeys.list = nil
		c.browser.mu.Unlock()
	}
	for _, p := range list {
		read, err := p.read()
		if err == nil {
			err = c.addPasskey(read)
		}
		if err != nil {
			return err
		}
	}
	if len(list) == 0 {
		return nil
	}
	return c.installPasskeys(ctx)
}

func (c *BrowserContext) installPasskeys(ctx context.Context) error {
	s := &c.passkeys
	if err := s.turn.take(ctx); err != nil {
		return err
	}
	defer s.turn.give()
	if s.installed {
		return nil
	}
	const name = "navigator.credentials"
	unbind, err := bind(ctx, c, name, true, c.askPasskeys)
	if err != nil {
		return err
	}
	if _, err := install(ctx, c, driver.InitScript{Source: injected.Passkeys(name), Now: true}, nil); err != nil {
		unbind()
		return err
	}
	s.installed = true
	return nil
}

// passkeyRequest comes from injected/passkeys.js.
type passkeyRequest struct {
	Create     bool     `json:"create"`
	Challenge  string   `json:"challenge"`
	RPID       string   `json:"rpId"`
	User       string   `json:"user"`
	Algorithms []int    `json:"algorithms"`
	IDs        []string `json:"ids"` // that the site takes, or for Create those that it has
	Hidden     bool     `json:"hidden"`
	Sealed     bool     `json:"sealed"` // the document has no origin
}

// passkeyRefusal is an exception of navigator.credentials.
type passkeyRefusal struct {
	Name    string `json:"failure"`
	Message string `json:"message"`
}

// askPasskeys does what a browser does with the passkeys of a phone. The document says nothing
// about its own address: a page must not sign in as another site.
func (c *BrowserContext) askPasskeys(_ context.Context, call *Call) (any, error) {
	var asked passkeyRequest
	if err := call.Arg(0, &asked); err != nil {
		return nil, err
	}
	site, inside := siteOfDocument(call.Frame())
	if site == nil || asked.Sealed {
		return passkeyRefusal{"NotAllowedError", "a document without an origin has no passkeys"}, nil
	}
	if asked.RPID == "" {
		asked.RPID = site.Hostname()
	}
	if host := site.Hostname(); host != asked.RPID && !strings.HasSuffix(host, "."+asked.RPID) {
		return passkeyRefusal{"SecurityError", fmt.Sprintf("a page of %s cannot use the passkeys of %s", host, asked.RPID)}, nil
	}
	request := webauthn.Request{RPID: asked.RPID, Challenge: asked.Challenge, Origin: site.Scheme + "://" + site.Host, CrossOrigin: inside}
	if asked.Create {
		return c.registerPasskey(&asked, request)
	}
	return c.signWithPasskey(&asked, request)
}

func (c *BrowserContext) registerPasskey(asked *passkeyRequest, request webauthn.Request) (any, error) {
	if len(asked.Algorithms) > 0 && !slices.Contains(asked.Algorithms, webauthn.ES256) {
		return passkeyRefusal{"NotSupportedError", "the site does not take ES256, the algorithm of these passkeys"}, nil
	}
	if c.findPasskey(asked, func(*passkey) {}) {
		return passkeyRefusal{"InvalidStateError", "the site has a passkey of this browser already"}, nil
	}
	p := Passkey{RPID: asked.RPID, UserHandle: asked.User}
	made, err := p.read()
	if err != nil {
		return nil, err
	}
	made.hidden = asked.Hidden
	answer, err := made.key.Register(request, made.ID)
	if err != nil {
		return nil, err
	}
	if err := c.addPasskey(made); err != nil {
		return nil, err
	}
	return struct {
		ID string `json:"id"`
		*webauthn.Registration
	}{made.ID, answer}, nil
}

func (c *BrowserContext) signWithPasskey(asked *passkeyRequest, request webauthn.Request) (any, error) {
	var used passkey
	if !c.findPasskey(asked, func(p *passkey) {
		p.SignCount++
		used = *p
	}) {
		return passkeyRefusal{"NotAllowedError", "there is no passkey for " + asked.RPID + " that the page takes"}, nil
	}
	answer, err := used.key.Sign(request, used.SignCount)
	if err != nil {
		return nil, err
	}
	return struct {
		ID         string `json:"id"`
		UserHandle string `json:"userHandle"`
		*webauthn.Assertion
	}{used.ID, used.UserHandle, answer}, nil
}

// findPasskey calls fn with the first passkey that the request names, with browserState.mu
// held. A site that names none to sign in finds those that are not hidden.
func (c *BrowserContext) findPasskey(asked *passkeyRequest, fn func(*passkey)) bool {
	c.browser.mu.Lock()
	defer c.browser.mu.Unlock()
	matches := func(p *passkey, id string) bool { return p.RPID == asked.RPID && p.ID == id }
	for _, id := range asked.IDs {
		for _, p := range c.passkeys.list {
			if matches(p, id) {
				fn(p)
				return true
			}
		}
	}
	if len(asked.IDs) > 0 || asked.Create {
		return false
	}
	for _, p := range c.passkeys.list {
		if matches(p, p.ID) && !p.hidden {
			fn(p)
			return true
		}
	}
	return false
}

// siteOfDocument returns the address that gives a frame its origin, or nil, and whether a
// frame around it has another origin. A document without an address, such as that of srcdoc,
// has the origin around it.
func siteOfDocument(f *Frame) (site *url.URL, inside bool) {
	for ; f != nil; f = f.ParentFrame() {
		u, err := url.Parse(f.URL())
		switch {
		case err != nil || u.Scheme != "http" && u.Scheme != "https":
		case site == nil:
			site = u
		case site.Scheme != u.Scheme || site.Host != u.Host:
			inside = true
		}
	}
	return site, inside
}
