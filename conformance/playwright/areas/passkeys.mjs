// As in ../../commands_passkeys_test.go.
export default ({ equal }) => ({
  commands: {
    passkeys: async (r, a) => {
      if (a.next() === 'install')
        return r.context.credentials.install();
      equal((await r.context.credentials.get()).length, +a.next());
    },
    passkey: async (r, a) => {
      const all = r.context.credentials, name = a.next(), kept = r.shared.passkeys ??= {};
      const keep = k => {
        kept[name] = k;
        Object.assign(r.vars, { [name]: k.id, [name + '.user']: k.userHandle, [name + '.private']: k.privateKey, [name + '.public']: k.publicKey });
      };
      switch (a.next()) {
        case 'new': {
          const site = a.next(), o = a.options();
          return keep(await all.create(site, o.has('count') ? { signCount: +o.get('count') } : {}));
        }
        case 'found': {
          const list = await all.get({ rpId: a.next() });
          equal(list.length, 1);
          return keep(list[0]);
        }
        case 'add':
          return void await all.create(kept[name].rpId, kept[name]);
        case 'used':
          return equal(await all.get({ id: kept[name].id }), [{ ...kept[name], signCount: +a.next() }]);
        case 'delete':
          return all.delete(kept[name].id);
      }
      throw new Error('unknown passkey command');
    },
  },
});
