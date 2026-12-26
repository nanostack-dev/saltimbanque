import { become, stand, draw, fit, INK, ROSE } from './acrobat.js';

// The guides stay open beside the text where there is room.
const menu = document.querySelector('.guides details'), wide = matchMedia('(min-width: 761px)');
const place = () => { menu.open = wide.matches; };
wide.addEventListener('change', place); place();

// The part that is on the screen has another weight in the list.
const parts = [...document.querySelectorAll('.parts a')];
const heads = parts.map(a => document.getElementById(decodeURIComponent(a.hash.slice(1))));
const follow = () => {
  let at = 0;
  heads.forEach((h, i) => { if (h && h.getBoundingClientRect().top < 140) at = i; });
  parts.forEach((a, i) => a.classList.toggle('here', i === at));
};
if (parts.length) { addEventListener('scroll', follow, { passive: true }); follow(); }

// Under the mouse, the "s" of the name stands up as an "i" and turns back.
const home = document.querySelector('.home'), canvas = home.querySelector('.sign');
const s = home.querySelector('#letter-s'), dot = home.querySelector('#dot-s');
let running = false;
if (matchMedia('(hover: hover) and (prefers-reduced-motion: no-preference)').matches) {
  home.addEventListener('pointerenter', () => {
    if (running) return;
    running = true;
    const box = s.getBoundingClientRect(), own = home.getBoundingClientRect(), k = s.getScreenCTM().a;
    canvas.style.left = `${box.left - own.left - 30}px`; canvas.style.top = `${box.top - own.top - 34}px`;
    const x = 30 + box.width / 2, y = 34 + box.height / 2, start = performance.now();
    s.classList.add('away'); dot.classList.add('away');
    const step = now => {
      const t = (now - start) / 900, { ctx } = fit(canvas);
      if (t >= 1) { s.classList.remove('away'); dot.classList.remove('away'); running = false; return; }
      draw(ctx, t < .3 ? become(x, y, k, 1 - t / .3) : become(x, y, k, (t - .3) / .7), { body: INK, head: ROSE });
      requestAnimationFrame(step);
    };
    requestAnimationFrame(step);
  });
}
