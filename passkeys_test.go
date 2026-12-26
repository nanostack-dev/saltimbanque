package saltimbanque

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	registerJS = `async (more = {}) => (await navigator.credentials.create({ publicKey: {
		challenge: new Uint8Array([1, 2]), rp: { name: 'Shop' }, user: { id: new Uint8Array([9]), name: 'u', displayName: 'U' },
		pubKeyCredParams: [{ type: 'public-key', alg: -7 }], authenticatorSelection: { residentKey: 'required' }, ...more } })).id`
	signInJS = `async (more = {}) => { try {
		const k = await navigator.credentials.get({ publicKey: { challenge: new Uint8Array([1, 2]), ...more } });
		return k.id + ' ' + new TextDecoder().decode(k.response.clientDataJSON);
	} catch (e) { return e.name + ': ' + e.message; } }`
)

func TestPasskeys(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	b := launchBrowser(t)
	p := pageOf(t, b)
	openAt(t, p, s.Prefix+"/empty.html")
	keys := p.Context().Passkeys()
	do(t, keys.Install(testContext(t))) // in the page that is open
	do(t, keys.Install(testContext(t)))
	id := script[string](t, p, registerJS)
	if got := script[string](t, p, signInJS); got != id+` {"type":"webauthn.get","challenge":"AQI","origin":"`+s.Prefix+`","crossOrigin":false}` {
		t.Errorf("got %s", got)
	}

	// The next context has the passkey of the file, from its first page on.
	state, err := p.Context().StorageState(testContext(t), IncludePasskeys())
	do(t, err)
	path := filepath.Join(t.TempDir(), "state.json")
	do(t, state.Save(path))
	state, err = LoadStorageState(path)
	do(t, err)
	equal(t, "uses", state.Passkeys[0].SignCount, 1)
	next := pageOf(t, b, WithStorageState(state))
	openAt(t, next, s.Prefix+"/empty.html")
	if got := script[string](t, next, signInJS); !strings.HasPrefix(got, id) {
		t.Errorf("got %s", got)
	}
	do(t, next.Context().SetStorageState(testContext(t), nil))
	list, err := next.Context().Passkeys().List(testContext(t))
	do(t, err)
	equal(t, "passkeys after an empty state", len(list), 0)
	if plain, err := p.Context().StorageState(testContext(t)); err != nil || plain.Passkeys != nil {
		t.Errorf("nobody asked for passkeys: %v, %v", plain, err)
	}

	// The private key is a secret of the context.
	private := state.Passkeys[0].PrivateKey
	if err := p.Evaluate(testContext(t), "k => { throw new Error('x' + k) }", nil, private); err == nil || strings.Contains(err.Error(), private) {
		t.Errorf("the error shows the private key: %v", err)
	}
}

// A page signs in as itself only, whatever it says.
func TestPasskeysOfOtherSites(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	p := pageOf(t, launchBrowser(t))
	keys := p.Context().Passkeys()
	do(t, keys.Install(testContext(t)))
	_, err := keys.Create(testContext(t), Passkey{RPID: "localhost"})
	do(t, err)
	openAt(t, p, s.Prefix+"/empty.html")
	do(t, p.SetContent(testContext(t), `<iframe name="other" src="`+s.Cross+`/empty.html"></iframe><iframe name="same" srcdoc="hi"></iframe>
		<iframe name="sealed" sandbox="allow-scripts" src="`+s.Prefix+`/empty.html"></iframe>`))
	ask := func(frame string) (got string) {
		t.Helper()
		do(t, p.Frame(frame).Evaluate(testContext(t), signInJS, &got, map[string]string{"rpId": "localhost"}))
		return got
	}
	has := func(got, want string) {
		t.Helper()
		if !strings.Contains(got, want) {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	has(ask("same"), `"origin":"`+s.Prefix+`","crossOrigin":false`)
	has(ask("other"), "SecurityError: a page of 127.0.0.1 cannot use the passkeys of localhost")
	has(ask("sealed"), "NotAllowedError: a document without an origin has no passkeys")
	_, err = keys.Create(testContext(t), Passkey{RPID: "127.0.0.1"})
	do(t, err)
	var got string
	do(t, p.Frame("other").Evaluate(testContext(t), signInJS, &got))
	has(got, `"origin":"`+s.Cross+`","crossOrigin":true`)
}

func TestPasskeysAsked(t *testing.T) {
	t.Parallel()
	s := startServer(t)
	p := pageOf(t, launchBrowser(t))
	keys := p.Context().Passkeys()
	do(t, keys.Install(testContext(t)))
	openAt(t, p, s.Prefix+"/empty.html")
	equal(t, "another algorithm", script[string](t, p, "() => ("+registerJS+")({ pubKeyCredParams: [{ type: 'public-key', alg: -257 }] }).catch(e => e.name)"), "NotSupportedError")

	// A passkey that is not resident is found by its name only, and not made twice.
	id := script[string](t, p, registerJS+"\n", map[string]any{"authenticatorSelection": map[string]string{}})
	equal(t, "without a name", script[string](t, p, signInJS), "NotAllowedError: there is no passkey for localhost that the page takes")
	const byName = "async id => { const list = [{ type: 'public-key', id: Uint8Array.from(atob(id.replace(/-/g, '+').replace(/_/g, '/')), c => c.charCodeAt()) }];"
	equal(t, "with its name", script[string](t, p, byName+"return (await navigator.credentials.get({ publicKey: { challenge: new Uint8Array(1), allowCredentials: list } })).id }", id), id)
	equal(t, "twice", script[string](t, p, byName+"return ("+registerJS+")({ excludeCredentials: list }).catch(e => e.name) }", id), "InvalidStateError")

	// The offer in a field of a form waits, until the page ends it.
	equal(t, "conditional", script[string](t, p, `async () => {
		const c = new AbortController();
		const asked = navigator.credentials.get({ mediation: 'conditional', signal: c.signal, publicKey: { challenge: new Uint8Array(1) } }).catch(e => e.name);
		const first = await Promise.race([asked, new Promise(f => setTimeout(() => f('waits'), 100))]);
		c.abort();
		return first + ' ' + await asked;
	}`), "waits AbortError")
	equal(t, "instance", script[bool](t, p, "async () => (await navigator.credentials.create({ publicKey: { challenge: new Uint8Array(1), rp: { name: 'a' }, user: { id: new Uint8Array(1), name: 'a', displayName: 'a' }, pubKeyCredParams: [] } })) instanceof PublicKeyCredential"), true)
}

func TestPasskeysRefuse(t *testing.T) {
	t.Parallel()
	c := pageOf(t, launchBrowser(t)).Context()
	keys := c.Passkeys()
	good, err := keys.Create(testContext(t), Passkey{RPID: "a.test", SignCount: 3})
	do(t, err)
	other, err := keys.Create(testContext(t), Passkey{RPID: "a.test"})
	do(t, err)
	for want, p := range map[string]Passkey{
		`the RPID of the passkey for ""`:              {},
		`write the host of the site`:                  {RPID: "https://a.test"},
		"the ID of the passkey":                       {RPID: "a", ID: "a+b="},
		"the UserHandle of the passkey":               {RPID: "a", UserHandle: "?"},
		"the PrivateKey of the passkey":               {RPID: "a", PrivateKey: "AQID"},
		"give it together with the public key":        {RPID: "a", PublicKey: good.PublicKey},
		"it belongs to another private key: leave it": {RPID: "a", PrivateKey: good.PrivateKey, PublicKey: other.PublicKey},
	} {
		_, err := keys.Create(testContext(t), p)
		failsWith(t, err, ErrInvalid, want)
		err = c.SetStorageState(testContext(t), &StorageState{Passkeys: []Passkey{p}})
		failsWith(t, err, ErrInvalid, want)
	}
	again, err := keys.Create(testContext(t), *good) // in place of itself
	do(t, err)
	equal(t, "the same", *again, *good)
	list, err := keys.List(testContext(t), Passkey{ID: good.ID, RPID: "a.test"}, Passkey{RPID: "b"})
	do(t, err)
	equal(t, "found", len(list), 1)
	do(t, keys.Delete(testContext(t), good.ID))
	failsWith(t, keys.Delete(testContext(t), good.ID), ErrInvalid, "there is no passkey")
	raw, err := json.Marshal(other)
	do(t, err)
	if !strings.HasPrefix(string(raw), `{"id":"`+other.ID+`","rpId":"a.test","userHandle":"`) {
		t.Errorf("%s", raw[:60])
	}

	ctx, cancel := context.WithDeadlineCause(t.Context(), time.Now(), errors.New("too late"))
	defer cancel()
	failsWith(t, keys.Install(ctx), context.DeadlineExceeded)
	do(t, keys.Install(testContext(t))) // it was not half there
	do(t, c.Close())
	_, err = keys.Create(testContext(t), Passkey{RPID: "a"})
	failsWith(t, err, ErrClosed)
}
