// As in ../../commands_clock_test.go.
const units = { ms: 1, s: 1000, m: 60000, h: 3600000 };

export default () => {
  const instant = word => /^[-\d.]+$/.test(word) ? +word : new Date(word);
  const duration = word => [...word.matchAll(/([\d.]+)(ms|s|m|h)/g)].reduce((sum, [, n, unit]) => sum + n * units[unit], 0);
  return { commands: { clock: (r, a) => {
    const { clock } = r.context;
    switch (a.next()) {
      case 'install': return clock.install(a.empty ? {} : { time: instant(a.next()) });
      case 'fixed': return clock.setFixedTime(instant(a.next()));
      case 'system': return clock.setSystemTime(instant(a.next()));
      case 'pause': return clock.pauseAt(instant(a.next()));
      case 'forward': return clock.fastForward(duration(a.next()));
      case 'run': return clock.runFor(duration(a.next()));
      case 'resume': return clock.resume();
    }
    throw new Error('unknown clock command');
  } } };
};
