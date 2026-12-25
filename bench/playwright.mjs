// Runs one measure of bench/main.go on Playwright. usage: node playwright.mjs MEASURE
import fs from 'node:fs';
import { chromium } from 'playwright';

const name = process.argv[2];
const prefix = process.env.BENCH_PREFIX;
const browser = await chromium.launch({ args: ['--site-per-process', ...(process.env.SWITCHES || '').split(' ').filter(Boolean)] });
const report = start => console.log(`${name} ${(performance.now() - start).toFixed(1)} ms`);
const source = file => fs.readFileSync(new URL(file, import.meta.url), 'utf8');
const outcome = async page => {
  const frame = name === 'iframe' ? page.frames()[1] : page;
  console.log(`${name} state ${await frame.evaluate(`(${source('outcome.js')})()`)}`);
};
const open = async () => (await browser.newContext()).newPage();

async function repeat(times, action) {
  const page = await open();
  await page.goto(prefix + '/form');
  await action(page, 0);
  await page.evaluate(`(${source('count.js')})()`);
  const start = performance.now();
  for (let i = 0; i < times; i++)
    await action(page, i);
  report(start);
  await outcome(page);
}

const scenarios = JSON.parse(source('scenarios.json'));

async function run(page, steps) {
  for (const s of steps) {
    const locator = s.selector && (s.frame ? page.frameLocator(s.frame) : page).locator(s.selector);
    switch (s.do) {
      case 'goto': await page.goto(s.url.replace('{PREFIX}', prefix)); break;
      case 'click': await locator.click(); break;
      case 'fill': await locator.fill(s.value); break;
      case 'expect': await locator.waitFor(); break;
    }
  }
}

async function scenario(steps) {
  const page = await open();
  const start = performance.now();
  await run(page, steps);
  report(start);
  await outcome(page);
}

// See runTests in main.go.
async function tests(workers) {
  const count = 96;
  let next = 0;
  const start = performance.now();
  await Promise.all(Array.from({ length: workers }, async () => {
    while (next < count) {
      const i = next++;
      const page = await open();
      await run(page, scenarios.form);
      if (i === 0 || i === count - 1)
        await outcome(page);
      await page.context().close();
    }
  }));
  console.log(`${name} ${(count / (performance.now() - start) * 60000).toFixed(0)} per_minute`);
}

if (name === 'clicks') {
  await repeat(1000, page => page.locator('#agree').click());
} else if (name === 'fills') {
  await repeat(200, (page, i) => page.locator('#name').fill(String(i)));
} else if (name.startsWith('pages-')) {
  const start = performance.now();
  let page;
  for (let i = 0; i < +name.slice(6); i++) {
    page = await open();
    await page.goto(prefix + '/react');
  }
  report(start);
  await new Promise(done => setTimeout(done, 1000)); // so that the meter sees them
  await outcome(page);
} else if (name.startsWith('tests-')) {
  await tests(+name.slice(6));
} else {
  await scenario(scenarios[name]);
}
await browser.close();
