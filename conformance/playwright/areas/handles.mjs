// As in ../../commands_handles_test.go.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const functionText = /^(async\s+)?(function\b|\([^()]*\)\s*=>|[\w$]+\s*=>)/;

const assets = path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..', '..', 'internal', 'testserver', 'assets', 'playwright');

export default ({ duration, equal, locate, temporary, unquote }) => {
  const word = (a, name) => a.text.startsWith(name + '=') ? unquote(a.next().slice(name.length + 1)) : undefined;
  const handle = (r, name) => {
    if (!r.shared.kept?.[name])
      throw new Error(`there is no handle ${name}`);
    return r.shared.kept[name];
  };
  const keep = (r, name, value) => { (r.shared.kept ??= {})[name] = value; };
  // Playwright calls only real functions, not those of a text, and takes one argument.
  const withArgs = js => functionText.test(js) ? new Function('args', `return (${js})(...args ?? [])`) : js;
  const withValue = js => functionText.test(js) ? new Function('value', 'args', `return (${js})(value, ...args ?? [])`) : js;
  // On disk under its own name, as the other side has it.
  const file = name => {
    const to = path.join(fs.mkdtempSync(path.join(temporary, 'tag-')), path.basename(name));
    fs.copyFileSync(path.join(assets, name), to);
    return to;
  };
  const tag = a => {
    let what = a.next(), type;
    if (what === 'module')
      [type, what] = [what, a.next()];
    const text = a.rest();
    return { ...type ? { type } : {}, [what]: what === 'path' ? file(text) : text };
  };
  return { commands: {
    handle: async (r, a) => {
      const name = a.next(), on = word(a, 'on'), of = word(a, 'of');
      const place = on ? locate(r.at, on) : of ? handle(r, of) : r.at;
      const js = a.rest();
      keep(r, name, await place.evaluateHandle(on || of ? withValue(js) : withArgs(js)));
    },
    'release-handle': (r, a) => handle(r, a.next()).dispose(),
    'want-with': async (r, a) => {
      const given = a.next().split(',').map(name => handle(r, name)), want = JSON.parse(a.next());
      equal(await r.at.evaluate(withArgs(a.rest()), given), want);
    },
    'want-of': async (r, a) => {
      const h = handle(r, a.next()), want = JSON.parse(a.next());
      equal(await h.evaluate(withValue(a.rest())), want);
    },
    'json-of': async (r, a) => {
      const got = await handle(r, a.next()).jsonValue();
      equal(JSON.parse(JSON.stringify(got ?? null)), JSON.parse(a.next()));
    },
    property: async (r, a) => {
      const name = a.next(), of = handle(r, a.next());
      keep(r, name, await of.getProperty(a.next()));
    },
    properties: async (r, a) => {
      const got = {};
      for (const [name, value] of await handle(r, a.next()).getProperties())
        got[name] = JSON.parse(JSON.stringify(await value.jsonValue() ?? null));
      equal(got, JSON.parse(a.next()));
    },
    dispatch: async (r, a) => {
      const l = locate(r.at, a.next()), type = a.next();
      await l.dispatchEvent(type, a.empty ? {} : JSON.parse(a.next()));
    },
    'dispatch-with': async (r, a) => {
      const l = locate(r.at, a.next()), type = a.next(), field = a.next();
      await l.dispatchEvent(type, { [field]: handle(r, a.next()) });
    },
    'wait-function': async (r, a) => {
      const limit = word(a, 'timeout'), on = word(a, 'on'), names = word(a, 'with');
      const given = [...(names?.split(',') ?? []).map(name => handle(r, name)), ...a.option('args') ?? []];
      const wanted = a.text.startsWith('gives='), gives = a.option('gives');
      const js = a.rest(), options = limit ? { timeout: duration(limit) } : {};
      if (on)
        return await locate(r.at, on).waitForFunction(withValue(js), given, options);
      const found = await r.at.waitForFunction(withArgs(js), given, options);
      if (wanted)
        equal(await found.jsonValue(), gives);
    },
    'script-tag': (r, a) => r.at.addScriptTag(tag(a)),
    'style-tag': (r, a) => r.at.addStyleTag(tag(a)),
    'collect-garbage': r => r.page.requestGC(),
  } };
};
