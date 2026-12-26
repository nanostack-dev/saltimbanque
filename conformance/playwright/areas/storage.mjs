// As in ../../commands_storage_test.go.
import fs from 'node:fs';
import path from 'node:path';

export default ({ equal, temporary, unquote }) => {
  const states = r => r.shared.states ??= {};
  const included = a => {
    const o = a.options();
    return { indexedDB: o.has('db'), opfs: o.has('files'), credentials: o.has('passkeys') };
  };
  return { commands: {
    state: (r, a) => { states(r)[a.next()] = JSON.parse(a.rest()); },
    'save-state': async (r, a) => {
      const name = a.next(), file = path.join(fs.mkdtempSync(path.join(temporary, 'state-')), 'state.json');
      await r.context.storageState({ path: file, ...included(a) });
      states(r)[name] = JSON.parse(fs.readFileSync(file, 'utf8'));
    },
    origins: (r, a) => {
      const { origins } = states(r)[a.next()];
      equal(origins.toSorted((a, b) => a.origin < b.origin ? -1 : 1), JSON.parse(a.rest()));
    },
    'has-state': async (r, a) => {
      const want = states(r)[a.next()];
      equal(await r.context.storageState(included(a)), want);
    },
    'set-state': (r, a) => r.context.setStorageState(states(r)[a.next()]),
    'open-state': (r, a) => {
      const storageState = states(r)[a.next()];
      return r.openContext(a.options(), { storageState });
    },
    storage: async (r, a) => {
      const storage = a.next() === 'local' ? r.page.localStorage : r.page.sessionStorage;
      const what = a.next();
      if (what === 'items')
        equal(Object.fromEntries((await storage.items()).map(i => [i.name, i.value])), JSON.parse(a.next()));
      else if (what === 'clear')
        await storage.clear();
      else if (what === 'set')
        await storage.setItem(unquote(a.next()), unquote(a.next()));
      else if (what === 'remove')
        await storage.removeItem(unquote(a.next()));
      else
        equal(await storage.getItem(unquote(a.next())), JSON.parse(a.next()));
    },
  } };
};
