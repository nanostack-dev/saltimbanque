// Looks at the page until a script of the program finds something. It runs in the page's own
// world. look returns what the script says: a function, which is called with args at each
// look, or a value, for which the script runs again.
(look, args, key) => {
  let over = false;
  // The clock of the program can stand still.
  const { frame, after } = globalThis[key] || {
    frame: requestAnimationFrame.bind(globalThis),
    after: (ms, fn) => { AbortSignal.timeout(ms).onabort = fn; }, // timers need the scripts of the page
  };
  return {
    // The first truthy value, or undefined when no time is left. alive is false once a look
    // makes no sense any more. An iframe out of view draws no frames.
    async run(ms, alive) {
      if (ms)
        after(ms, () => { over = true; });
      over ||= ms === 0;
      let fn;
      for (;;) {
        let value = fn || await look();
        if (typeof value === 'function') {
          fn = value;
          value = await fn(...args);
        }
        if (value || over)
          return value || undefined;
        await new Promise(done => {
          frame(done);
          after(100, done);
        });
        if (over || alive && !alive())
          return undefined;
      }
    },

    stop() { over = true; },
  };
}
