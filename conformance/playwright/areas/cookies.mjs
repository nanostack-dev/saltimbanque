// As in ../../commands_cookies_test.go.
export const cookieWords = ({ equal, matcher }, prefix, of) => ({
  [prefix + 'add-cookies']: (r, a) => of(r).addCookies(JSON.parse(a.next())),
  [prefix + 'cookies']: async (r, a) => {
    const want = JSON.parse(a.next()), urls = [];
    while (!a.empty)
      urls.push(a.next());
    const list = await of(r).cookies(urls);
    list.sort((a, b) => a.name < b.name ? -1 : 1);
    equal(list.map(k => {
      const all = { ...k, expires: k.expires === -1 ? 'session' : 'later' };
      return want.length ? Object.fromEntries(Object.entries(all).filter(([name]) => name in want[0])) : all;
    }), want);
  },
  [prefix + 'clear-cookies']: (r, a) => {
    const o = a.options(), filter = {};
    for (const name of ['name', 'domain', 'path']) {
      if (o.has(name))
        filter[name] = matcher(o.get(name));
    }
    return of(r).clearCookies(filter);
  },
});

export default kit => ({ commands: cookieWords(kit, '', r => r.context) });
