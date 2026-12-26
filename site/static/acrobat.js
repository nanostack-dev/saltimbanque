// The acrobat is a line with the head of the joker. The line is a chain of short parts, and a pose
// says how much it turns at each of them. Straight, it is the "i" of the name.
// Everything here is a pure function: the same input gives the same picture.

const N = 60;
export const INK = '#15171C', ROSE = '#F0386B', PAPER = '#FFFFFF';

export const clamp = (v, a = 0, b = 1) => Math.min(b, Math.max(a, v));
export const lerp = (a, b, t) => a + (b - a) * t;
export const part = (t, from, to) => clamp((t - from) / (to - from));
export const inOut = t => t < .5 ? 4 * t ** 3 : 1 - (-2 * t + 2) ** 3 / 2;
export const out = t => 1 - (1 - t) ** 4;

// pose makes a chain from pieces of [length, turn in degrees]. The first piece is at the head.
function pose(gap, ...pieces) {
  const length = pieces.reduce((sum, p) => sum + p[0], 0), turns = new Float64Array(N);
  let at = 0;
  for (const [l, turn] of pieces) {
    const from = at / length * N, to = (at += l) / length * N;
    for (let i = Math.floor(from); i < Math.min(N, Math.ceil(to)); i++) {
      turns[i] += turn * Math.PI / 180 * (Math.min(i + 1, to) - Math.max(i, from)) / (to - from);
    }
  }
  return { gap, length, turns };
}

export const STAND = pose(19.5, [42, 0]);
const TUCK = pose(15, [44, 290]);
const CROUCH = pose(17, [10, 0], [12, 95], [6, 0], [10, -125], [4, 0]);
const REACH = pose(19, [46, 14]);

export function mix(a, b, t) {
  const turns = new Float64Array(N);
  for (let i = 0; i < N; i++) turns[i] = lerp(a.turns[i], b.turns[i], t);
  return { gap: lerp(a.gap, b.gap, t), length: lerp(a.length, b.length, t), turns };
}

const total = p => p.turns.reduce((a, b) => a + b, 0);

// shape gives the points of a pose. heading is the direction from the head to the body, side is -1
// to mirror it. The middle of the body is at 0, 0.
function shape(p, heading, side, scale) {
  const points = [[0, 0]], step = p.length / N;
  let x = 0, y = 0, a = heading;
  for (let i = 0; i < N; i++) {
    a += side * p.turns[i] / 2;
    x += Math.cos(a) * step; y += Math.sin(a) * step;
    a += side * p.turns[i] / 2;
    points.push([x, y]);
  }
  const dot = [-Math.cos(heading) * p.gap, -Math.sin(heading) * p.gap];
  const mx = points.reduce((s, q) => s + q[0], 0) / points.length, my = points.reduce((s, q) => s + q[1], 0) / points.length;
  const move = q => [(q[0] - mx) * scale, (q[1] - my) * scale];
  return { points: points.map(move), dot: move(dot), neck: move([0, 0]), turn: heading - Math.PI / 2, scale };
}

const shift = (s, x, y) => ({ ...s, points: s.points.map(q => [q[0] + x, q[1] + y]), dot: [s.dot[0] + x, s.dot[1] + y], neck: [s.neck[0] + x, s.neck[1] + y] });
const DOWN = Math.PI / 2, HALF = 5.5; // half of the thickness of the line

// onFeet puts a pose with its feet on the point x, y.
function onFeet(p, x, y, side, scale, lean = 0) {
  const s = shape(p, DOWN - side * total(p) + lean, side, scale), foot = s.points[N];
  return shift(s, x - foot[0], y - HALF * scale - foot[1]);
}
const middle = s => [s.points.reduce((a, q) => a + q[0], 0) / (N + 1), s.points.reduce((a, q) => a + q[1], 0) / (N + 1)];

export const stand = (x, y, scale = 1) => onFeet(STAND, x, y, 1, scale);

// breathe is a body that waits, ready to jump. deep is 0 to 1.
export const wait = (x, y, scale, side, deep) => onFeet(mix(STAND, CROUCH, deep), x, y, side, scale);

export const OFF = .24, ON = .76; // when the feet leave and when they land

// leap is a somersault from one bench to another: t from 0 to 1. from and to are {x, y, scale}.
export function leap(from, to, t, { height = 90, flips = 1 } = {}) {
  const side = Math.sign(to.x - from.x) || 1;
  if (t <= OFF) {
    const down = out(part(t, 0, OFF * .6)), up = inOut(part(t, OFF * .55, OFF));
    return onFeet(up > 0 ? mix(CROUCH, REACH, up) : mix(STAND, CROUCH, down), from.x, from.y, side, from.scale, side * .22 * up);
  }
  const landed = onFeet(mix(REACH, CROUCH, .35), to.x, to.y, side, to.scale);
  if (t >= ON) {
    const u = part(t, ON, 1), sink = Math.sin(Math.PI * Math.min(1, u * 1.15)) * .65 * (1 - u);
    return onFeet(mix(mix(mix(REACH, CROUCH, .35), STAND, out(u)), CROUCH, sink), to.x, to.y, side, to.scale);
  }
  const u = part(t, OFF, ON), start = onFeet(REACH, from.x, from.y, side, from.scale, side * .22);
  const [x0, y0] = middle(start), [x1, y1] = middle(landed);
  const tuck = Math.sin(Math.PI * clamp(u)) ** .7, open = mix(REACH, mix(REACH, CROUCH, .35), u);
  const p = mix(open, TUCK, tuck);
  // The turn counts for the middle of the body, so that a curl does not swing it round.
  const lean = pose => DOWN - side * total(pose) / 2;
  const h0 = DOWN - side * total(REACH) + side * .22 + side * total(REACH) / 2, h1 = lean(mix(REACH, CROUCH, .35));
  const heading = lerp(h0, h1 + side * Math.PI * 2 * flips, u) - side * total(p) / 2;
  // Up quickly and down late, over the higher one of the two.
  const top = Math.min(y0, y1) - height, k = Math.sqrt(Math.max(1, y0 - top)), l = Math.sqrt(Math.max(1, y1 - top)), v = u * (k + l) - k;
  return shift(shape(p, heading, side, lerp(from.scale, to.scale, u)), lerp(x0, x1, u), top + v * v);
}

// press is how far a bench gives way under the feet at t of a leap: 0 to 1.
export const press = t => t < ON ? 0 : Math.sin(Math.PI * part(t, ON, 1) ** .6);

// The heads of the logo, drawn once and then copied: "light" has a dark line, "dark" has none.
const HEAD = 256, heads = {};
export const ready = Promise.all(Object.entries({ light: 'mark.svg', dark: 'mark-dark.svg' }).map(async ([kind, file]) => {
  const picture = new Image();
  picture.src = new URL(`logo/${file}`, import.meta.url).href;
  await picture.decode();
  const copy = document.createElement('canvas');
  copy.width = copy.height = HEAD;
  copy.getContext('2d').drawImage(picture, 0, 0, HEAD, HEAD);
  heads[kind] = copy;
})).catch(() => {}); // without the pictures he has a plain dot for a head

// joker puts the head on a neck at x, y. Its chin is at 43 and 91 percent of the picture.
export function joker(ctx, x, y, turn, size, kind = 'light') {
  if (!heads[kind]) return;
  ctx.save();
  ctx.translate(x, y); ctx.rotate(turn);
  ctx.imageSmoothingQuality = 'high';
  ctx.drawImage(heads[kind], -.434 * size, -.915 * size, size, size);
  ctx.restore();
}

// head is a color for a plain dot, or a kind of joker.
export function draw(ctx, s, { body = INK, head = 'light', alpha = 1, lift = 0, spin = 0 } = {}) {
  ctx.save();
  ctx.globalAlpha *= alpha;
  ctx.lineWidth = 11 * s.scale; ctx.lineCap = ctx.lineJoin = 'round';
  ctx.strokeStyle = body; ctx.fillStyle = head;
  ctx.beginPath();
  s.points.forEach((q, i) => i ? ctx.lineTo(q[0], q[1]) : ctx.moveTo(q[0], q[1]));
  ctx.stroke();
  if (head in heads) {
    const up = 7 * s.scale, x = s.neck[0] + Math.sin(s.turn) * up, y = s.neck[1] - Math.cos(s.turn) * up;
    // A head that spins by itself turns round its middle, not round its chin.
    const size = 46 * s.scale, r = size * .45, a = s.turn + spin;
    joker(ctx, x + (Math.sin(s.turn) - Math.sin(a)) * r, y - lift - (Math.cos(s.turn) - Math.cos(a)) * r, a, size, head);
  } else {
    if (!head.startsWith('#')) ctx.fillStyle = body; // the picture is not there yet
    ctx.beginPath(); ctx.arc(s.dot[0], s.dot[1], 7 * s.scale, 0, 7); ctx.fill();
  }
  ctx.restore();
}

// fit gives a canvas the size of its box, in sharp pixels, and returns its context and size.
export function fit(canvas) {
  const w = canvas.clientWidth, h = canvas.clientHeight, dpr = Math.min(2, devicePixelRatio || 1);
  if (canvas.width !== Math.round(w * dpr) || canvas.height !== Math.round(h * dpr)) {
    canvas.width = Math.round(w * dpr); canvas.height = Math.round(h * dpr);
  }
  const ctx = canvas.getContext('2d');
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, w, h);
  return { ctx, w, h };
}
