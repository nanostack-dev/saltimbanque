// What a context keeps for an origin, with the storage script of Playwright.
script => {
  // Older versions of Playwright wrote the objects of a database in another way. A number
  // stands for an object that came before; it has the place of the object now.
  function upgraded(encoded) {
    const places = new Map();
    const upgrade = value => {
      if (typeof value !== 'object' || value === null || Array.isArray(value))
        return value;
      if ('ref' in value)
        return { ref: places.get(value.ref) || 0 };
      const kind = ['a', 'o', 'm', 's'].find(k => k in value);
      if (!kind)
        return value;
      places.set(value.id, places.size + 1);
      const result = [kind];
      for (const item of value[kind]) {
        if (kind === 'a' || kind === 's')
          result.push(upgrade(item));
        else
          result.push(kind === 'o' ? item.k : property(item.k), property(item.v));
      }
      return result;
    };
    // JSON has no undefined.
    const property = value => value === undefined ? { v: 'undefined' } : upgrade(value);
    return upgrade(encoded);
  }

  // Databases that the state brings and that a page holds open cannot be replaced.
  async function removeDatabases(kept) {
    await Promise.all(kept.map(({ name }) => new Promise((done, failed) => {
      const request = indexedDB.deleteDatabase(name);
      request.onsuccess = done;
      request.onerror = () => failed(request.error);
      request.onblocked = () => failed(new Error(`a page holds the database ${JSON.stringify(name)} open: close it, or go to about:blank first`));
    })));
  }

  return {
    // Null for a frame in the page.
    async collect({ indexedDB, opfs }) {
      if (self !== top)
        return null;
      // A page without TLS has no files.
      return await script.collect({ indexedDB, opfs: opfs && !!(navigator.storage && navigator.storage.getDirectory) });
    },

    async restore(state, clear) {
      const databases = state.indexedDB || [];
      for (const store of databases.flatMap(db => db.stores)) {
        for (const record of store.records) {
          for (const field of ['keyEncoded', 'valueEncoded']) {
            if (field in record)
              record[field] = upgraded(record[field]);
          }
        }
      }
      if (clear) {
        await removeDatabases(databases);
        if (self.caches)
          await Promise.all((await caches.keys()).map(name => caches.delete(name)));
        if (navigator.storage && navigator.storage.getDirectory)
          state.opfs = state.opfs || []; // which removes the files that are there
      }
      await script.restore(state, clear);
    },
  };
}
