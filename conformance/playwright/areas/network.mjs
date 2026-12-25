// As in ../../network_test.go.
export default ({ equal, matcher, pathOf, unquote }) => {
  const requested = (r, path) => r.soon(() => {
    const q = r.shared.requests.findLast(q => pathOf(r, q.url()) === path);
    if (!q)
      throw new Error(`no request for ${path} was told of`);
    return q;
  });

  const within = names => async headers => {
    const all = Object.fromEntries((await headers).map(({ name, value }) => [name.toLowerCase(), value]));
    return Object.fromEntries(Object.keys(names).map(name => [name, all[name.toLowerCase()] ?? null]));
  };
  const listed = headers => Object.entries(headers).map(([name, value]) => ({ name, value }));
  const larger = (n, limit) => n > limit ? limit : n;

  const requestFields = {
    method: q => q.method(),
    type: q => q.resourceType(),
    navigation: q => q.isNavigationRequest(),
    worker: q => !!q.serviceWorker(),
    answered: q => q.existingResponse() !== null,
    from: (q, _, r) => q.redirectedFrom() && pathOf(r, q.redirectedFrom().url()),
    to: (q, _, r) => q.redirectedTo() && pathOf(r, q.redirectedTo().url()),
    headers: (q, want) => within(want)(listed(q.headers())),
    allHeaders: async (q, want) => within(want)(listed(await q.allHeaders())),
    body: q => q.postData(),
    bytes: q => [...q.postDataBuffer()],
    bodySize: async q => (await q.sizes()).requestBodySize,
    responseSize: async q => (await q.sizes()).responseBodySize,
    headersLargerThan: async (q, want) => larger((await q.sizes()).requestHeadersSize, want),
    responseHeadersLargerThan: async (q, want) => larger((await q.sizes()).responseHeadersSize, want),
    failure: async q => { await q.response(); return q.failure()?.errorText ?? ''; },
    response: async q => await q.response() !== null,
  };
  const responseFields = {
    status: s => s.status(),
    statusText: s => s.statusText(),
    ok: s => s.ok(),
    serviceWorker: s => s.fromServiceWorker(),
    responseHeaders: (s, want) => within(want)(listed(s.headers())),
    allResponseHeaders: async (s, want) => within(want)(listed(await s.allHeaders())),
    text: s => s.text(),
    json: s => s.json(),
    http: s => s.httpVersion(),
    finished: async s => { const error = await s.finished(); if (error) throw error; return true; },
    timing: async s => { await s.finished(); return timingOf(s.request().timing()); },
  };

  function timingOf(t) {
    if (!t.startTime || t.responseEnd < 0 || t.responseEnd < t.responseStart || t.responseStart < t.requestStart && t.responseStart >= 0 || t.requestStart < t.connectEnd)
      throw new Error(`wrong order: ${JSON.stringify(t)}`);
    return t.responseStart < 0 ? 'cache' : t.connectStart < 0 ? 'reused' : 'connected';
  }

  const wanted = (r, word) => word.startsWith('regex:') ? matcher(word.slice('regex:'.length)) : word.startsWith('/') ? r.server.prefix + word : word;

  const commands = {
    request: async (r, a) => {
      const q = await requested(r, a.next()), want = JSON.parse(a.next()), got = {};
      for (const [field, value] of Object.entries(want)) {
        if (requestFields[field]) {
          got[field] = await requestFields[field](q, value, r);
          continue;
        }
        const response = await q.response();
        got[field] = response && await responseFields[field](response, value);
      }
      equal(got, want);
    },
    parse: async (r, a) => { (await requested(r, a.next())).postDataJSON(); },
  };

  const prefixes = {
    'wait-request': async (r, a) => {
      const [q] = await Promise.all([r.page.waitForRequest(wanted(r, unquote(a.next()))), r.copy().do(a)]);
      r.shared.requests.push(q);
    },
    'wait-response': async (r, a) => {
      const word = unquote(a.next());
      const match = word.startsWith('text=') ? async s => (await s.text()).includes(word.slice('text='.length)) : wanted(r, word);
      const [s] = await Promise.all([r.page.waitForResponse(match), r.copy().do(a)]);
      r.shared.requests.push(s.request());
    },
  };

  return { commands, prefixes };
};
