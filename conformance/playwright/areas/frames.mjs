// As in ../../commands_frames_test.go.
export default ({ equal, matcher, pathOf }) => {
  const frameOf = (r, word) => {
    if (/^\d+$/.test(word)) {
      return r.soon(() => {
        const frame = r.page.frames()[+word];
        if (!frame)
          throw new Error(`there are only ${r.page.frames().length} frames`);
        return frame;
      });
    }
    const frame = r.shared.frames[word] ?? r.page.frame({ name: word });
    if (!frame)
      throw new Error(`no frame ${word}`);
    return frame;
  };

  const tree = (r, f, indent = '') => {
    const below = f.childFrames().map(child => tree(r, child, indent + '  '));
    below.sort((a, b) => a[0] < b[0] ? -1 : 1);
    return [indent + pathOf(r, f.url()) + (f.name() ? ` (${f.name()})` : ''), ...below.flat()];
  };

  const fields = {
    name: f => f.name(),
    url: (f, r) => pathOf(r, f.url()),
    detached: f => f.isDetached(),
    parent: (f, r) => f.parentFrame() && pathOf(r, f.parentFrame().url()),
    children: f => f.childFrames().length,
    page: (f, r) => f.page() === r.page,
    main: (f, r) => f === r.page.mainFrame(),
    owner: async f => f.parentFrame() ? (await f.frameElement()).evaluate(e => e.name || e.id) : null,
  };

  return {
    shared: { frameOf },
    prefixes: {
      in: async (r, a) => {
        const inner = r.copy();
        inner.frame = await frameOf(r, a.next());
        await inner.do(a);
      },
    },
    commands: {
      'frame-tree': (r, a) => equal(tree(r, r.page.mainFrame()), matcher(a.next())),
      'keep-frame': async (r, a) => {
        const name = a.next();
        r.shared.frames[name] = await frameOf(r, a.next());
      },
      frame: async (r, a) => {
        const f = await frameOf(r, a.next()), want = JSON.parse(a.next()), got = {};
        for (const field of Object.keys(want))
          got[field] = await fields[field](f, r);
        equal(got, want);
      },
      'request-frame': async (r, a) => {
        const path = a.next(), want = await frameOf(r, a.next());
        const q = await r.soon(() => {
          const q = r.shared.requests.findLast(q => pathOf(r, q.url()) === path);
          if (!q)
            throw new Error(`no request for ${path} was told of`);
          return q;
        });
        if (q.frame() !== want)
          throw new Error(`the request is from another frame: ${q.frame().url()}`);
      },
    },
    // Playwright has them for pages only.
    events: {
      'frame-attached': { event: 'frameattached', fn: (r, say) => f => say(f.page()) },
      'frame-navigated': { event: 'framenavigated', fn: (r, say) => f => say(f.page(), pathOf(r, f.url())) },
      'frame-detached': { event: 'framedetached', fn: (r, say) => f => say(f.page(), f.isDetached()) },
    },
  };
};
