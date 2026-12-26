// Runs the cases of testdata/cases on real Playwright, to prove that their
// expectations are right before anybody blames saltimbanque.
//
//   go build -o /tmp/serve ./internal/testserver/serve
//   node conformance/playwright/verify.mjs --server /tmp/serve \
//     --playwright /path/to/node_modules/playwright \
//     [--browser NAME] [--executable BINARY] [--full BINARY] [--run REGEXP] [--jobs N] [--verbose 1]
//
// --full is the browser for extensions; without it, that is the one which Playwright installs.
//
// The script format is described in ../doc.go. This file and those in areas/ have the
// same words as the Go files. The cases with Go code have no counterpart here.
//
// Each file in areas/ gets kit, the helpers of this file, and returns what register in
// ../areas_test.go takes:
//
//   commands  name: (r, a) => ...
//   prefixes  the same, for commands that take another command
//   options   name: value => options of browser.newContext, or a promise of them
//   launches  name: value => options of browserType.launch
//   events    name: { event, contextEvent, fn: (r, say) => (...args of the event) => ... }
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import readline from 'node:readline';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { isDeepStrictEqual } from 'node:util';

const flags = {};
for (let i = 2; i < process.argv.length; i += 2)
  flags[process.argv[i].replace(/^--/, '')] = process.argv[i + 1];
if (!flags.server || !flags.playwright)
  throw new Error('usage: verify.mjs --server BINARY --playwright MODULE [--browser NAME] [--executable BINARY] [--run REGEXP] [--jobs N]');

const require = createRequire(import.meta.url);
const playwright = require(path.resolve(flags.playwright));
const { expect } = require(path.join(path.resolve(flags.playwright), 'test'));
const here = path.dirname(fileURLToPath(import.meta.url));
const casesDir = path.join(here, '..', 'testdata', 'cases');
const temporary = fs.mkdtempSync(path.join(os.tmpdir(), 'saltimbanque-verify-'));
const sleep = ms => new Promise(f => setTimeout(f, ms));

// The test server speaks one JSON object per line.
const serve = spawn(flags.server, { stdio: ['pipe', 'pipe', 'inherit'] });
const waiting = new Map();
let seq = 0;
readline.createInterface({ input: serve.stdout }).on('line', line => {
  const answer = JSON.parse(line);
  const { resolve, reject } = waiting.get(answer.seq);
  waiting.delete(answer.seq);
  answer.error ? reject(new Error(answer.error)) : resolve(answer);
});
function ask(command) {
  return new Promise((resolve, reject) => {
    waiting.set(++seq, { resolve, reject });
    serve.stdin.write(JSON.stringify({ ...command, seq }) + '\n');
  });
}

// ---- script format ----

function parseFile(file) {
  const cases = [];
  const lines = fs.readFileSync(file, 'utf8').split('\n');
  const heads = lines.flatMap((l, i) => l.startsWith('=== ') ? [i] : []);
  heads.forEach((head, n) => {
    const [, id, title] = lines[head].match(/^=== ([A-Z]+-\d+) P\d (.+)$/);
    cases.push({ id, title, lines: parseLines(lines.slice(head + 1, heads[n + 1]), head + 2) });
  });
  return cases;
}

function parseLines(lines, first = 1) {
  const out = [];
  for (let i = 0; i < lines.length; i++) {
    let text = lines[i].trim();
    if (!text || (text.startsWith('#') && !text.startsWith('#!')))
      continue;
    const number = first + i;
    const start = text.match(/ (<<+)$/);
    let block = null;
    if (start) {
      const end = '>'.repeat(start[1].length);
      const last = lines.findIndex((l, j) => j > i && l.trim() === end);
      if (last < 0)
        throw new Error(`line ${number}: no ${end} for this block`);
      block = lines.slice(i + 1, last).join('\n');
      text = text.slice(0, -start[1].length).trim();
      i = last;
    }
    out.push({ number, text, block });
  }
  return out;
}

class Args {
  constructor(text, block) {
    this.text = text;
    this.block = block;
  }
  get empty() { return !this.text && this.block === null; }
  copy() { return new Args(this.text, this.block); }
  next() {
    let depth = 0, quote = '';
    for (let i = 0; i < this.text.length; i++) {
      const c = this.text[i];
      if (quote) {
        if (c === '\\' && quote === '"')
          i++;
        else if (c === quote)
          quote = '';
      } else if ('"\'`'.includes(c)) {
        quote = c;
      } else if ('([{'.includes(c)) {
        depth++;
      } else if (')]}'.includes(c)) {
        depth--;
      } else if (c === ' ' && depth <= 0) {
        const word = this.text.slice(0, i);
        this.text = this.text.slice(i).trim();
        return word;
      }
    }
    const word = this.text;
    this.text = '';
    return word;
  }
  rest() {
    const text = this.block === null ? this.text : (this.text + '\n' + this.block).trim();
    this.text = '';
    this.block = null;
    return text;
  }
  // An option that comes before a script.
  option(name) {
    return this.text.startsWith(name + '=') ? JSON.parse(this.next().slice(name.length + 1)) : undefined;
  }
  options() {
    const list = [];
    while (this.text) {
      const word = this.next();
      const m = word.match(/^([a-z]+)=([\s\S]*)$/);
      list.push(m ? [m[1], unquote(m[2])] : [unquote(word), '']);
    }
    return {
      list,
      has: key => list.some(p => p[0] === key),
      get: key => list.find(p => p[0] === key)?.[1] ?? '',
      get timeout() { return this.has('timeout') ? { timeout: duration(this.get('timeout')) } : {}; },
    };
  }
}

function unquote(word) {
  if (word.length < 2 || word[0] !== word.at(-1))
    return word;
  if (word[0] === '"')
    return JSON.parse(word);
  return '\'`'.includes(word[0]) ? word.slice(1, -1) : word;
}

function duration(text) {
  const [, n, unit] = text.match(/^(\d+)(ms|s)$/);
  return n * (unit === 's' ? 1000 : 1);
}

const parseRegex = word => {
  const m = word.match(/^\/((?:[^/\\]|\\.)+)\/([a-z]*)$/);
  return m ? new RegExp(m[1], m[2]) : word;
};
const matcher = word => word[0] === '/' ? parseRegex(word) : word[0] === '[' ? JSON.parse(word) : unquote(word);

function locate(page, word) {
  if (!/^(getBy\w+|locator|frameLocator)\(/.test(word))
    return page.locator(unquote(word));
  // locator(...) inside an option must start at the page too. A frame has a method page.
  return new Function('$at', `with ($at) { return $at.${word}; }`)(page);
}

function equal(got, want) {
  if (!isDeepStrictEqual(got ?? null, want ?? null))
    throw new Error(`got  ${JSON.stringify(got)}\nwant ${JSON.stringify(want)}`);
}

// ---- failures ----

// kinds maps the Go error kinds to what Playwright writes in the same case.
const kinds = {
  notfound: /waiting for|not found/,
  ambiguous: /strict mode violation/,
  notready: /is not (visible|enabled|stable|editable)|not enabled|hidden frame|outside of the viewport/,
  covered: /intercepts pointer events/,
  navigation: /net::|interrupted by another navigation|Download is starting|page\.goto: Timeout|navigating/,
  expectation: /expect\(/,
  closed: /has been closed|Browser closed|canceled|detached/,
  crashed: /crashed/,
  invalid: /cannot be filled|At least one of|Cannot|is not an? |Unknown key|Malformed|Expected options|Clipped area/,
  notapplied: /did not change its state|did not accept the drop/,
  any: /./,
  timeout: /Timeout [\d.]+ms exceeded|Timeout: +\d+ms/,
};

const clean = error => (error.message ?? String(error)).replace(/\x1b\[\d+m/g, '');

function matchKinds(error, groups) {
  for (const group of groups.split(',')) {
    if (!group.split('|').some(kind => kinds[kind].test(clean(error))))
      throw new Error(`wrong kind of failure, want ${group}: ${clean(error)}`);
  }
}

// ---- commands ----

const browserName = flags.browser ?? 'chromium';
const launch = (args, more = {}) => playwright[browserName].launch({ args, executablePath: flags.executable, ...more });
const browsers = new Map();
function browserWith(args) {
  if (!browsers.has(args))
    browsers.set(args, launch(args.split(' ').filter(Boolean)));
  return browsers.get(args);
}

// settingsOf returns the options that are those of a context. navigationTimeout, which an area
// adds, is none of newContext.
const settingsOf = async options => Object.assign({}, ...await Promise.all(options.list.map(([name, value]) => contextOptions[name]?.(value))));

class Runner {
  static async open(text) {
    const r = new Runner();
    r.server = await ask({ op: 'new' });
    r.vars = { PREFIX: r.server.prefix, CROSS: r.server.cross, HTTPS: r.server.https, CLOSED: await closedPort(), SOCKS: r.server.socks, HOST: new URL(r.server.prefix).host, PORT: new URL(r.server.prefix).port };
    const options = new Args(r.expand(text), null).options();
    const launches = options.list.filter(([name]) => launchOptions[name]).map(([name, value]) => launchOptions[name](value));
    r.own = options.has('own') || launches.length > 0;
    r.browser = await (r.own ? launch([], Object.assign({}, ...launches)) : browserWith(options.get('args')));
    r.shared = { contexts: [], jobs: [], dialogs: [], console: [], pageErrors: [], held: [], mode: '', events: [], listeners: [], requests: [], installed: [], frames: {}, pictures: {} };
    await r.openContext(options);
    return r;
  }

  async openContext(options, more = {}) {
    const { navigationTimeout, ...own } = { ...await settingsOf(options), ...more };
    const context = await this.browser.newContext(own);
    this.shared.contexts.push(context);
    this.use(context, await context.newPage(), navigationTimeout);
  }

  // As runner.use.
  use(context, page, navigationTimeout) {
    this.context = context;
    this.context.setDefaultTimeout(10000);
    if (navigationTimeout)
      this.context.setDefaultNavigationTimeout(navigationTimeout);
    this.page = page;
    this.tabs = [this.page];
    this.page.on('console', m => this.shared.console.push(m.text()));
    this.page.on('pageerror', e => this.shared.pageErrors.push(e.message));
  }

  async close() {
    for (const context of this.shared.contexts)
      await context.close();
    if (this.own)
      await this.browser.close();
    await ask({ op: 'close', server: this.server.server });
  }

  expand(text) {
    return Object.entries(this.vars).reduce((t, [k, v]) => t.replaceAll(`{${k}}`, v), text);
  }

  async play(lines) {
    for (const line of lines) {
      try {
        await this.do(new Args(this.expand(line.text), line.block === null ? null : this.expand(line.block)));
      } catch (e) {
        throw new Error(`line ${line.number}: ${line.text}\n${clean(e)}`);
      }
    }
  }

  async do(a) {
    const name = a.next();
    if (prefixes[name])
      return await prefixes[name](this, a);
    if (!commands[name])
      throw new Error(`unknown command ${name}`);
    await commands[name](this, a);
    if (!a.empty)
      throw new Error(`${name} does not know what to do with ${a.rest()}`);
  }

  // Where a command runs: the prefix "in" sets frame.
  get at() { return this.frame ?? this.page; }

  copy() { return Object.assign(new Runner(), this); }

  frames(n) {
    return this.page.evaluate(async n => {
      for (let i = 0; i < n; i++)
        await new Promise(f => requestAnimationFrame(() => requestAnimationFrame(f)));
    }, n);
  }

  async soon(attempt) {
    const deadline = Date.now() + 5000;
    for (;;) {
      try {
        return await attempt();
      } catch (e) {
        if (Date.now() > deadline)
          throw e;
      }
      await sleep(20);
    }
  }
}

// A port below those that a system gives out by itself, so no server of another
// case gets it later.
function closedPort() {
  return new Promise(resolve => {
    const port = 20000 + Math.floor(Math.random() * 12000);
    const server = net.createServer();
    server.on('error', () => resolve(closedPort()));
    server.listen(port, '127.0.0.1', () => server.close(() => resolve(String(port))));
  });
}

async function failure(run) {
  try {
    await run();
  } catch (e) {
    return e;
  }
}

const launchOptions = {}; // of the areas
const contextOptions = {
  viewport: size => {
    const [width, height] = size.split('x').map(Number);
    return { viewport: { width, height } };
  },
  insecure: () => ({ ignoreHTTPSErrors: true }),
  // Playwright always has what the options "history" and "downloads" turn on.
};

const prefixes = {
  start: (r, a) => {
    const job = { text: a.text, done: false };
    job.promise = failure(() => r.copy().do(a)).then(error => Object.assign(job, { done: true, error }));
    r.shared.jobs.push(job);
  },
  pending: async r => {
    await r.frames(5);
    const early = r.shared.jobs.find(j => j.done);
    if (early)
      throw new Error(`${early.text} ended early: ${early.error ? clean(early.error) : 'passed'}`);
  },
  finish: async (r, a) => {
    const limit = a.empty ? 20000 : duration(a.next());
    const late = sleep(limit);
    for (const job of r.shared.jobs.splice(0)) {
      await Promise.race([job.promise, late]);
      if (!job.done)
        throw new Error(`${job.text} is still running after ${limit}ms`);
      if (job.error)
        throw job.error;
    }
  },
  fails: async (r, a) => {
    const groups = a.next();
    const texts = [];
    while (a.text.startsWith('text='))
      texts.push(unquote(a.next().slice('text='.length)));
    const error = await failure(() => r.do(a));
    if (!error)
      throw new Error(`it passed, want a failure of kind ${groups}`);
    matchKinds(error, groups);
    for (const text of texts) {
      if (!text.split('|').some(t => clean(error).includes(t)))
        throw new Error(`the message must have ${text}:\n${clean(error)}`);
    }
  },
  maybe: async (r, a) => {
    const groups = a.next();
    const error = await failure(() => r.do(a));
    if (error)
      matchKinds(error, groups);
  },
  'soon-fails': async (r, a) => {
    const groups = a.next();
    await r.soon(async () => {
      const error = await failure(() => r.do(a.copy()));
      if (!error)
        throw new Error('it still passes');
      matchKinds(error, groups);
    });
  },
  repeat: async (r, a) => {
    const word = a.next();
    const lines = parseLines(a.rest().split('\n'));
    if (/^\d+$/.test(word)) {
      for (let i = 0; i < +word; i++)
        await r.play(lines);
      return;
    }
    const [, name, values] = word.match(/^(\w+)=(.*)$/);
    for (const value of values.split(',')) {
      r.vars[name] = value;
      value.split('/').forEach((part, i) => r.vars[`${name}.${i}`] = part);
      try {
        await r.play(lines);
      } catch (e) {
        throw new Error(`with ${value}: ${clean(e)}`);
      }
    }
  },
  playwright: (r, a) => r.do(a),
  saltimbanque: () => {},
  popup: async (r, a) => {
    const [popup] = await Promise.all([r.page.waitForEvent('popup'), r.copy().do(a)]);
    r.page = popup;
    r.tabs.push(popup);
  },
  download: async (r, a) => {
    const [download] = await Promise.all([r.page.waitForEvent('download'), r.copy().do(a)]);
    r.shared.download = download;
  },
};

async function navigation(r, a, run) {
  const o = a.options();
  const response = await run({ ...o.timeout, ...(o.has('until') ? { waitUntil: o.get('until') } : {}), ...(o.has('referer') ? { referer: o.get('referer') } : {}) });
  if (response)
    r.shared.requests.push(response.request());
  if (o.get('status') === 'none')
    equal(response, null);
  else if (o.has('status'))
    equal(response.status(), +o.get('status'));
  if (o.has('at'))
    equal(response.url(), o.get('at'));
}

const on = method => async (r, a) => {
  const target = locate(r.at, a.next());
  const o = a.options();
  await target[method]({
    ...o.timeout,
    ...(o.has('force') ? { force: true } : {}),
    ...(o.has('trial') ? { trial: true } : {}),
    ...(o.has('modifiers') ? { modifiers: o.get('modifiers').split('+') } : {}),
  });
};
const withText = method => async (r, a) => {
  const target = locate(r.at, a.next()), value = unquote(a.next());
  await target[method](value, a.options().timeout);
};
const reads = method => async (r, a) => {
  const target = locate(r.at, a.next()), want = unquote(a.next());
  equal(await target[method](a.options().timeout), want);
};
const is = method => async (r, a) => {
  equal(await locate(r.at, a.next())[method](), JSON.parse(a.next()));
};
// saltimbanque calls a function that it finds in the text. Playwright does so only
// for real functions, not for text.
const evaluate = (page, js) => page.evaluate(`(v => typeof v === 'function' ? v() : v)(\n${js}\n)`);
const evaluateOn = (target, js) => target.evaluate(new Function('e', `return (${js})(e)`));

const matchers = {
  visible: 'toBeVisible', hidden: 'toBeHidden', attached: 'toBeAttached', 'in-viewport': 'toBeInViewport',
  enabled: 'toBeEnabled', disabled: 'toBeDisabled', editable: 'toBeEditable', checked: 'toBeChecked',
  focused: 'toBeFocused', empty: 'toBeEmpty',
};
const valueMatchers = {
  text: 'toHaveText', contains: 'toContainText', value: 'toHaveValue', class: 'toHaveClass', name: 'toHaveAccessibleName',
};

async function onDialog(shared, dialog) {
  shared.dialogs.push(`${dialog.type()}: ${dialog.message()}` + (dialog.defaultValue() ? ` [${dialog.defaultValue()}]` : ''));
  if (shared.mode === 'accept')
    await dialog.accept(shared.text);
  else if (shared.mode === 'hold')
    shared.held.push(dialog);
  else
    await dialog.dismiss();
}

// ---- events, as in events_test.go ----

const eventNames = { page: 'popup', dom: 'domcontentloaded', error: 'pageerror', 'console-at': 'console', stack: 'pageerror', finished: 'requestfinished', failed: 'requestfailed' };
const contextNames = { page: 'page', load: 'pageload', close: 'pageclose', error: 'weberror' };
const eventFunctions = {}; // of the areas

function listenTo(r, source, isContext, name, whose) {
  const say = (page, ...details) => { r.shared.events.push(whose(page) + [name, ...details].join(' ')); };
  const place = ({ url, lineNumber, columnNumber }) => `${url.replace(r.server.prefix, '') || '-'}:${lineNumber + 1}:${columnNumber + 1}`;
  const told = (q, ...details) => { r.shared.requests.push(q); say(q.serviceWorker() ? null : pageOf(q), ...details); };
  const errorOf = e => isContext ? [e.page(), e.error()] : [r.page, e];
  const functions = {
    console: m => say(m.page(), m.type(), m.text()),
    'console-at': m => say(m.page(), place(m.location())),
    error: e => { const [page, error] = errorOf(e); say(page, `[${error.name}]`, error.message); },
    stack: e => { const [page, error] = errorOf(e); say(page, error.stack); },
    dialog: d => { say(d.page(), d.type(), d.message()); return d.dismiss(); },
    dialogclosed: d => say(d.page(), d.type(), d.message()),
    download: d => say(d.page(), d.suggestedFilename()),
    request: q => told(q, q.method(), pathOf(r, q.url())),
    response: s => told(s.request(), s.status(), pathOf(r, s.url())),
    finished: q => told(q, pathOf(r, q.url())),
    failed: q => told(q, pathOf(r, q.url()), q.failure().errorText),
  };
  const fn = eventFunctions[name]?.(r, say) ?? functions[name] ?? (page => say(page));
  const event = isContext && contextNames[name] || eventNames[name] || name;
  source.on(event, fn);
  r.shared.listeners.push(() => source.off(event, fn));
}

async function assetFile(r, name) {
  const file = path.join(fs.mkdtempSync(path.join(temporary, 'file-')), path.basename(name));
  fs.writeFileSync(file, Buffer.from(await (await fetch(`${r.server.cross}/${name}`)).arrayBuffer()));
  fs.utimesSync(file, 1577934245, 1577934245);
  return file;
}

const pathOf = (r, url) => url.startsWith(r.server.prefix) ? url.slice(r.server.prefix.length) : url;
// Playwright has no frame yet for the first request of a popup.
const pageOf = q => { try { return q.frame().page(); } catch { return undefined; } };

const lastOf = (r, all) => {
  r.shared.requests.push(...all);
  return [String(all.length), pathOf(r, all[0].url()), pathOf(r, all.at(-1).url())];
};
const history = async (r, what, filter) => what === 'requests'
  ? lastOf(r, await r.page.requests())
  : what === 'console'
  ? (await r.page.consoleMessages({ filter })).map(m => m.text())
  : (await r.page.pageErrors({ filter })).map(e => e.message);

const eventCommands = {
  listen: (r, a) => {
    const who = a.next(), names = [], first = r.tabs[0];
    while (!a.empty)
      names.push(a.next());
    if (who === 'new') {
      r.context.on('page', page => {
        r.shared.events.push('new page');
        names.forEach(name => listenTo(r, page, false, name, () => 'new '));
      });
      return;
    }
    const isContext = who === 'context';
    names.forEach(name => listenTo(r, r[who], isContext, name, page => !isContext ? '' : page === null ? 'worker ' : page === first ? 'first ' : 'other '));
  },
  unlisten: r => r.shared.listeners.forEach(stop => stop()),
  events: (r, a) => equal(r.shared.events, matcher(a.next())),
  'soon-events': (r, a) => {
    const want = matcher(a.next());
    return r.soon(() => equal(r.shared.events, want));
  },
  forget: r => { r.shared.events = []; },
  history: async (r, a) => {
    const what = a.next(), word = a.next(), since = word === 'since';
    equal(await history(r, what, since ? 'since-navigation' : 'all'), matcher(since ? a.next() : word));
  },
  'soon-history': (r, a) => {
    const what = a.next(), want = matcher(a.next());
    return r.soon(async () => equal(await history(r, what, 'all'), want));
  },
  'clear-history': async r => { await r.page.clearConsoleMessages(); await r.page.clearPageErrors(); },
  opener: async (r, a) => equal(await r.page.opener() !== null, JSON.parse(a.next())),
};

// Decodes an image in a page, which saves a PNG library.
async function pixels(r, data, points) {
  const page = await (await browserWith('')).newPage();
  try {
    return await page.evaluate(async ([base64, points]) => {
      const blob = await (await fetch('data:image/png;base64,' + base64)).blob();
      const image = await createImageBitmap(blob);
      const canvas = new OffscreenCanvas(image.width, image.height).getContext('2d');
      canvas.drawImage(image, 0, 0);
      return { size: `${image.width}x${image.height}`, colours: points.map(([x, y]) => [...canvas.getImageData(x, y, 1, 1).data]) };
    }, [data.toString('base64'), points]);
  } finally {
    await page.close();
  }
}

const commands = {
  route: async (r, a) => {
    const pathname = a.next();
    const block = a.block ?? '';
    a.block = null;
    const o = a.options();
    const header = Object.fromEntries(o.list.filter(p => p[0].includes(': ')).map(p => p[0].split(/: (.*)/s)));
    await ask({ op: 'handle', server: r.server.server, path: pathname, route: {
      status: +o.get('status'), header, body: o.get('body') + block, asset: o.get('asset'), auth: o.get('auth'),
      delay: o.has('delay') ? duration(o.get('delay')) * 1e6 : 0, stall: o.has('stall'), endless: o.has('endless'), destroy: o.has('destroy'),
      breaks: +o.get('breaks'), cut: o.has('cut'), encoding: o.get('encoding'), damaged: o.has('damaged'),
    } });
  },
  redirect: (r, a) => ask({ op: 'handle', server: r.server.server, path: a.next(), route: { redirect: a.next() } }),
  release: (r, a) => ask({ op: 'release', server: r.server.server, path: a.next() }),
  requested: (r, a) => ask({ op: 'wait', server: r.server.server, path: a.next() }),
  requests: async (r, a) => {
    equal((await ask({ op: 'requests', server: r.server.server, path: a.next() })).count, +a.next());
  },

  goto: (r, a) => {
    const url = a.next();
    return navigation(r, a, options => r.at.goto(url.startsWith('/') ? r.server.prefix + url : url, options));
  },
  reload: (r, a) => navigation(r, a, options => r.page.reload(options)),
  back: (r, a) => navigation(r, a, options => r.page.goBack(options)),
  forward: (r, a) => navigation(r, a, options => r.page.goForward(options)),
  content: (r, a) => {
    const until = a.text.startsWith('until=') ? { waitUntil: a.next().slice('until='.length) } : {};
    return r.at.setContent(a.rest(), until);
  },
  'has-content': async (r, a) => {
    const want = unquote(a.next());
    equal(await r.at.content({ includeShadow: a.options().has('shadow') }), want);
  },
  url: (r, a) => equal(r.at.url(), unquote(a.next())),
  title: async (r, a) => equal(await r.at.title(), unquote(a.next())),
  'wait-url': (r, a) => {
    const want = matcher(a.next()), o = a.options();
    return r.at.waitForURL(want, { ...o.timeout, ...(o.has('until') ? { waitUntil: o.get('until') } : {}) });
  },
  'wait-load': (r, a) => r.at.waitForLoadState(a.next()),
  tab: (r, a) => { r.page = r.tabs[+a.next()]; },
  close: (r, a) => r[a.next()].close(),
  closed: (r, a) => equal(r.page.isClosed(), JSON.parse(a.next())),
  pages: (r, a) => equal(r.context.pages().length, +a.next()),
  crash: async r => { await failure(() => r.page.goto('chrome://crash', { timeout: 2000 })); },
  screenshot: async (r, a) => {
    const o = a.options();
    const target = o.has('on') ? locate(r.at, o.get('on')) : r.page;
    const data = await target.screenshot({
      ...o.timeout,
      ...(o.has('full') ? { fullPage: true } : {}),
      ...(o.has('mask') ? { mask: [locate(r.at, o.get('mask'))] } : {}),
    });
    const wanted = o.list.filter(p => p[0] === 'pixel').map(p => p[1].split(','));
    if (!wanted.length && !o.has('size'))
      return;
    const image = await pixels(r, data, wanted.map(([x, y]) => [+x, +y]));
    if (o.has('size'))
      equal(image.size, o.get('size'));
    wanted.forEach(([x, y, colour], i) => {
      const n = parseInt(colour.slice(1), 16);
      const near = [n >> 16, n >> 8 & 255, n & 255].every((c, j) => Math.abs(c - image.colours[i][j]) <= 2);
      if (!near)
        throw new Error(`pixel ${x},${y} is ${image.colours[i]}, want ${colour}`);
    });
  },

  eval: async (r, a) => { await evaluate(r.at, a.rest()); },
  want: async (r, a) => {
    const want = JSON.parse(a.next());
    equal(await evaluate(r.at, a.rest()), want);
  },
  soon: (r, a) => {
    const want = JSON.parse(a.next()), js = a.rest();
    return r.soon(async () => equal(await evaluate(r.at, js), want));
  },
  'eval-on': async (r, a) => { await evaluateOn(locate(r.at, a.next()), a.rest()); },
  'want-on': async (r, a) => {
    const target = locate(r.at, a.next()), want = JSON.parse(a.next());
    equal(await evaluateOn(target, a.rest()), want);
  },
  'soon-on': (r, a) => {
    const target = locate(r.at, a.next()), want = JSON.parse(a.next()), js = a.rest();
    return r.soon(async () => equal(await evaluateOn(target, js), want));
  },
  each: async (r, a) => {
    const target = locate(r.at, a.next()), want = JSON.parse(a.next()), js = a.rest();
    const got = [];
    for (const one of await target.all())
      got.push(await evaluateOn(one, js));
    equal(got, want);
  },
  frames: (r, a) => r.frames(+a.next()),
  sleep: (r, a) => sleep(duration(a.next())),

  click: on('click'),
  hover: on('hover'),
  clear: on('clear'),
  check: on('check'),
  uncheck: on('uncheck'),
  fill: withText('fill'),
  type: withText('pressSequentially'),
  press: withText('press'),
  focus: (r, a) => locate(r.at, a.next()).focus(),
  scroll: (r, a) => locate(r.at, a.next()).scrollIntoViewIfNeeded(),
  key: (r, a) => r.page.keyboard.press(unquote(a.next())),
  keys: (r, a) => r.page.keyboard.type(unquote(a.next())),
  mouse: (r, a) => {
    a.next();
    return r.page.mouse.move(+a.next(), +a.next());
  },
  drag: (r, a) => {
    const source = locate(r.at, a.next()), target = locate(r.at, a.next());
    const o = a.options();
    const point = key => {
      const [x, y] = o.get(key).split(',');
      return { x: +x, y: +y };
    };
    return source.dragTo(target, {
      ...o.timeout,
      ...(o.has('from') ? { sourcePosition: point('from') } : {}),
      ...(o.has('at') ? { targetPosition: point('at') } : {}),
    });
  },
  select: async (r, a) => {
    const target = locate(r.at, a.next());
    const o = a.options();
    const choices = o.list.filter(p => ['label', 'value', 'index'].includes(p[0]))
        .map(([k, v]) => ({ [k]: k === 'index' ? +v : v }));
    const got = await target.selectOption(choices, { ...o.timeout, ...(o.has('force') ? { force: true } : {}) });
    if (o.has('returns'))
      equal(got, matcher(o.get('returns')));
  },
  upload: async (r, a) => {
    const target = locate(r.at, a.next());
    const o = a.options();
    await target.setInputFiles(await filesOf(r, o), o.timeout);
  },
  waitfor: (r, a) => {
    const target = locate(r.at, a.next()), state = a.next();
    return target.waitFor({ state, ...a.options().timeout });
  },
  expect: async (r, a) => {
    let e = expect(locate(r.at, a.next()));
    let name = a.next();
    if (name === 'not') {
      e = e.not;
      name = a.next();
    }
    if (matchers[name])
      return await e[matchers[name]](a.options().timeout);
    if (name === 'count') {
      const n = +a.next();
      return await e.toHaveCount(n, a.options().timeout);
    }
    const want = matcher(a.next());
    await e[valueMatchers[name]](want, a.options().timeout);
  },

  text: reads('textContent'),
  'inner-text': reads('innerText'),
  value: reads('inputValue'),
  visible: is('isVisible'),
  hidden: is('isHidden'),
  checked: is('isChecked'),
  attr: async (r, a) => equal(await locate(r.at, a.next()).getAttribute(a.next()), unquote(a.next())),
  count: async (r, a) => equal(await locate(r.at, a.next()).count(), +a.next()),
  'visibility-table': async (r, a) => {
    await r.page.goto(r.server.prefix + a.next());
    const exceptions = JSON.parse(a.next());
    const rows = await r.page.evaluate(() => {
      document.head.appendChild(document.createElement('style')).textContent = '.test-section { display: block !important }';
      return [...document.querySelectorAll('.testCase')].map(e =>
        [e.getAttribute('cy-label'), e.getAttribute('cy-expect') || e.getAttribute('cy-modern-expect')]);
    });
    if (!rows.length)
      throw new Error('no elements');
    const wrong = [];
    for (const [i, [label, expected]] of rows.entries()) {
      const visible = await r.page.locator('.testCase').nth(i).isVisible();
      if (visible !== ((expected === 'visible') !== exceptions.includes(label)))
        wrong.push(`${label}: visible is ${visible}`);
    }
    if (wrong.length)
      throw new Error(`${wrong.length} of ${rows.length}:\n${wrong.join('\n')}`);
  },

  dialog: async (r, a) => {
    const mode = a.next();
    if (mode === 'release') {
      await Promise.all(r.shared.held.splice(0).map(d => d.dismiss()));
      return;
    }
    if (!r.shared.mode)
      r.page.on('dialog', d => onDialog(r.shared, d));
    r.shared.mode = mode;
    r.shared.text = a.empty ? undefined : unquote(a.next());
  },
  dialogs: (r, a) => equal(r.shared.dialogs, matcher(a.next())),
  'soon-dialogs': (r, a) => {
    const want = matcher(a.next());
    return r.soon(() => equal(r.shared.dialogs, want));
  },
  console: (r, a) => {
    const want = matcher(a.next());
    return r.soon(() => equal(r.shared.console, want));
  },
  'page-errors': (r, a) => equal(r.shared.pageErrors, matcher(a.next())),
  'soon-page-errors': (r, a) => {
    const text = unquote(a.next());
    return r.soon(() => {
      if (r.shared.pageErrors.length !== 1 || !r.shared.pageErrors[0].includes(text))
        throw new Error(`page errors ${JSON.stringify(r.shared.pageErrors)}, want one with ${text}`);
    });
  },
  downloaded: async (r, a) => {
    const o = a.options(), d = r.shared.download;
    if (o.has('name'))
      equal(d.suggestedFilename(), o.get('name'));
    if (o.has('url'))
      equal(d.url(), o.get('url'));
    if (o.has('save')) {
      const file = path.join(fs.mkdtempSync(path.join(temporary, 'save-')), o.get('save'));
      for (let i = 0; i < 2; i++) {
        await d.saveAs(file);
        equal(fs.readFileSync(file, 'utf8'), o.get('body'));
      }
    }
    const parts = [];
    for await (const part of await d.createReadStream()) // it can be on another machine
      parts.push(part);
    const data = Buffer.concat(parts);
    if (o.has('body'))
      equal(data.toString(), o.get('body'));
    else if (!data.length)
      throw new Error('the file is empty');
  },
  'delete-download': r => r.shared.download.delete(),
  'cancel-download': r => r.shared.download.cancel(),
  'download-failure': async r => {
    const reason = await r.shared.download.failure();
    if (reason)
      throw new Error(reason);
  },
  ...eventCommands,
};

// ---- areas ----

// filesOf reads path=ASSET, or name= mime= body=.
async function filesOf(r, o) {
  if (o.has('name'))
    return { name: o.get('name'), mimeType: o.get('mime'), buffer: Buffer.from(o.get('body')) };
  return Promise.all(o.list.filter(([key]) => key === 'path').map(([, value]) => assetFile(r, value)));
}

const kit = { ask, assetFile, clean, duration, equal, evaluate, expect, failure, filesOf, locate, matcher, parseLines, pathOf, playwright, program: { executablePath: flags.executable }, full: flags.full, settingsOf, sleep, temporary, unquote };
const add = (all, more = {}) => {
  for (const name of Object.keys(more)) {
    if (name in all)
      throw new Error(`two areas have a word ${name}`);
    all[name] = more[name];
  }
};
for (const file of fs.readdirSync(path.join(here, 'areas')).sort()) {
  const area = (await import(pathToFileURL(path.join(here, 'areas', file)))).default(kit);
  add(commands, area.commands);
  add(prefixes, area.prefixes);
  add(contextOptions, area.options);
  add(launchOptions, area.launches);
  for (const [name, { event, contextEvent, fn }] of Object.entries(area.events ?? {})) {
    add(eventFunctions, { [name]: fn });
    add(eventNames, { [name]: event });
    add(contextNames, { [name]: contextEvent ?? event });
  }
}

// ---- main ----

async function runCase(c) {
  let lines = c.lines;
  let options = '';
  if (lines[0].text.startsWith('options ')) {
    options = lines[0].text.slice('options '.length);
    lines = lines.slice(1);
  }
  const r = await Runner.open(options);
  const late = sleep(30000).then(() => { throw new Error('the case took more than 30s'); });
  try {
    await Promise.race([r.play(lines), late]);
  } finally {
    late.catch(() => {});
    await Promise.race([r.close().catch(() => {}), sleep(5000)]);
  }
}

const filter = new RegExp(flags.run ?? '.');
const queue = fs.readdirSync(casesDir).sort().flatMap(f => parseFile(path.join(casesDir, f))).filter(c => filter.test(c.id));
const total = queue.length;
console.log(`playwright ${require(path.join(path.resolve(flags.playwright), 'package.json')).version}, ${browserName} ${(await browserWith('')).version()}`);
const failed = [];
const again = [];
await Promise.all(Array.from({ length: +(flags.jobs ?? 6) }, async () => {
  for (let c = queue.shift(); c; c = queue.shift()) {
    const start = Date.now();
    const error = await failure(() => runCase(c));
    if (error)
      again.push(c);
    if (error || flags.verbose)
      console.log(`${error ? 'FAIL' : 'ok  '} ${c.id} ${c.title} (${Date.now() - start}ms)${error ? '\n  ' + clean(error).replaceAll('\n', '\n  ') : ''}`);
  }
}));
// On a busy machine Playwright now and then resets a connection of its own, in the middle of a TLS
// handshake through a proxy. A wrong expectation fails each time, so a case gets two more tries,
// alone.
for (const c of again) {
  const tries = [];
  while (tries.length < 2 && (!tries.length || tries.at(-1)))
    tries.push(await failure(() => runCase(c)));
  if (tries.at(-1))
    failed.push(c.id);
  console.log(tries.at(-1) ? `FAIL ${c.id} failed 3 times` : `ok   ${c.id} passed when it ran alone`);
}
for (const browser of browsers.values())
  await (await browser).close();
serve.stdin.end();
fs.rmSync(temporary, { recursive: true, force: true });
console.log(`${total - failed.length} of ${total} cases passed`);
process.exit(failed.length ? 1 : 0);
