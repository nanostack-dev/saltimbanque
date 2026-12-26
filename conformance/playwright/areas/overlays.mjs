// As in ../../commands_overlays_test.go.
export default ({ equal, locate, parseLines }) => ({
  prefixes: {
    overlay: async (r, a) => {
      const l = locate(r.at, a.next()), options = {};
      for (let word = a.next(); word !== 'do'; word = a.next()) {
        if (word === 'stays')
          options.noWaitAfter = true;
        else
          options.times = Number(word.slice('times='.length));
      }
      let text = a.rest();
      const list = text.startsWith('{') ? text.slice(1, -1).split(';') : [text];
      r.shared.overlayCalls ??= 0;
      (r.shared.overlays ??= []).push(l);
      await r.page.addLocatorHandler(l, async got => {
        if (got !== l)
          throw new Error('another locator');
        r.shared.overlayCalls++;
        try {
          for (const command of list)
            await r.copy().play(parseLines([command]));
        } catch {} // it is no failure of the action, as in Go
      }, options);
    },
  },
  commands: {
    'overlay-calls': (r, a) => {
      equal(r.shared.overlayCalls, Number(a.next()));
      r.shared.overlayCalls = 0;
    },
    'click-if-visible': async (r, a) => {
      const l = locate(r.at, a.next()), other = locate(r.at, a.next());
      if (await l.isVisible())
        await other.click();
    },
    'no-overlays': async r => {
      for (const l of r.shared.overlays)
        await r.page.removeLocatorHandler(l);
    },
  },
});
