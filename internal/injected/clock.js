// The clock of a page, with that of Playwright. It runs in the page's own world, first
// before its scripts, and then for each call of the program.
({ controller, builtins }, key) => {
  let calls = 0; // of the program that this document has seen
  Object.defineProperty(globalThis, key, { configurable: true, value: {
    // The real ones, for wait.js.
    frame: builtins.requestAnimationFrame,
    after: (ms, fn) => builtins.setTimeout(fn, ms),

    // A document that is new gets the time that the others have. A script between two of these
    // can ask for the time, and the clock then has the first state already.
    start(call, { at, origin, now, ticks, fixed, paused }) {
      calls = call;
      controller._log = [
        ['install', origin],
        ['fastForward', ticks - controller._now.ticks],
        paused ? ['pauseAt', now] : ['resume'],
        [fixed ? 'setFixedTime' : 'setSystemTime', now],
      ].map(([type, param]) => ({ type, time: at, param }));
    },

    async run(call, method, value) {
      if (calls >= call)
        return; // the document is newer than the call
      calls = call;
      if (method !== 'pauseAt')
        return void await controller[method](value);
      try {
        await controller.pauseAt(value);
      } catch (e) {
        // Real time went on while the call was on its way.
        if (!/to the past/.test(e && e.message))
          throw e;
      } finally {
        controller.setSystemTime(value); // also when the time was fixed
      }
    },
  } });
}
