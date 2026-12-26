import { clamp, lerp, part, inOut, out, stand, wait, leap, press, draw, fit, ready as drawn, OFF, ON, INK, ROSE, PAPER } from './acrobat.js';

const $ = id => document.getElementById(id);
const loaded = Promise.all([document.fonts.ready, drawn]);
const calm = matchMedia('(prefers-reduced-motion: reduce)');

document.querySelector('[data-copy]').addEventListener('click', async e => {
  const button = e.currentTarget;
  try {
    await navigator.clipboard.writeText(button.previousElementSibling.textContent);
    button.textContent = 'Copied';
  } catch { button.textContent = 'Select the line to copy it'; }
  setTimeout(() => { button.textContent = 'Copy'; }, 1600);
});

// --- The test that runs on the first screen -------------------------------------------------------
//
// The time of the test is one number, and show(time) draws everything for it.

const hero = $('hero'), flight = $('flight'), site = $('site'), submit = $('submit'), play = $('play');
const letterI = $('letter-i');
const steps = [...$('script').children];
const values = { email: 'ada@example.com', password: '•••••••••••' };

const acts = [];
let end = 0;
const act = (name, seconds) => { acts.push({ name, from: end, to: end += seconds }); };
act('sign', 1.1); act('toEmail', 1.35); act('typeEmail', .75); act('toPassword', 1.05); act('typePassword', .6);
act('toSubmit', 1.35); act('sent', .25); act('toWelcome', 1.25); act('bow', 1.3); act('home', 1.5);
const at = Object.fromEntries(acts.map(a => [a.name, a]));
const during = (name, t) => part(t, at[name].from, at[name].to);

let time = 0, running = false, last = 0, seen = false;
let drag = { x: 0, y: 0 }, trail = [];

// top is a place to stand on: a part of the upper edge of an element.
function top(element, along, scale) {
  const r = element.getBoundingClientRect(), h = hero.getBoundingClientRect();
  return { x: r.left - h.left + r.width * along, y: r.top - h.top, scale };
}
function letter(element) {
  const r = element.getBoundingClientRect(), h = hero.getBoundingClientRect(), scale = element.getScreenCTM().a;
  return { x: r.left - h.left + r.width / 2, y: r.bottom - h.top, middle: r.top - h.top + r.height / 2, scale };
}

function show(t) {
  const running = i => t >= [0, at.toEmail.from, at.toPassword.from, at.toSubmit.from, at.toWelcome.from][i];
  const over = i => t >= [at.sign.to, at.typeEmail.to, at.typePassword.to, at.sent.to, at.toWelcome.to][i];
  steps.forEach((li, i) => {
    li.classList.toggle('now', running(i) && !over(i));
    li.classList.toggle('done', over(i));
  });
  for (const [name, typing] of [['email', 'typeEmail'], ['password', 'typePassword']]) {
    const text = values[name], u = during(typing, t);
    $(name).firstChild.textContent = text.slice(0, Math.round(u * text.length));
    $(name).classList.toggle('typing', t > at[typing].from - .2 && u < 1);
  }
  site.classList.toggle('in', t >= at.sent.to);

  // While the acrobat is in the air, a message pushes the button down.
  const push = inOut(part(during('toSubmit', t), .42, .62));
  const down = 7 * press(during('toSubmit', t)) + 4 * Number(t >= at.sent.from && t < at.sent.to);
  $('caps').style.opacity = push;
  submit.style.transform = `translate(${drag.x}px, ${34 * push + drag.y + down}px)`;
  $('email').style.transform = `translateY(${3 * press(during('toEmail', t))}px)`;
  $('password').style.transform = `translateY(${3 * press(during('toPassword', t))}px)`;

  const { ctx, w } = fit(flight), small = w < 760;
  const still = calm.matches;
  // The dot of the "i" is his head. It drops in, then he goes to work.
  letterI.classList.add('away');
  const slot = letter(letterI);
  if (t < at.toEmail.from || t >= at.home.to) {
    const u = still || t >= at.home.to ? 1 : during('sign', t), fall = part(u, 0, .5), hop = Math.sin(Math.PI * part(u, .5, .8));
    const lift = (1 - fall * fall) * (slot.y + 60) + hop * 16 * slot.scale, spin = -(1 - part(u, 0, .8)) * Math.PI * 2;
    draw(ctx, stand(slot.x, slot.y, slot.scale), { lift, spin });
    trail = [];
    return;
  }

  const size = small ? .85 : 1.1;
  const email = top($('email'), .84, size), password = top($('password'), .84, size), button = top(submit, .5, size), welcome = top($('greeting'), .5, size);
  const jump = small ? 60 : 90;
  let body;
  const go = (name, from, to, height, flips) => {
    const u = during(name, t);
    if (still) return u < .5 ? stand(from.x, from.y, from.scale) : stand(to.x, to.y, to.scale);
    return leap(from, to, u, { height, flips });
  };
  if (t < at.toEmail.to) body = go('toEmail', slot, email, jump, 2);
  else if (t < at.toPassword.from) body = stand(email.x, email.y, size);
  else if (t < at.toPassword.to) body = go('toPassword', email, password, jump);
  else if (t < at.toSubmit.from) body = stand(password.x, password.y, size);
  else if (t < at.toSubmit.to) body = go('toSubmit', password, button, jump);
  else if (t < at.toWelcome.from) body = stand(button.x, button.y, size);
  else if (t < at.toWelcome.to) body = go('toWelcome', button, welcome, jump);
  else if (t < at.home.from) {
    // Pleased with himself: a somersault on the spot.
    body = still ? stand(welcome.x, welcome.y, size) : leap(welcome, welcome, clamp(during('bow', t) * 1.2), { height: 44 });
  } else body = go('home', welcome, slot, jump, 2);

  // What was seen of the flight stays for a moment, as in the pictures of Marey.
  const flying = ['toEmail', 'toPassword', 'toSubmit', 'toWelcome', 'bow', 'home'].some(n => during(n, t) > OFF && during(n, t) < ON);
  const before = trail[trail.length - 1];
  if (flying && !still && (!before || t - before.t > .055)) trail.push({ t, body });
  trail = trail.filter(g => g.t <= t && t - g.t < .85);
  for (const g of trail) draw(ctx, g.body, { alpha: .26 * (1 - (t - g.t) / .85) ** 1.3 });
  draw(ctx, body);
}

function tick(now) {
  if (!running) return;
  time += Math.min(.05, (now - last) / 1000);
  last = now;
  if (time >= end) { time = end; running = false; play.textContent = 'Run it again'; }
  show(time);
  if (running) requestAnimationFrame(tick);
}
function run() {
  if (time >= end) { time = at.sign.to; trail = []; drag = { x: 0, y: 0 }; }
  running = true; last = performance.now();
  play.textContent = 'Pause';
  requestAnimationFrame(tick);
}
play.addEventListener('click', () => {
  if (!running) return run();
  running = false; play.textContent = 'Go on';
});
submit.addEventListener('pointerdown', e => {
  submit.setPointerCapture(e.pointerId);
  const from = { x: e.clientX - drag.x, y: e.clientY - drag.y }, home = submit.getBoundingClientRect(), box = site.getBoundingClientRect();
  const start = { ...drag };
  const move = m => {
    const x = m.clientX - from.x, y = m.clientY - from.y;
    drag = {
      x: clamp(x, start.x + box.left + 8 - home.left, start.x + box.right - 8 - home.right),
      y: clamp(y, start.y + box.top + 60 - home.top, start.y + box.bottom - 8 - home.bottom),
    };
    if (!running) show(time);
  };
  submit.addEventListener('pointermove', move);
  submit.addEventListener('lostpointercapture', () => submit.removeEventListener('pointermove', move), { once: true });
});

if (calm.matches) { time = end; play.textContent = 'Run it'; show(end); loaded.then(() => show(time)); } else {
  show(0);
  loaded.then(() => new IntersectionObserver(([e], me) => {
    if (e.isIntersecting && !seen) { seen = true; me.disconnect(); run(); }
  }, { threshold: .35 }).observe(site));
}

// --- The four things that go wrong ----------------------------------------------------------------
//
// Each scene is a function of how far the reader is in its chapter.

const story = $('story'), stage = story.querySelector('canvas'), chapters = [...story.querySelectorAll('article')];
const W = 640, H = 560, FLOOR = 440;

function box(ctx, x, y, w, h, { fill, line, text, color = '#fff', r = 10, align = 'center', size = 20 } = {}) {
  ctx.beginPath(); ctx.roundRect(x, y, w, h, r);
  if (fill) { ctx.fillStyle = fill; ctx.fill(); }
  if (line) { ctx.strokeStyle = line; ctx.lineWidth = 2.5; ctx.stroke(); }
  if (text) label(ctx, text, align === 'center' ? x + w / 2 : x + 16, y + h / 2 + 1, { color, align, size });
}
function label(ctx, text, x, y, { color = INK, align = 'left', size = 18, weight = 600 } = {}) {
  ctx.font = `${weight} ${size}px Bricolage, system-ui, sans-serif`;
  ctx.fillStyle = color; ctx.textAlign = align; ctx.textBaseline = 'middle';
  ctx.fillText(text, x, y);
}
const own = { body: INK };
const SCALE = 1.5, bench = { x: 96, y: FLOOR, scale: SCALE };

function flown(ctx, from, to, u, options) {
  if (!calm.matches && u > OFF) for (let g = OFF; g < Math.min(u, ON); g += .07) {
    draw(ctx, leap(from, to(g), g, options), { ...own, alpha: .24 * clamp(1 - (u - g) * 1.5) });
  }
  draw(ctx, calm.matches ? (u < .5 ? stand(from.x, from.y, SCALE) : stand(to(1).x, to(1).y, SCALE)) : leap(from, to(u), u, options), own);
}
const start = ctx => box(ctx, 36, FLOOR, 120, 12, { fill: INK, r: 6 });
const ready = (ctx, t) => draw(ctx, wait(bench.x, bench.y, SCALE, 1, calm.matches ? 0 : .32 + .1 * Math.sin(t * 22)), own);

const scenes = [
  // The button slides in, and has its color once it rests.
  (ctx, t) => {
    const come = out(part(t, .02, .42)), rest = part(t, .4, .46), u = part(t, .46, .92);
    const x = lerp(620, 390, come) + (calm.matches ? 0 : Math.sin(t * 60) * 26 * (1 - come)), sink = 9 * press(u);
    start(ctx);
    box(ctx, x, 330 + sink, 170, 58, { fill: rest === 1 ? (u > ON ? ROSE : INK) : '#a9adb8', text: 'Pay' });
    if (u > 0) flown(ctx, bench, () => ({ x: x + 85, y: 330 + sink, scale: SCALE }), u, { height: 110 }); else ready(ctx, t);
  },
  // The row pushes the button down during the flight.
  (ctx, t) => {
    const u = part(t, .06, .8), push = v => inOut(part(v, .42, .64)), sink = 9 * press(u), y = v => 220 + 130 * push(v);
    start(ctx);
    if (push(u) > 0) {
      ctx.save(); ctx.globalAlpha = push(u);
      box(ctx, 340, 200, 264, 58, { line: INK, text: 'Delivery on Friday', color: INK, align: 'left' });
      ctx.restore();
    }
    ctx.save(); ctx.setLineDash([6, 7]); ctx.globalAlpha = push(u) * .5 * (1 - part(u, .8, 1));
    box(ctx, 340, 220, 170, 58, { line: ROSE }); ctx.restore();
    box(ctx, 340, y(u) + sink, 170, 58, { fill: u > ON ? ROSE : INK, text: 'Pay' });
    flown(ctx, bench, v => ({ x: 425, y: y(v) + (v === u ? sink : 0), scale: SCALE }), u, { height: 120 });
  },
  // The banner leaves, then the way is free.
  (ctx, t) => {
    const gone = inOut(part(t, .3, .46)), u = part(t, .46, .92), sink = 9 * press(u);
    start(ctx);
    box(ctx, 390, 350 + sink, 170, 58, { fill: u > ON ? ROSE : INK, text: 'Pay' });
    if (u > 0) flown(ctx, bench, () => ({ x: 475, y: 350 + sink, scale: SCALE }), u, { height: 110 }); else ready(ctx, t);
    ctx.save(); ctx.translate(0, gone * 330);
    box(ctx, 250, 296, 360, 170, { fill: '#fff', line: INK, r: 14 });
    label(ctx, 'We use cookies', 274, 336, { size: 22 });
    box(ctx, 274, 384, 130, 50, { fill: INK, text: 'Accept', size: 18 });
    ctx.restore();
  },
  // The focus goes to the search box and comes back. No letter is typed meanwhile.
  (ctx, t) => {
    const lost = part(t, .28, .32) * (1 - part(t, .56, .6)), typed = Math.round(4 * part(t, .08, .26)) + Math.round(6 * part(t, .64, .86));
    const field = (y, name, text, focus) => {
      label(ctx, name, 250, y - 20);
      box(ctx, 250, y, 350, 60, { fill: '#fff', line: focus > .5 ? ROSE : INK, text, color: INK, align: 'left', size: 24 });
      if (focus > .5) { ctx.fillStyle = ROSE; ctx.font = '600 24px Bricolage, system-ui'; ctx.fillRect(268 + ctx.measureText(text).width, y + 16, 2.5, 28); }
    };
    field(150, 'Search', '', lost); field(340, 'Password', '•'.repeat(typed), 1 - lost);
    const on = { x: 545, y: 340 };
    draw(ctx, calm.matches ? stand(on.x, on.y, 1.2) : lost > 0 ? wait(on.x, on.y, 1.2, -1, .55 * lost) : wait(on.x, on.y, 1.2, -1, typed && typed < 10 ? .13 * (typed % 2) : 0), own);
  },
];

let shown = -1;
function progress() {
  const h = innerHeight, narrow = innerWidth <= 760;
  for (let i = chapters.length - 1; i >= 0; i--) {
    const r = chapters[i].getBoundingClientRect(), line = narrow ? h * .8 : h * .42;
    if (r.top < line || i === 0) return i + clamp((line - r.top) / r.height, 0, .9999);
  }
}
let queued = false;
function tell(now) {
  queued = false;
  const r = story.getBoundingClientRect();
  if (r.bottom < 0 || r.top > innerHeight) { shown = -1; return; }
  const goal = progress();
  // The picture follows the reader, and is never more than one chapter behind.
  shown = shown < 0 || calm.matches || Math.abs(goal - shown) > 1 ? goal : shown + (goal - shown) * .16;
  if (Math.abs(goal - shown) < .0005) shown = goal;
  const { ctx, w, h } = fit(stage), k = Math.min(w / W, h / H), i = Math.min(3, Math.floor(shown)), within = shown - i;
  ctx.translate((w - W * k) / 2, (h - H * k) / 2); ctx.scale(k, k);
  // A chapter plays in its first half, then the end stays while you read.
  scenes[i](ctx, calm.matches ? 1 : part(within, .03, .56));
  // Between two scenes, the ground covers the old one.
  const cover = calm.matches ? 0 : Math.max(i > 0 ? 1 - part(within, 0, .03) : 0, i < 3 ? part(within, .97, 1) : 0);
  if (cover) { ctx.globalAlpha = cover; ctx.fillStyle = '#eff0f3'; ctx.fillRect(-w, -h, 3 * w / k, 3 * h / k); }
  if (shown !== goal) ask();
}
const ask = () => { if (!queued) { queued = true; requestAnimationFrame(tell); } };
addEventListener('scroll', ask, { passive: true });
loaded.then(ask);

// --- The race -------------------------------------------------------------------------------------

const race = $('race'), track = race.querySelector('canvas');
const lanes = [{ name: 'saltimbanque', seconds: 16.7, body: PAPER, head: 'dark', color: ROSE }, { name: 'Playwright', seconds: 42.8, body: '#7b818e', head: '#7b818e', color: '#7b818e' }];
const SPEED = 6, FLIPS = 9;
let raced = 0, racing = false, from = 0;

function lap(clock) {
  const { ctx, w, h } = fit(track), small = w < 700, scale = small ? .8 : 1.15, x0 = 26, x1 = w - (small ? 40 : 60);
  lanes.forEach((lane, i) => {
    const y = h * (i ? .96 : .46) - 6, done = clamp(clock / lane.seconds), hop = done * FLIPS, n = Math.min(FLIPS - 1, Math.floor(hop));
    const spot = j => ({ x: lerp(x0, x1, j / FLIPS), y, scale });
    ctx.fillStyle = '#353944'; ctx.fillRect(0, y, w, 3);
    ctx.fillStyle = lane.color; ctx.fillRect(0, y, lerp(x0, x1, done), 3);
    label(ctx, lane.name, 0, y - h * .4, { color: i ? '#b9bdc7' : '#fff', size: small ? 17 : 20 });
    label(ctx, `${Math.min(clock, lane.seconds).toFixed(1)} s`, w, y - h * .4, { color: i ? '#b9bdc7' : '#fff', align: 'right', size: small ? 22 : 30, weight: 700 });
    const jump = u => leap(spot(n), spot(n + 1), u, { height: small ? 24 : 40 });
    if (done === 1) return draw(ctx, calm.matches ? stand(x1, y, scale) : leap({ x: x1, y, scale }, { x: x1, y, scale }, i ? 0 : part(clock - lane.seconds, 1, 8) * 2 % 1, { height: small ? 20 : 34 }), lane);
    if (done === 0) return draw(ctx, stand(x0, y, scale), lane);
    const u = hop - n;
    for (let g = OFF; g < Math.min(u, ON); g += .07) draw(ctx, jump(g), { ...lane, alpha: .3 * (1 - (u - g)) });
    draw(ctx, jump(u), lane);
  });
}
function racer(now) {
  raced = (now - from) / 1000 * SPEED;
  lap(raced);
  racing = raced < lanes[1].seconds + 5;
  if (racing) requestAnimationFrame(racer);
}
function go() {
  if (calm.matches) return lap(99);
  from = performance.now();
  if (!racing) { racing = true; requestAnimationFrame(racer); }
}
$('again').addEventListener('click', go);
loaded.then(() => lap(calm.matches ? 99 : 0));
new IntersectionObserver(([e], me) => { if (e.isIntersecting) { me.disconnect(); go(); } }, { threshold: .7 }).observe(track);

addEventListener('resize', () => { if (!running) show(time); ask(); if (!racing) lap(calm.matches ? 99 : raced); });
calm.addEventListener('change', () => { show(time); ask(); lap(99); });

// For looking at one moment: ?t=5.2 stops the test of the first screen there.
const query = new URLSearchParams(location.search);
if (query.has('t')) loaded.then(() => { seen = true; running = false; for (time = 0; time < +query.get('t'); time += 1 / 60) show(time); show(time); play.textContent = 'Go on'; });
