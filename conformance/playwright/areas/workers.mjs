// As in ../../commands_workers_test.go.
export default ({ equal, pathOf }) => {
  const addressOf = (r, w) => pathOf(r, w.url()).replace(/^blob:.*/, 'blob').replace(/^chrome-extension:\/\/\w+\//, '');
  const asker = (r, q) => q.serviceWorker() ? addressOf(r, q.serviceWorker()) : 'page';
  const meet = r => w => {
    const at = addressOf(r, w);
    r.shared.events.push('started ' + at);
    w.on('console', m => r.shared.events.push('wrote ' + m.text()));
    w.on('close', () => r.shared.events.push('ended ' + at));
    (r.shared.workers ??= []).push(w);
  };
  // Playwright calls only real functions, not those of a text.
  const script = js => `(v => typeof v === 'function' ? v() : v)(\n${js}\n)`;
  return {
    commands: {
      'hear-workers': (r, a) => {
        const what = a.next();
        if (what === 'running')
          return r.context.serviceWorkers().forEach(meet(r));
        what === 'page' ? r.page.on('worker', meet(r)) : r.context.on('serviceworker', meet(r));
      },
      worker: async (r, a) => {
        const n = +a.next();
        const w = await r.soon(() => {
          if (!r.shared.workers?.[n])
            throw new Error(`only ${r.shared.workers?.length ?? 0} workers have started`);
          return r.shared.workers[n];
        });
        switch (a.next()) {
          case 'eval': return await w.evaluate(script(a.rest()));
          case 'want': {
            const want = JSON.parse(a.next());
            return equal(await w.evaluate(script(a.rest())), want);
          }
          case 'soon': {
            const want = JSON.parse(a.next()), js = script(a.rest());
            return await r.soon(async () => equal(await w.evaluate(js), want));
          }
          case 'handle': {
            const name = a.next();
            (r.shared.kept ??= {})[name] = await w.evaluateHandle(script(a.rest()));
            return;
          }
        }
        throw new Error('a worker cannot do that');
      },
      workers: (r, a) => {
        const want = JSON.parse(a.next());
        return r.soon(() => equal(r.page.workers().map(w => addressOf(r, w)), want));
      },
      'service-workers': (r, a) => {
        const want = JSON.parse(a.next());
        return r.soon(() => equal(r.context.serviceWorkers().map(w => addressOf(r, w)), want));
      },
      'requested-by': (r, a) => {
        const path = a.next(), want = JSON.parse(a.next());
        return r.soon(() => equal(r.shared.requests.filter(q => pathOf(r, q.url()) === path).map(q => asker(r, q)).sort(), want));
      },
      'next-message': async (r, a) => {
        const name = a.next();
        const [m] = await Promise.all([r.page.waitForEvent('console'), r.at.evaluate(script(a.rest()))]);
        m.args().forEach((h, i) => { (r.shared.kept ??= {})[name + i] = h; });
      },
    },
    events: {
      'request-worker': { event: 'request', fn: (r, say) => q => {
        r.shared.requests.push(q);
        say(q.serviceWorker() ? null : q.frame().page(), pathOf(r, q.url()), asker(r, q));
      } },
      'message-worker': { event: 'console', fn: (r, say) => m => say(m.page(), m.text(), m.worker() ? addressOf(r, m.worker()) : 'page') },
    },
  };
};
