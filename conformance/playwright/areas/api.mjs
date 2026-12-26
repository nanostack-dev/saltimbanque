// As in ../../commands_api_test.go.
import { cookieWords } from './cookies.mjs';
import { certificatesOf } from './certificates.mjs';
import { credentialsOf, proxyOf } from './proxies.mjs';

function pairs(value, to) {
  for (const [name, one] of Object.entries(value))
    [one].flat().forEach(v => to.append(name, v));
  return to;
}

export function requestOptions(o, r, { duration }) {
  const out = {};
  if (o.query)
    out.params = pairs(o.query, new URLSearchParams());
  if (o.json !== undefined)
    out.data = o.json;
  if (o.body !== undefined)
    out.data = Buffer.from(o.body);
  if (o.form)
    out.form = pairs(o.form, new FormData());
  if (o.fields) {
    out.multipart = pairs(o.fields, new FormData());
    for (const [name, f] of Object.entries(o.files ?? {}))
      out.multipart.append(name, new File([f.body], f.name, f.type ? { type: f.type } : {}));
  }
  if (o.headers || o.type)
    out.headers = { ...(o.type ? { 'content-type': o.type } : {}), ...o.headers };
  if (o.redirects !== undefined)
    out.maxRedirects = o.redirects;
  if (o.retries !== undefined)
    out.maxRetries = o.retries;
  if (o.fail)
    out.failOnStatusCode = true;
  if (o.insecure)
    out.ignoreHTTPSErrors = true;
  if (o.timeout)
    out.timeout = duration(o.timeout);
  if (o.method)
    out.method = o.method;
  if (o.url)
    out.url = r.server.prefix + o.url;
  return out;
}

export default kit => {
  const { duration, equal, expect, playwright, unquote } = kit;
  const api = r => r.shared.client ?? r.page.request;

  const named = (headers, want) => Object.fromEntries(Object.keys(want).map(name => [name, headers[name.toLowerCase()] ?? null]));

  // The parts of a form with files: disposition, type and content.
  function parts(sent) {
    const boundary = sent.headers['content-type'].match(/boundary=(.*)$/)[1].replace(/^"|"$/g, '');
    return sent.body.split(`--${boundary}`).slice(1, -1).map(part => {
      const [, head, body] = part.match(/^\r\n([\s\S]*?)\r\n\r\n([\s\S]*)\r\n$/);
      const header = name => head.match(new RegExp(`^${name}: (.*)$`, 'im'))?.[1] ?? '';
      return [header('content-disposition'), header('content-type'), body];
    });
  }

  async function field(r, a, name, want) {
    switch (name) {
      case 'status': return a.status();
      case 'statusText': return a.statusText();
      case 'ok': return a.ok();
      case 'url': return a.url().startsWith(r.server.prefix) ? a.url().slice(r.server.prefix.length) : a.url();
      case 'text': return a.text();
      case 'json': return a.json();
      case 'headers': return named(a.headers(), want);
      case 'setCookies': return a.headersArray().filter(h => h.name.toLowerCase() === 'set-cookie').map(h => h.value);
      case 'sent': {
        const sent = await a.json();
        return Object.fromEntries(Object.entries(want).map(([k, v]) => [k, k === 'headers' ? named(sent.headers, v) : sent[k]]));
      }
      case 'parts': return parts(await a.json());
      case 'local': return ['127.0.0.1', '::1'].includes((await a.serverAddr()).ipAddress);
      case 'certificate': return (await a.securityDetails())?.subjectName ?? null;
      case 'timing': {
        const t = a.timing();
        const opened = t.connectStart >= 0 && t.connectEnd >= t.connectStart && (t.secureConnectionStart < 0 || t.secureConnectionStart >= t.connectStart && t.connectEnd >= t.secureConnectionStart);
        if (t.requestStart < 0 || t.responseStart < t.requestStart || t.responseEnd < t.responseStart)
          return 'wrong';
        return opened ? t.secureConnectionStart >= 0 ? 'secure' : 'opened' : 'reused';
      }
    }
    throw new Error(`an answer has no field ${name}`);
  }

  const commands = {
    client: async (r, a) => {
      const o = JSON.parse(a.next());
      r.shared.client = await playwright.request.newContext({
        ...(o.base ? { baseURL: o.base } : {}), ...(o.headers ? { extraHTTPHeaders: o.headers } : {}), ...(o.agent ? { userAgent: o.agent } : {}),
        ...(o.insecure ? { ignoreHTTPSErrors: true } : {}), ...(o.redirects !== undefined ? { maxRedirects: o.redirects } : {}), ...(o.fail ? { failOnStatusCode: true } : {}),
        ...(o.proxy ? { proxy: proxyOf(o.proxy) } : {}), ...(o.certificates ? { clientCertificates: certificatesOf(o.certificates) } : {}), ...(o.login ? { httpCredentials: credentialsOf(o.login) } : {}),
        ...(o.state ? { storageState: o.state === 'mine' ? await api(r).storageState() : o.state } : {}), timeout: o.timeout ? duration(o.timeout) : 10000,
      });
    },
    'client-close': r => api(r).dispose(),
    'client-state': async (r, a) => {
      const state = await api(r).storageState();
      equal({
        cookies: Object.fromEntries(state.cookies.map(k => [k.name, k.value])),
        origins: Object.fromEntries(state.origins.map(o => [o.origin.replace(r.server.prefix, ''), Object.fromEntries(o.localStorage.map(i => [i.name, i.value]))])),
      }, JSON.parse(a.next()));
    },
    fetch: async (r, a) => {
      const method = a.next(), url = unquote(a.next());
      const o = a.empty ? {} : JSON.parse(a.next());
      r.shared.answer = await api(r).fetch(url.startsWith('/') ? r.server.prefix + url : url, { ...requestOptions(o, r, kit), method });
    },
    answer: async (r, a) => {
      const want = JSON.parse(a.rest()), got = {};
      for (const [name, value] of Object.entries(want))
        got[name] = await field(r, r.shared.answer, name, value);
      equal(got, want);
    },
    'answer-ok': r => expect(r.shared.answer).toBeOK(),
    'answer-not-ok': r => expect(r.shared.answer).not.toBeOK(),
    ...cookieWords(kit, 'client-', api),
  };

  return { commands };
};
