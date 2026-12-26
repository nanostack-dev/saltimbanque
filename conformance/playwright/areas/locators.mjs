// As in ../../commands_locators_test.go.

export default ({ equal, locate, playwright }) => {
  const register = async (text, options) => {
    const at = text.indexOf('=');
    const name = text.slice(0, at);
    // All contexts share the engines, so each case has names of its own.
    await playwright.selectors.register(name, `((made) => ({ query: (root, body) => made.queryAll(root, body)[0], queryAll: (root, body) => made.queryAll(root, body) }))((${text.slice(at + 1)}))`, options)
        .catch(error => {
          if (!String(error).includes('already registered'))
            throw error;
        });
    return {};
  };
  return {
    options: {
      onlyvisible: () => ({ locateOnlyVisible: true }),
      engine: text => register(text, { contentScript: true }),
      pageengine: text => register(text),
    },
    commands: {
      normalized: async (r, a) => {
        const l = locate(r.at, a.next()), want = locate(r.page, a.next());
        equal((await l.normalize()).toString(), want.toString());
      },
      highlight: async (r, a) => {
        const name = a.next(), l = locate(r.at, a.next());
        await l.highlight(a.empty ? {} : { style: JSON.parse(a.next()) });
        (r.shared.highlights ??= {})[name] = l;
      },
      unhighlight: (r, a) => r.shared.highlights[a.next()].hideHighlight(),
      'hide-highlights': r => r.page.hideHighlight(),
      'soon-picture': async (r, a) => {
        const text = a.rest();
        await r.soon(() => r.copy().play([{ number: 0, text: 'picture ' + text, block: null }]));
      },
    },
  };
};
