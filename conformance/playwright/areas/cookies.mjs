// As in ../../commands_cookies_test.go.
export default ({ equal, matcher }) => ({
  commands: {
    'add-cookies': (r, a) => r.context.addCookies(JSON.parse(a.next())),
    cookies: async (r, a) => {
      const want = JSON.parse(a.next()), urls = [];
      while (!a.empty)
        urls.push(a.next());
      const list = await r.context.cookies(urls);
      list.sort((a, b) => a.name < b.name ? -1 : 1);
      equal(list.map(k => {
        const all = { ...k, expires: k.expires === -1 ? 'session' : 'later' };
        return want.length ? Object.fromEntries(Object.entries(all).filter(([name]) => name in want[0])) : all;
      }), want);
    },
    'clear-cookies': (r, a) => {
      const o = a.options(), filter = {};
      for (const name of ['name', 'domain', 'path']) {
        if (o.has(name))
          filter[name] = matcher(o.get(name));
      }
      return r.context.clearCookies(filter);
    },
  },
});
