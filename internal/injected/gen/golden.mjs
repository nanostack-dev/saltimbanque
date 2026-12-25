// Writes ../testdata/locators.json: what real Playwright makes of a list of
// locators on ../testdata/fixture.html. It needs playwright 1.66.1 with its own
// Chromium. Usage: node golden.mjs <playwright module> <testdata directory>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const [module, dir] = process.argv.slice(2);
const { chromium } = await import(module);
const expressions = readFileSync(join(dir, 'locators.txt'), 'utf8').split('\n').filter(Boolean);
const browser = await chromium.launch();
const page = await browser.newPage();
const html = name => ({ contentType: 'text/html; charset=utf-8', body: readFileSync(join(dir, name)) });
await page.route('**/*', route => route.fulfill(html(route.request().url().endsWith('/frame') ? 'frame.html' : 'fixture.html')));
await page.goto('http://fixture.test/');

const out = [];
for (const expression of expressions) {
  const locator = eval(expression);
  const ids = await locator.evaluateAll(all => all.map(e => e.id || e.localName));
  out.push({ expression, selector: locator._selector, ids });
}
writeFileSync(join(dir, 'locators.json'), JSON.stringify(out, null, 1) + '\n');
console.log(`${out.length} locators, Chromium ${browser.version()}`);
await browser.close();
