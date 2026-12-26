// As in ../../commands_har_test.go.
import fs from 'node:fs';
import path from 'node:path';
import zlib from 'node:zlib';

export default ({ matcher, pathOf, temporary, unquote }) => {
  const wanted = (r, word) => word.startsWith('regex:') ? matcher(word.slice('regex:'.length)) : word.startsWith('/') ? r.server.prefix + word : word;

  async function harFile(r, name) {
    if (!r.shared.dir) {
      const dir = fs.mkdtempSync(path.join(temporary, 'har-'));
      for (const asset of ['har-fulfill.har', 'har-redirect.har', 'har-sha1.har', 'har-sha1-main-response.txt'])
        fs.writeFileSync(path.join(dir, asset), Buffer.from(await (await fetch(`${r.server.cross}/${asset}`)).arrayBuffer()));
      r.shared.dir = dir;
    }
    return path.join(r.shared.dir, name);
  }

  // names returns those of the files in an archive.
  function names(raw) {
    let at = raw.lastIndexOf(Buffer.from('PK\x05\x06'));
    const list = Array(raw.readUInt16LE(at + 10));
    at = raw.readUInt32LE(at + 16);
    for (let i = 0; i < list.length; i++) {
      list[i] = raw.toString('utf8', at + 46, at + 46 + raw.readUInt16LE(at + 28));
      at += 46 + raw.readUInt16LE(at + 28) + raw.readUInt16LE(at + 30) + raw.readUInt16LE(at + 32);
    }
    return list;
  }

  // unzip returns one file of an archive.
  function unzip(raw, name) {
    let at = raw.lastIndexOf(Buffer.from('PK\x05\x06'));
    const count = raw.readUInt16LE(at + 10);
    at = raw.readUInt32LE(at + 16);
    for (let i = 0; i < count; i++) {
      const [method, size, , length, extra, comment] = [raw.readUInt16LE(at + 10), raw.readUInt32LE(at + 20), 0, raw.readUInt16LE(at + 28), raw.readUInt16LE(at + 30), raw.readUInt16LE(at + 32)];
      if (raw.toString('utf8', at + 46, at + 46 + length) === name) {
        const local = raw.readUInt32LE(at + 42);
        const start = local + 30 + raw.readUInt16LE(local + 26) + raw.readUInt16LE(local + 28);
        const data = raw.subarray(start, start + size);
        return method ? zlib.inflateRawSync(data) : data;
      }
      at += 46 + length + extra + comment;
    }
    throw new Error(`the archive has no ${name}`);
  }

  // readMember reads a file of a recording: from the archive, or beside it.
  async function readMember(r, name, member) {
    const file = await harFile(r, name);
    return name.endsWith('.zip') ? unzip(fs.readFileSync(file), member) : fs.readFileSync(path.join(path.dirname(file), member));
  }

  async function readHAR(r, name) {
    const raw = fs.readFileSync(await harFile(r, name));
    return JSON.parse(name.endsWith('.zip') ? unzip(raw, 'har.har') : raw).log;
  }

  function fits(got, want, at) {
    const wrong = () => new Error(`${at}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
    if (typeof want === 'string' && want.startsWith('regex:')) {
      if (!new RegExp(want.slice('regex:'.length), 'i').test(got ?? ''))
        throw wrong();
    } else if (typeof want === 'string' && want.startsWith('above:')) {
      if (!(got > +want.slice('above:'.length)))
        throw wrong();
    } else if (Array.isArray(want)) {
      if (got?.length !== want.length)
        throw wrong();
      want.forEach((w, i) => fits(got[i], w, `${at}.${i}`));
    } else if (want?.some) {
      for (const w of want.some) {
        if (!got.some(g => { try { fits(g, w, at); return true; } catch { return false; } }))
          throw new Error(`${at}: ${JSON.stringify(w)} is not in ${JSON.stringify(got)}`);
      }
    } else if (want && typeof want === 'object') {
      if (!got || typeof got !== 'object')
        throw wrong();
      for (const name of Object.keys(want))
        fits(got[name], want[name], `${at}.${name}`);
    } else if ((got ?? null) !== want) {
      throw wrong();
    }
  }

  const recorder = (r, a) => a.next() === 'page' ? r.context.tracing : (r.shared.client ?? r.page.request).tracing;

  const commands = {
    replay: async (r, a) => {
      const who = r[a.next()], file = await harFile(r, a.next()), o = a.options();
      r.shared.installed.push(await who.routeFromHAR(file, {
        ...(o.has('url') ? { url: wanted(r, o.get('url')) } : {}), ...(o.has('fallback') ? { notFound: 'fallback' } : {}),
      }));
    },
    file: async (r, a) => fs.writeFileSync(await harFile(r, a.next()), a.rest()),
    fresh: async (r, a) => {
      await r.context.close();
      await r.openContext(a.options());
    },
    record: async (r, a) => {
      const tracing = recorder(r, a), file = await harFile(r, a.next()), o = a.options();
      await tracing.startHar(file, {
        ...(o.has('url') ? { urlFilter: wanted(r, o.get('url')) } : {}), ...(o.has('bodies') ? { content: o.get('bodies') } : {}),
        ...(o.has('minimal') ? { mode: 'minimal' } : {}),
      });
    },
    recorded: (r, a) => recorder(r, a).stopHar(),
    har: async (r, a) => fits(await readHAR(r, a.next()), JSON.parse(a.rest()), 'log'),
    entry: async (r, a) => {
      const log = await readHAR(r, a.next()), at = unquote(a.next());
      const found = log.entries.find(e => pathOf(r, e.request.url) === at);
      if (!found)
        throw new Error(`${at} is not in the file`);
      fits(found, JSON.parse(a.rest()), at);
    },
    messages: async (r, a) => {
      const name = a.next(), at = unquote(a.next()), want = JSON.parse(a.rest());
      const found = (await readHAR(r, name)).entries.find(e => pathOf(r, e.request.url) === at), file = found.response.content._file;
      if (file && !/^[0-9a-f]+\.jsonl$/.test(file))
        throw new Error(`the messages are in ${file}`);
      const lines = file && (await readMember(r, name, file)).toString().trim().split('\n').map(l => JSON.parse(l));
      fits(lines ?? found._webSocketMessages ?? null, want, at);
    },
  };

  return { commands, shared: { harFile, unzip, names, fits, recorder } };
};
