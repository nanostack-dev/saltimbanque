package conformance

import (
	"testing"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// passkeys install | count N
		"passkeys": func(r *runner, a *args) {
			switch what := a.next(); what {
			case "install":
				check(r.context.Passkeys().Install(r.ctx))
			case "count":
				list, err := r.context.Passkeys().List(r.ctx)
				check(err)
				equal(len(list), atoi(a.next()))
			default:
				failf("unknown passkeys command %q", what)
			}
		},
		// passkey NAME new RPID [count=N] | found RPID | add | used N | delete: the first two
		// keep it for the others, and {NAME}, {NAME.user}, {NAME.private} and {NAME.public} stand
		// for its texts. used compares all of it, with this count.
		"passkey": func(r *runner, a *args) {
			keys, name := r.context.Passkeys(), a.next()
			if r.passkeys == nil {
				r.passkeys = map[string]saltimbanque.Passkey{}
			}
			keep := func(k saltimbanque.Passkey) {
				r.passkeys[name] = k
				r.vars[name], r.vars[name+".user"] = k.ID, k.UserHandle
				r.vars[name+".private"], r.vars[name+".public"] = k.PrivateKey, k.PublicKey
			}
			switch what := a.next(); what {
			case "new":
				k := saltimbanque.Passkey{RPID: a.next()}
				if o := a.options().only("count"); o.has("count") {
					k.SignCount = uint32(atoi(o.get("count")))
				}
				made, err := keys.Create(r.ctx, k)
				check(err)
				keep(*made)
			case "found":
				list, err := keys.List(r.ctx, saltimbanque.Passkey{RPID: a.next()})
				check(err)
				equal(len(list), 1)
				keep(list[0])
			case "add":
				_, err := keys.Create(r.ctx, r.passkeys[name])
				check(err)
			case "used":
				k := r.passkeys[name]
				list, err := keys.List(r.ctx, saltimbanque.Passkey{ID: k.ID})
				check(err)
				k.SignCount = uint32(atoi(a.next()))
				equal(plainJSON(list), plainJSON([]saltimbanque.Passkey{k}))
			case "delete":
				check(keys.Delete(r.ctx, r.passkeys[name].ID))
			default:
				failf("unknown passkey command %q", what)
			}
		},
	}, native: map[string]func(*testing.T){}})
}
