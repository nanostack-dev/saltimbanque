// As in ../../commands_chromium_test.go.
import framesArea from './frames.mjs';
import harArea from './har.mjs';

export default tools => {
  const { equal } = tools;
  const { fits } = harArea(tools).shared, { frameOf } = framesArea(tools).shared;

  async function speak(r, s, what, a) {
    const params = () => a.empty ? undefined : JSON.parse(a.rest());
    switch (what) {
      case 'send': {
        const method = a.next();
        return void await s.send(method, params());
      }
      case 'answers': {
        const want = JSON.parse(a.next()), method = a.next();
        return fits(await s.send(method, params()), want, method);
      }
      case 'hear': {
        const name = a.next();
        name === 'all' ? s.on('event', e => s.heard.push(e)) : s.on(name, params => s.heard.push({ method: name, params }));
        return;
      }
      case 'heard': {
        const want = JSON.parse(a.rest());
        return r.soon(() => fits(s.heard, want, 'events'));
      }
      case 'detach': return s.detach();
      case 'over': return s.over;
    }
    throw new Error(`a session has no ${what}`);
  }

  return {
    commands: {
      protocol: async (r, a) => {
        const name = a.next(), what = a.next(), all = r.shared.protocols ??= {};
        let s;
        switch (what) {
          case 'page': s = await r.context.newCDPSession(r.page); break;
          case 'frame': s = await r.context.newCDPSession(await frameOf(r, a.next())); break;
          case 'browser': s = await r.browser.newBrowserCDPSession(); break;
          default: return speak(r, all[name], what, a);
        }
        s.heard = [];
        s.over = new Promise(f => s.on('close', f));
        all[name] = s;
      },
      coverage: async (r, a) => {
        const { coverage } = r.page;
        if (a.next() === 'stop') {
          const js = await coverage.stopJSCoverage(), css = await coverage.stopCSSCoverage();
          return fits({ js, css: css.map(({ url, text, ranges }) => ({
            url, text, ranges: ranges.map(({ start, end }) => [start, end]), used: ranges.map(({ start, end }) => text.slice(start, end)),
          })) }, JSON.parse(a.rest()), 'coverage');
        }
        const o = a.options();
        if (!o.has('css'))
          await coverage.startJSCoverage({ reportAnonymousScripts: o.has('anonymous') });
        if (!o.has('js'))
          await coverage.startCSSCoverage();
      },
      performance: async (r, a) => {
        if (a.next() === 'stop')
          return fits(JSON.parse((await r.browser.stopTracing()).toString()), JSON.parse(a.rest()), 'trace');
        const page = a.next() === 'page' ? r.page : undefined, o = a.options();
        await r.browser.startTracing(page, { screenshots: o.has('pictures'), ...(o.has('categories') ? { categories: o.get('categories').split(',') } : {}) });
      },
      webmcp: async (r, a) => {
        const { webmcp } = r.at;
        switch (a.next()) {
          case 'tools': {
            const tools = (await webmcp.tools()).sort((x, y) => x.name < y.name ? -1 : 1);
            // Ours always say it all.
            return fits(tools.map(({ annotations: { readOnly = false, untrustedContent = false, consequential = false } = {}, inputSchema = null, ...tool }) => ({ ...tool, inputSchema, readOnly, untrustedContent, consequential })), JSON.parse(a.rest()), 'tools');
          }
          case 'call': {
            const name = a.next(), timeout = a.option('timeout'), input = a.rest();
            r.shared.answered = undefined;
            r.shared.answered = await webmcp.callTool(name, input ? JSON.parse(input) : undefined, timeout ? { timeout: parseInt(timeout, 10) } : {});
            return;
          }
          case 'answer': return equal(r.shared.answered ?? null, JSON.parse(a.rest()));
        }
      },
    },
  };
};
