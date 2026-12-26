// Writes lockup-animated.svg and its dark version: the "s" curls out of an "i", then the "i" turns a
// somersault. Run it with Node.js after a change to the logo: node assets/logo/animate.mjs
import { readFileSync, writeFileSync } from 'node:fs';
import { become, leap } from '../../site/static/acrobat.js';

const here = new URL('.', import.meta.url), FPS = 24, LENGTH = 2.9, frames = Math.round(LENGTH * FPS);
const number = v => String(Math.round(v * 10) / 10);
const path = s => 'M' + s.points.filter((_, i) => i % 3 === 0).map(q => q.map(number).join(' ')).join('L');
const times = Array.from({ length: frames + 1 }, (_, i) => i / FPS);
const s = times.map(t => become(16.75, 21, 1, Math.min(1, t / 1)));
const slot = { x: 173, y: 47.5, scale: 1 };
const i = times.map(t => leap(slot, slot, Math.min(1, Math.max(0, (t - 1.1) / 1.6)), { height: 46, flips: 2 }));
const run = (name, values) => `<animate attributeName="${name}" dur="${LENGTH}s" fill="freeze" values="${values.join(';')}"/>`;
const body = shapes => `<path d="${path(shapes.at(-1))}">${run('d', shapes.map(path))}</path>`;
const head = (shapes, fill) => `<circle r="7" fill="${fill}" stroke="none" cx="${number(shapes.at(-1).dot[0])}" cy="${number(shapes.at(-1).dot[1])}">${run('cx', shapes.map(q => number(q.dot[0])))}${run('cy', shapes.map(q => number(q.dot[1])))}</circle>`;

for (const kind of ['', '-dark']) {
  const lockup = readFileSync(new URL(`lockup${kind}.svg`, here), 'utf8');
  const ink = lockup.match(/stroke="(#\w+)"/)[1], rose = lockup.match(/<circle cy="42" r="7" fill="(#\w+)"/)[1];
  const still = [/ {4}<path d="M35 0H9.*\n/, / {4}<path d="M0 0V42".*\n {4}<circle.*\n/, / {2}<circle cy="42".*\n/].map(r => lockup.match(r)[0]);
  const rest = still.reduce((text, part) => text.replace(part, ''), lockup);
  const group = `  <g fill="none" stroke="${ink}" stroke-width="11" stroke-linecap="round" stroke-linejoin="round"`;
  writeFileSync(new URL(`lockup-animated${kind}.svg`, here), rest
    .replace('viewBox="-15 -37 629 114"', 'viewBox="-15 -72 629 149"')
    .replace(/>\n/, `>\n  <style>.still{display:none}@media (prefers-reduced-motion:reduce){.still{display:inline}.moves{display:none}}</style>\n`)
    .replace('</svg>', `${group} class="still">\n${still.join('')}  </g>\n${group} class="moves">\n    ${body(s)}${head(s, rose)}\n    ${body(i)}${head(i, ink)}\n  </g>\n</svg>`));
}
