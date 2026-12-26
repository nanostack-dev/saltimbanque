// As in ../../commands_traces_test.go.
import fs from 'node:fs';

import harArea from './har.mjs';

export default tools => {
  const { harFile, unzip, names, fits, recorder } = harArea(tools).shared;
  const { pathOf } = tools;

  async function eventsOf(r, name) {
    const raw = fs.readFileSync(await harFile(r, name));
    return ['trace.trace', 'trace.network'].flatMap(member => unzip(raw, member).toString().split('\n').filter(Boolean).map(line => JSON.parse(line)));
  }

  async function traced(r, name, kind) {
    if (kind === 'files')
      return names(fs.readFileSync(await harFile(r, name)));
    const events = await eventsOf(r, name);
    if (kind === 'actions')
      return events.filter(e => e.type === 'before').map(e => e.method);
    return events.filter(e => e.type === kind).map(e => {
      const inner = e.snapshot ?? e;
      if (inner.request)
        inner.request.url = pathOf(r, inner.request.url);
      return inner;
    });
  }

  async function snapshotsOf(r, name, method, phase) {
    let call;
    const nodes = {}, out = [];
    for (const e of await eventsOf(r, name)) {
      if (e.type === 'before' && e.method === method)
        call ??= e.callId;
      if (e.type !== 'frame-snapshot')
        continue;
      const { html, frameId, callId, phase: at } = e.snapshot, own = [];
      const before = nodes[frameId] ??= [];
      const write = v => {
        if (Array.isArray(v) && Array.isArray(v[0]))
          return v[0][0] ? before.at(-v[0][0])[v[0][1]] : own[v[0][1]];
        let text = v;
        if (Array.isArray(v)) {
          const [tag, attributes = {}, ...inside] = v;
          const fields = ['__playwright_value_', '__playwright_checked_', '__playwright_target__'].filter(f => f in attributes);
          text = '<' + tag.toLowerCase() + fields.map(f => ` ${f.replace('__playwright_', '').replace(/_+$/, '')}=${attributes[f]}`).join('') + (v.length > 1 ? '>' : '') + inside.map(write).join('');
        }
        own.push(text);
        return text;
      };
      const text = write(html);
      before.push(own);
      if (callId === call && at === phase)
        out.push(text);
    }
    return out.join('\n');
  }

  const commands = {
    trace: async (r, a) => {
      const tracing = recorder(r, a), what = a.next();
      if (what === 'start' || what === 'chunk') {
        const o = a.options(), kinds = (o.has('snapshots') ? o.get('snapshots') : 'dom').split(',');
        const title = o.has('title') ? { title: o.get('title') } : {};
        if (what === 'chunk')
          return tracing.startChunk(title);
        const snapshots = kinds[0] === 'none' ? false : Object.fromEntries(kinds.map(k => [k, true]));
        return tracing.start({ ...title, snapshots, screenshots: !o.has('film'), sources: o.has('sources') });
      }
      const name = a.rest(), to = name ? { path: await harFile(r, name) } : {};
      return what === 'stop' ? tracing.stop(to) : tracing.stopChunk(to);
    },
    group: (r, a) => r.context.tracing.group(a.rest()),
    'group-end': r => r.context.tracing.groupEnd(),
    traced: async (r, a) => {
      const name = a.next(), kind = a.next();
      fits(await traced(r, name, kind), JSON.parse(a.rest()), kind);
    },
    snapshot: async (r, a) => {
      const found = await snapshotsOf(r, a.next(), a.next(), a.next()), want = a.rest();
      if (!found.includes(want))
        throw new Error(`${JSON.stringify(want)} is not in ${JSON.stringify(found)}`);
    },
  };
  return { commands };
};
