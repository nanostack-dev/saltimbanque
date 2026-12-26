// As in ../../commands_scripts_test.go.
export default ({ unquote }) => ({
  commands: {
    'init-script': async (r, a) => {
      const who = r[a.next()];
      const args = a.option('args'), js = a.rest();
      // saltimbanque calls a function that it finds in the text.
      const content = args || /^\s*(\w+|\([^()]*\)) *=>/.test(js) ? `(${js})(...${JSON.stringify(args ?? [])})` : js;
      r.shared.installed.push(await who.addInitScript({ content }));
    },
    expose: async (r, a) => {
      const who = r[a.next()], name = unquote(a.next()), what = a.next(), text = unquote(a.rest());
      const functions = {
        sum: (_, ...args) => args.reduce((x, y) => x + y, 0),
        note: (_, ...args) => { r.shared.events.push(`${name} ${JSON.stringify(args)}`); return null; },
        fail: () => { throw new Error(text); },
        eval: ({ page }) => page.evaluate(text),
      };
      r.shared.installed.push(await who.exposeBinding(name, functions[what]));
    },
    remove: (r, a) => r.shared.installed[+a.next()].dispose(),
    'new-page': async (r, a) => {
      r.page = await r.context.newPage({ background: a.options().has('background') });
      r.tabs.push(r.page);
    },
  },
});
