// As in ../../commands_emulation_test.go.
const size = text => {
  const [width, height] = text.split('x').map(Number);
  return { width, height };
};
const position = text => {
  const [latitude, longitude] = text.split(',').map(Number);
  return { latitude, longitude };
};
const media = { type: 'media', color: 'colorScheme', motion: 'reducedMotion', colors: 'forcedColors', contrast: 'contrast' };

export default ({ ask, duration, equal, playwright, unquote }) => ({
  options: {
    device: name => {
      const { defaultBrowserType, ...device } = playwright.devices[name] ?? { unknown: `there is no device ${name}` };
      if (device.unknown)
        throw new Error(`Cannot: ${device.unknown}`);
      return device;
    },
    screen: value => ({ screen: size(value) }),
    scale: value => ({ deviceScaleFactor: +value }),
    mobile: () => ({ isMobile: true }),
    touch: () => ({ hasTouch: true }),
    noviewport: () => ({ viewport: null }),
    color: value => ({ colorScheme: value || null }),
    motion: value => ({ reducedMotion: value || null }),
    colors: value => ({ forcedColors: value || null }),
    contrast: value => ({ contrast: value || null }),
    locale: locale => ({ locale }),
    timezone: timezoneId => ({ timezoneId }),
    agent: userAgent => ({ userAgent }),
    permissions: value => ({ permissions: value.split(',') }),
    position: value => ({ geolocation: position(value), permissions: ['geolocation'] }),
    offline: () => ({ offline: true }),
    csp: () => ({ bypassCSP: true }),
    noscript: () => ({ javaScriptEnabled: false }),
    noworkers: () => ({ serviceWorkers: 'block' }),
    navigation: value => ({ navigationTimeout: duration(value) }),
    headers: value => ({ extraHTTPHeaders: JSON.parse(value) }),
  },
  commands: {
    open: (r, a) => r.openContext(a.options()),
    viewport: (r, a) => r.page.setViewportSize(size(a.next())),
    'viewport-size': (r, a) => equal(r.page.viewportSize() ?? { width: 0, height: 0 }, size(a.next())),
    media: (r, a) => r.page.emulateMedia(Object.fromEntries(a.options().list.map(([name, value]) => [media[name], value || null]))),
    matches: async (r, a) => {
      const want = a.next() === 'true';
      equal(await r.page.evaluate(q => matchMedia(q).matches, a.rest()), want);
    },
    'set-headers': (r, a) => r[a.next()].setExtraHTTPHeaders(JSON.parse(a.next())),
    grant: (r, a) => {
      const names = unquote(a.next()).split(',').filter(Boolean);
      return r.context.grantPermissions(names, a.empty ? {} : { origin: a.next() });
    },
    revoke: r => r.context.clearPermissions(),
    position: async (r, a) => {
      const where = a.next();
      if (where !== 'none')
        await r.context.grantPermissions(['geolocation']);
      await r.context.setGeolocation(where === 'none' ? null : position(where));
    },
    offline: (r, a) => r.context.setOffline(a.next() === 'true'),
    wheel: (r, a) => r.page.mouse.wheel(+a.next(), +a.next()),
    sent: async (r, a) => {
      const path = a.next(), want = JSON.parse(a.next()), server = r.server.server;
      await ask({ op: 'wait', server, path });
      const { sent = {} } = await ask({ op: 'sent', server, path });
      const got = Object.fromEntries(Object.entries(sent).map(([name, values]) => [name.toLowerCase(), values.join(', ')]));
      equal(Object.fromEntries(Object.keys(want).map(name => [name, got[name] ?? null])), want);
    },
  },
});
