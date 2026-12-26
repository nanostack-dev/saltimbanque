// As in ../../commands_routes_test.go.
import fs from 'node:fs';
import path from 'node:path';

import { requestOptions } from './api.mjs';

export default kit => {
  const { failure, matcher, parseLines, pathOf, temporary, unquote } = kit;
  const wanted = (r, word) => word.startsWith('regex:') ? matcher(word.slice('regex:'.length)) : word.startsWith('/') ? r.server.prefix + word : word;

  function gate(r, name) {
    const gates = r.shared.gates ??= {};
    if (!gates[name]) {
      let open;
      const promise = new Promise(f => open = f);
      gates[name] = { promise, open };
    }
    return gates[name];
  }

  function changed(headers, by) {
    const all = { ...headers };
    for (const [name, value] of Object.entries(by)) {
      delete all[name.toLowerCase()];
      if (value !== null)
        all[name.toLowerCase()] = value;
    }
    return all;
  }

  function overrides(r, q, a) {
    if (a.empty)
      return undefined;
    const { url, method, headers, add, body } = JSON.parse(a.next());
    return {
      ...(url !== undefined ? { url: url.startsWith('/') ? r.server.prefix + url : url } : {}),
      ...(method !== undefined ? { method } : {}),
      ...(headers ? { headers } : {}),
      ...(add ? { headers: changed(q.headers(), add) } : {}),
      ...(body !== undefined ? { postData: body } : {}),
    };
  }

  async function reply(r, a) {
    if (a.empty)
      return undefined;
    const { status, headers, type, body, json, file, from } = JSON.parse(a.next());
    let local;
    if (file) {
      local = path.join(fs.mkdtempSync(path.join(temporary, 'reply-')), path.basename(file));
      fs.writeFileSync(local, Buffer.from(await (await fetch(`${r.server.cross}/${file}`)).arrayBuffer()));
    }
    return {
      ...(from ? { response: r.shared.answer } : {}),
      ...(status !== undefined ? { status } : {}), ...(headers ? { headers } : {}), ...(type ? { contentType: type } : {}),
      ...(body !== undefined ? { body } : {}), ...(json !== undefined ? { json } : {}), ...(local ? { path: local } : {}),
    };
  }

  const actions = {
    note: (r, _, a) => { r.shared.events.push(unquote(a.rest())); },
    is: async (r, route, a) => {
      const q = route.request();
      r.shared.requests.push(q);
      await r.do(new a.constructor(`request ${pathOf(r, q.url())} ${a.next()}`, null));
    },
    wait: (r, _, a) => gate(r, a.next()).promise,
    remove: (r, _, a) => r.do(new a.constructor(`remove ${a.next()}`, null)),
    continue: (r, route, a) => route.continue(overrides(r, route.request(), a)),
    fallback: (r, route, a) => route.fallback(overrides(r, route.request(), a)),
    fetch: async (r, route, a) => {
      const o = a.empty ? {} : JSON.parse(a.next());
      r.shared.answer = await route.fetch(requestOptions(o, r, kit));
    },
    run: (r, _, a) => r.do(a),
    answer: (r, _, a) => r.do(new a.constructor(`answer ${a.rest()}`, null)),
    fulfill: async (r, route, a) => route.fulfill(await reply(r, a)),
    abort: (_, route, a) => route.abort(a.empty ? undefined : a.next()),
    fails: async (r, route, a) => {
      const text = unquote(a.next()), error = await failure(() => decide(r, route, a));
      if (!text.split('|').some(t => error?.message.includes(t)))
        throw new Error(`want a failure with ${text}: ${error}`);
    },
  };
  const decide = async (r, route, a) => actions[a.next()](r, route, a);

  const commands = {
    mock: async (r, a) => {
      const who = r[a.next()], pattern = wanted(r, unquote(a.next())), times = a.option('times');
      const lines = parseLines(a.rest().split('\n')), own = r.copy(), Args = a.constructor;
      r.shared.installed.push(await who.route(pattern, async route => {
        try {
          for (const line of lines)
            await decide(own, route, new Args(line.text, null));
        } catch (e) {
          r.shared.events.push(`wrong: ${e.message}`);
          await route.abort().catch(() => {}); // saltimbanque does that itself
        }
      }, times ? { times } : {}));
    },
    let: (r, a) => gate(r, a.next()).open(),
    'unroute-all': (r, a) => r[a.next()].unrouteAll({ behavior: 'wait' }),
  };

  return { commands };
};
