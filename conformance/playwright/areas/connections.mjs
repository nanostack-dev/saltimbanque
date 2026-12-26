// As in ../../commands_connections_test.go.
import net from 'node:net';

export default ({ equal, playwright, program }) => {
  const headers = o => o.has('header') ? { 'X-Test': o.get('header') } : undefined;
  const freePort = () => new Promise(resolve => {
    const server = net.createServer().listen(0, '127.0.0.1', () => {
      const { port } = server.address();
      server.close(() => resolve(port));
    });
  });

  function connected(r, name, browser) {
    const entry = { browser, gone: new Promise(f => browser.on('disconnected', f)) };
    (r.shared.browsers ??= {})[name] = entry;
    r.shared.contexts.push(browser); // to close
    r.browser = browser;
  }

  async function useOpen(r, browser, path) {
    r.browser = browser;
    r.context = browser.contexts()[0];
    r.page = undefined;
    if (path) {
      await r.soon(() => {
        r.page = r.context.pages().find(p => p.url().endsWith(path));
        equal(!!r.page, true);
      });
    }
    r.tabs = [r.page].filter(Boolean);
  }

  return {
    commands: {
      serve: async (r, a) => {
        a.options(); // it has no limit
        const server = r.shared.remote = await playwright.chromium.launchServer({ ...program, host: '127.0.0.1' });
        r.shared.contexts.push(server);
        server.gone = new Promise(f => server.on('close', f));
      },
      server: async (r, a) => {
        const server = r.shared.remote, what = a.next();
        switch (what) {
          case 'close': return server.close();
          case 'closed': return server.gone;
          case 'address': {
            const at = new URL(server.wsEndpoint());
            equal([at.protocol, at.hostname, !!at.port, at.pathname.length >= 20], ['ws:', '127.0.0.1', true, true]);
            return;
          }
          default: throw new Error(`unknown word ${what}`);
        }
      },
      connect: async (r, a) => {
        const name = a.next(), o = a.options();
        const options = { headers: headers(o) };
        if (o.has('slow'))
          options.slowMo = parseInt(o.get('slow'), 10);
        connected(r, name, await playwright.chromium.connect(o.get('to') || r.shared.remote.wsEndpoint(), options));
        await r.openContext(o);
      },
      browser: async (r, a) => {
        const what = a.next(), { browser, gone } = r.shared.browsers[a.next()];
        switch (what) {
          case 'use':
            return useOpen(r, browser, a.next());
          case 'close': return browser.close();
          case 'gone': return gone;
          case 'there': return equal(browser.isConnected(), true);
          default: throw new Error(`unknown word ${what}`);
        }
      },
      debugged: async (r, a) => {
        const o = a.options(), port = await freePort();
        const args = ['--remote-debugging-port=' + port];
        if (o.has('arg'))
          args.push(o.get('arg'));
        r.shared.contexts.push(await playwright.chromium.launch({ ...program, args }));
        r.shared.port = `http://127.0.0.1:${port}`;
      },
      attach: async (r, a) => {
        const name = a.next(), o = a.options();
        let endpoint = r.shared.port;
        if (o.has('to'))
          endpoint = o.get('to');
        else if (o.has('ws'))
          endpoint = (await (await fetch(endpoint + '/json/version')).json()).webSocketDebuggerUrl;
        else if (o.has('slash'))
          endpoint += '/';
        connected(r, name, await playwright.chromium.connectOverCDP(endpoint, { headers: headers(o), isLocal: o.has('local'), noDefaults: o.has('untouched') }));
        await useOpen(r, r.browser, o.get('at'));
      },
      attached: (r, a) => {
        const want = JSON.parse(a.rest());
        return r.soon(() => equal(r.context.pages().map(p => p.url()).filter(url => url !== 'about:blank').sort(), want));
      },
    },
  };
};
