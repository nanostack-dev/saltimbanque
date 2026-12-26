// As in ../../commands_pages_test.go.
import fs from 'node:fs';

import harArea from './har.mjs';

export default tools => {
  const { harFile } = harArea(tools).shared;
  const { duration, equal } = tools;
  const inches = points => +(points / 72).toFixed(2);
  return {
    launches: {
      slowmo: v => ({ slowMo: duration(v) }),
    },
    commands: {
      front: r => r.page.bringToFront(),
      'ask-close': r => r.page.close({ runBeforeUnload: true }),
      pdf: async (r, a) => {
        const path = await harFile(r, a.next());
        await r.page.pdf({ path, ...(a.empty ? {} : JSON.parse(a.rest())) });
      },
      printed: async (r, a) => {
        const file = fs.readFileSync(await harFile(r, a.next()), 'latin1');
        const [, width, height] = file.match(/\/MediaBox \[0 0 ([0-9.]+) ([0-9.]+)\]/);
        equal({ pages: file.match(/\/Type \/Page\b/g).length, width: inches(width), height: inches(height) }, JSON.parse(a.rest()));
      },
      larger: async (r, a) => {
        const [first, second] = [await harFile(r, a.next()), await harFile(r, a.next())].map(path => fs.statSync(path).size);
        if (first <= second)
          throw new Error(`${first} bytes, and the other file has ${second}`);
      },
    },
    prefixes: {
      slow: async (r, a) => {
        const least = duration(a.next()), begin = Date.now();
        await r.do(a);
        if (Date.now() - begin < least)
          throw new Error(`it took ${Date.now() - begin}ms`);
      },
    },
  };
};
