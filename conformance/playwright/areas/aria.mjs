// As in ../../commands_aria_test.go.
const takeBlock = a => {
  if (a.block === null)
    throw new Error('a block is missing');
  const { block } = a;
  a.block = null;
  return block;
};

// outdent removes the space that all lines of a block have.
const outdent = block => {
  const lines = block.trimEnd().split('\n');
  const indent = lines[0].match(/^ */)[0];
  return lines.map(line => line.startsWith(indent) ? line.slice(indent.length) : line).join('\n');
};

// expect(page).toMatchAriaSnapshot works in the test runner only. This is what it does, see
// packages/playwright/src/matchers/toMatchAriaSnapshot.ts.
const match = async (target, expectedValue, isNot, timeout) => {
  const { matches, timedOut, errorMessage } = await target._expect('to.match.aria', { expectedValue, isNot, timeout });
  if (errorMessage || matches === isNot)
    throw new Error(`expect(locator).toMatchAriaSnapshot(expected) failed: ${errorMessage}${timedOut ? `, Timeout: ${timeout}ms` : ''}`);
};

export default ({ equal, locate }) => ({
  commands: {
    aria: async (r, a) => {
      const target = a.next(), o = a.options(), want = outdent(takeBlock(a));
      const at = target === 'page' ? r.page : locate(r.at, target);
      const options = {
        mode: o.has('ai') ? 'ai' : 'default', boxes: o.has('boxes'),
        ...(o.has('depth') ? { depth: Number(o.get('depth')) } : {}),
      };
      if (want.startsWith('['))
        return equal(await at.ariaSnapshotJSON(options), JSON.parse(want));
      equal(await at.ariaSnapshot(options), want);
      if (o.has('match'))
        await match(at, want, false, 5000);
    },

    'match-aria': async (r, a) => {
      const target = a.next(), o = a.options();
      const { timeout } = { timeout: 5000, ...o.timeout };
      await match(target === 'page' ? r.page.mainFrame() : locate(r.at, target), outdent(takeBlock(a)), o.has('not'), timeout);
    },
  },
});
