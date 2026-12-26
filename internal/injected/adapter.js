// The only object Go talks to. It holds everything that depends on the version
// of Playwright's injected script, and all rules that are our own.
//
// Every function takes one object and returns one object with a status:
//   ok         done
//   missing    nothing matches
//   ambiguous  several elements match a strict locator
//   notready   hidden, disabled, moving, without focus, ...: see state and reason
//   covered    another element would get the click
//   detached   the held element left the page: look it up again
//   unmet      an expectation does not hold yet
//   overlaid   one of the overlays of the query is visible: nothing was done
//   failed     final: a wrong selector or the wrong kind of element
(injected, relay, page) => {
  'use strict';
  const { mobile } = page;
  const { builtins, getAriaRole, getElementAccessibleNameText, isElementVisible, normalizeWhiteSpace } = injected.utils;
  const { document, window } = injected;
  const now = () => builtins.performance.now();

  // ---------------------------------------------------------------- DOM access
  // A form exposes its named controls as properties, also in this world:
  // <input name="matches"> hides form.matches. Always go through the prototypes.
  const getter = (proto, name) => {
    const { get } = Object.getOwnPropertyDescriptor(proto, name);
    return node => get.call(node);
  };
  const method = (proto, name) => {
    const fn = proto[name];
    return (node, ...args) => fn.apply(node, args);
  };
  const parentNode = getter(Node.prototype, 'parentNode');
  const parentElement = getter(Node.prototype, 'parentElement');
  const isConnected = getter(Node.prototype, 'isConnected');
  const nodeType = getter(Node.prototype, 'nodeType');
  const childNodes = getter(Node.prototype, 'childNodes');
  const textContent = getter(Node.prototype, 'textContent');
  const rootOf = method(Node.prototype, 'getRootNode');
  const localName = getter(Element.prototype, 'localName');
  const classList = getter(Element.prototype, 'classList');
  const attributes = getter(Element.prototype, 'attributes');
  const assignedSlot = getter(Element.prototype, 'assignedSlot');
  const clientLeft = getter(Element.prototype, 'clientLeft');
  const clientTop = getter(Element.prototype, 'clientTop');
  const innerHTML = getter(Element.prototype, 'innerHTML');
  const matches = method(Element.prototype, 'matches');
  const closest = method(Element.prototype, 'closest');
  const getAttribute = method(Element.prototype, 'getAttribute');
  const hasAttribute = method(Element.prototype, 'hasAttribute');
  const boxOf = method(Element.prototype, 'getBoundingClientRect');
  const boxesOf = method(Element.prototype, 'getClientRects');
  const scrollBy = method(Element.prototype, 'scrollBy');
  const scrollIntoView = method(Element.prototype, 'scrollIntoView');
  const animationsOf = method(Element.prototype, 'getAnimations');
  const queryAll = method(Document.prototype, 'querySelectorAll');
  const elementInDocument = method(Document.prototype, 'elementFromPoint');
  const elementInShadow = method(ShadowRoot.prototype, 'elementFromPoint');
  const elementsInDocument = method(Document.prototype, 'elementsFromPoint');
  const elementsInShadow = method(ShadowRoot.prototype, 'elementsFromPoint');
  const activeInDocument = getter(Document.prototype, 'activeElement');
  const activeInShadow = getter(ShadowRoot.prototype, 'activeElement');
  const bodyOf = getter(Document.prototype, 'body');
  const rootElementOf = getter(Document.prototype, 'documentElement');
  const readyStateOf = getter(Document.prototype, 'readyState');
  const editableHTML = getter(HTMLElement.prototype, 'isContentEditable');
  const innerText = getter(HTMLElement.prototype, 'innerText');
  const htmlTabIndex = getter(HTMLElement.prototype, 'tabIndex');
  // What was made in an iframe and then moved here is no instance of the classes of this
  // window.
  const namespaceOf = getter(Element.prototype, 'namespaceURI');
  const isShadow = node => !!node && nodeType(node) === Node.DOCUMENT_FRAGMENT_NODE && !!node.host;
  const isHTML = el => nodeType(el) === Node.ELEMENT_NODE && namespaceOf(el) === 'http://www.w3.org/1999/xhtml';
  const isForm = el => isHTML(el) && localName(el) === 'form';
  const tabIndex = el => isHTML(el) ? htmlTabIndex(el) : el.tabIndex;

  const isEditable = el => isHTML(el) && editableHTML(el);
  const isField = el => ['input', 'textarea', 'select'].includes(localName(el));
  const styleOf = el => window.getComputedStyle(el);
  const shadowHost = node => {
    const root = parentNode(node);
    return isShadow(root) ? root.host : null;
  };
  // The parent in the tree that is drawn: slot, then parent, then shadow host.
  const above = el => assignedSlot(el) || parentElement(el) || shadowHost(el);
  function* selfAndAbove(el) {
    for (let e = el; e; e = above(e))
      yield e;
  }
  const isInside = (el, ancestor) => {
    for (const e of selfAndAbove(el)) {
      if (e === ancestor)
        return true;
    }
    return false;
  };

  // Adapted from Playwright's InjectedScript.retarget: the element that a state
  // or a click is really about, such as the button around an icon.
  function retarget(node, mode) {
    let el = nodeType(node) === Node.ELEMENT_NODE ? node : parentElement(node);
    if (!el || isField(el) || isEditable(el))
      return el;
    if (mode === 'button-link')
      return closest(el, 'button, [role=button], a, [role=link]') || el;
    el = closest(el, 'button, [role=button], [role=checkbox], [role=radio]') || el;
    const isControl = matches(el, 'a, button, option, optgroup, [role=link], [role=button], [role=checkbox], [role=radio]');
    if (mode !== 'follow-label' || isControl)
      return el;
    const label = closest(el, 'label');
    return label && label.control || el;
  }

  const clip = (text, max) => text.length > max ? text.slice(0, max - 1) + '\u2026' : text;
  const oneLine = text => text.replace(/[\u0000-\u001f\u007f-\u009f\u2028\u2029]+/g, ' ');

  // <tag attributes>text</tag>, short, and never with a value that was typed:
  // frameworks copy what the user types into the value attribute.
  function preview(node) {
    if (nodeType(node) !== Node.ELEMENT_NODE)
      return oneLine(clip(textContent(node) || '', 50));
    const tag = localName(node);
    const hidesText = isField(node) || isEditable(node);
    const attrs = [...attributes(node)]
        .filter(a => a.name !== 'style' && !(a.name === 'value' && isField(node)))
        .map(a => a.value ? ` ${a.name}="${clip(a.value, 100)}"` : ` ${a.name}`)
        .sort((a, b) => a.length - b.length);
    const open = `<${tag}${clip(attrs.join(''), 300)}`;
    if (/^(area|base|br|col|embed|hr|img|input|link|meta|source|track|wbr)$/.test(tag))
      return oneLine(open + '/>');
    const children = [...childNodes(node)];
    const onlyText = !hidesText && children.length <= 5 && children.every(c => nodeType(c) === Node.TEXT_NODE);
    const text = onlyText ? clip(textContent(node), 50) : children.length ? '\u2026' : '';
    return oneLine(`${open}>${text}</${tag}>`);
  }
  // Playwright's own messages use this method too.
  injected.previewNode = preview;

  // ------------------------------------------------------------- held elements
  // Go refers to an element by number between two calls. The list is short and
  // holds the elements weakly, so it does not keep old pages in memory.
  const held = new Map();
  // Another document starts elsewhere: a number of the old one must not name an element here.
  let lastID = Math.floor(Math.random() * 2 ** 48);
  function hold(el) {
    for (const [id, reference] of held) {
      const other = reference.deref();
      if (other === el)
        return id;
      if (!other || !isConnected(other))
        held.delete(id);
    }
    if (held.size >= 64)
      held.delete(held.keys().next().value);
    held.set(++lastID, new WeakRef(el));
    return lastID;
  }
  function heldElement(id) {
    const el = holding(id);
    return el && isConnected(el) ? el : null;
  }
  const holding = id => held.has(id) ? held.get(id).deref() : undefined;
  const detached = () => ({ status: 'detached', reason: 'the element was removed from the page' });

  // The element of a Frame that Go holds, which no other selector finds for sure.
  injected._engines.set('internal:owner', {
    queryAll: (root, id) => {
      const el = heldElement(+id);
      return el && (root === document || isInside(el, root)) ? [el] : [];
    },
  });

  // ------------------------------------------------------------------- polling
  // Where the scripts of the page are off, timers never fire, but the end of a signal does.
  const after = window.matchMedia('(scripting: none)').matches
    ? (ms, fn) => { AbortSignal.timeout(ms).onabort = () => fn(); }
    : (ms, fn) => builtins.setTimeout(fn, ms);
  const sleep = ms => new Promise(done => after(ms, done));
  // Animation frames stop in hidden and throttled frames, so a timer races them.
  // document.timeline goes on without a picture, so it does not tell frames apart.
  let drawn = 0; // the time of the last frame
  const frame = maxMs => new Promise(done => {
    builtins.requestAnimationFrame(time => done(drawn = time));
    after(maxMs, done);
  });
  // The pause grows with the cost of a look, so polling uses at most a sixth of
  // the main thread of a heavy page.
  const pauseAfter = cost => Math.min(500, 5 * cost);

  // The polls that run now, by the call number that Go gave them, and the last one
  // that ended: its answer can be on the way when Go gives up.
  const polls = new Map();
  let ended = null;

  // Calls step until it is done or the budget of the call is used. The first look
  // always runs. step returns {done, result, until, pause, blocked, isOpen}: until extends the
  // budget, pause sets the time to the next look, and blocked says that something in
  // the page must change first, which ends a call that yields. After isOpen comes another look,
  // whatever time is left: its result is not whole.
  async function poll(args, step) {
    const state = { call: args.call, stopped: false, result: null };
    polls.set(args.call, state);
    try {
      return await repeat(args, state, step);
    } finally {
      polls.delete(args.call);
      ended = state;
    }
  }

  async function repeat({ budgetMs, yield: yields, overlays }, state, step) {
    const deadline = now() + budgetMs;
    const watched = (overlays || []).map(({ id, selector, wait }) => ({ id, wait, parsed: injected.parseSelector(selector) }));
    for (;;) {
      const began = now();
      const look = watched.length && lookAtOverlays(watched) || await step();
      state.result = look.result;
      if (look.done || state.stopped || yields && look.blocked)
        return look.result;
      const left = Math.max(deadline, look.until || 0, look.isOpen ? now() + 100 : 0) - now();
      if (left <= 0)
        return look.result;
      const pause = look.pause === undefined ? Math.max(1, pauseAfter(now() - began)) : look.pause;
      if (pause > 16)
        await sleep(Math.min(pause, left));
      if (pause)
        await frame(Math.max(1, Math.min(100, left)));
      if (state.stopped)
        return look.result;
    }
  }

  // One that is on its way out counts last: another one may have to be closed first.
  function lookAtOverlays(watched) {
    const visible = watched.filter(({ parsed }) => injected.querySelectorAll(parsed, document).some(el => isElementVisible(el)));
    if (!visible.length)
      return null;
    const { id, wait } = visible.find(({ wait }) => !wait) || visible[0];
    return { done: !wait, result: { status: 'overlaid', id }, blocked: true };
  }

  // Go gave up on a call: nothing may change in the page after that. The answer is
  // what the last look has found.
  function abort(call) {
    if (guard && guard.call === call)
      disarm();
    const state = polls.get(call) || ended;
    if (!state || state.call !== call)
      return null;
    state.stopped = true;
    return state.result && state.result.status !== 'ok' ? state.result : null;
  }
  const done = result => ({ done: true, result });

  // ----------------------------------------------------------------- resolving
  // The text that a person reads together with that of the element, if it is short. Go finds a
  // secret in it of which the element has only a part.
  function textAround(el) {
    let around = '';
    for (let e = el, up = 0; e && up < 4; e = e.parentElement, up++) {
      const text = textContent(e);
      if (text.length > 2000)
        break;
      around = text;
    }
    return around;
  }

  function candidates(elements) {
    injected._evaluator.begin();
    try {
      return elements.slice(0, 10).map(el => ({
        selector: injected.generateSelectorSimple(el),
        preview: preview(el),
        note: isElementVisible(el) ? '' : 'hidden',
        around: textAround(el),
      }));
    } finally {
      injected._evaluator.end();
    }
  }

  // Looks up a query again and again, but not more often than its cost allows.
  // Between two lookups it returns the same element while that is attached.
  class Lookup {
    constructor(query) {
      this.query = query;
      this.parsed = query.id ? null : injected.parseSelector(query.selector);
      this.elements = [];
      this.due = -Infinity;
      this.isFresh = false;
      this.ambiguousSince = null;
      this.isPageAsked = false;
      const found = query.found && heldElement(query.found);
      if (found) {
        this.elements = [found];
        this.due = now() + 50; // enough for two frames
      }
    }

    refresh() {
      const began = now();
      this.elements = injected.querySelectorAll(this.parsed, document);
      this.isFresh = true;
      this.due = now() + pauseAfter(now() - began);
      if (!this.query.strict || this.elements.length < 2)
        this.ambiguousSince = null;
      else if (this.ambiguousSince === null) {
        this.ambiguousSince = now();
        this.isPageAsked = false;
      }
    }

    // Returns {el} or a look for poll that says why there is no element yet.
    next(fresh) {
      if (this.query.id) {
        const el = heldElement(this.query.id);
        this.elements = el ? [el] : [];
        return el ? { el } : done(detached());
      }
      const first = this.elements[0];
      if (fresh || now() >= this.due || first && !isConnected(first))
        this.refresh();
      const count = this.elements.length;
      if (!count)
        return { result: { status: 'missing', reason: 'no element matches', count }, pause: 16, blocked: true };
      if (this.ambiguousSince === null)
        return { el: this.elements[0] };
      const result = { status: 'ambiguous', reason: `${count} elements match`, count };
      if (now() < this.ambiguousSince + this.query.ambiguityMs)
        return { result, pause: 16, isOpen: true };
      // A machine that draws slowly may have run no timer of the page in all that time, and one of them
      // may take the old element away. The pause is a timer too, and comes after those.
      if (this.query.ambiguityMs && !this.isPageAsked) {
        this.isPageAsked = true;
        return { result, pause: 17, isOpen: true };
      }
      return done({ ...result, matches: candidates(this.elements) });
    }
  }

  // Runs act on the element of a query until act returns a finished look.
  function withElement(args, act) {
    const lookup = new Lookup(args);
    return poll(args, () => {
      const found = lookup.next(true);
      return found.el ? act(found.el, lookup) : { ...found, pause: found.pause > 16 ? found.pause : undefined }; // 16 is a frame
    });
  }

  // -------------------------------------------------------------------- states
  function whyHidden(el) {
    for (const e of selfAndAbove(el)) {
      const { display, visibility } = styleOf(e);
      const where = e === el ? '' : ` on ${preview(e)}`;
      if (display === 'none')
        return `hidden by display: none${where}`;
      if (e === el && visibility !== 'visible')
        return `hidden by visibility: ${visibility}`;
    }
    const { width, height } = boxOf(el);
    return width && height ? 'hidden' : `hidden: its size is ${Math.round(width)} x ${Math.round(height)}`;
  }

  function whyDisabled(control) {
    if (hasAttribute(control, 'disabled'))
      return 'disabled';
    for (const e of selfAndAbove(control)) {
      if (e !== control && (matches(e, 'fieldset[disabled], optgroup[disabled], [aria-disabled=true]')))
        return `disabled by ${preview(e)}`;
    }
    return 'disabled';
  }

  // A modal dialog makes everything outside it inert without any attribute.
  const isModal = dialog => matches(dialog, ':modal');
  function modalInFrontOf(el) {
    const modals = [...queryAll(document, 'dialog[open]')].filter(isModal);
    return modals.length && !modals.some(m => isInside(el, m)) ? modals[modals.length - 1] : null;
  }

  // Playwright calls a box in the mixed state unchecked, and nobody would then clear it.
  const isUnchecked = control => injected.elementState(control, 'indeterminate').received === 'unchecked';

  // Returns null, or what keeps the element from the wanted state. frame has
  // frameVisible and frameInert, which tell about the iframes around the document.
  function unmet(el, state, frame) {
    if (state === 'visible') {
      if (!frame.frameVisible)
        return { reason: 'inside a hidden iframe' };
      return isElementVisible(el) ? null : { reason: whyHidden(el) };
    }
    const control = retarget(el, 'follow-label');
    if (state === 'non-inert') {
      if (frame.frameInert)
        return frame.frameInert;
      for (const e of selfAndAbove(control)) {
        if (hasAttribute(e, 'inert'))
          return { reason: `inert because of ${preview(e)}` };
      }
      const modal = modalInFrontOf(control);
      return modal && { status: 'covered', cover: preview(modal), reason: `behind the open dialog ${preview(modal)}` };
    }
    // Playwright's helper calls element.matches, which a form can shadow.
    // A form is never disabled.
    if (isForm(control) && state === 'enabled')
      return null;
    if (state === 'unchecked')
      return isUnchecked(control) ? null : { reason: injected.elementState(control, 'indeterminate').received };
    const { matches: holds, received } = injected.elementState(control, state);
    if (holds)
      return null;
    if (received === 'disabled')
      return { reason: whyDisabled(control) };
    return { reason: received === 'readOnly' ? 'read only' : `not ${state}` };
  }

  function firstUnmet(el, states, frame) {
    for (const state of states) {
      const problem = state === 'stable' ? null : unmet(el, state, frame);
      if (problem)
        return { status: 'notready', ...problem, state };
    }
    return null;
  }

  // True when the element moves because of an animation that never ends, and no
  // other animation is still on its way to a final position.
  function movesForever(el) {
    let forever = false;
    for (const e of selfAndAbove(el)) {
      for (const animation of animationsOf(e)) {
        if (animation.playState !== 'running' || !animation.effect)
          continue;
        if (animation.effect.getComputedTiming().iterations !== Infinity)
          return false;
        forever = true;
      }
    }
    return forever;
  }

  // The running animations around the element, with their progress in milliseconds,
  // which is null before the first frame.
  function progressOf(el) {
    const progress = new Map();
    for (const e of selfAndAbove(el)) {
      for (const animation of animationsOf(e)) {
        // Scrolling drives this one, not time. Where nothing can scroll, it never goes on.
        if (animation.timeline && !(animation.timeline instanceof DocumentTimeline))
          continue;
        if (animation.playState === 'running')
          progress.set(animation, animation.pending ? null : animation.currentTime);
      }
    }
    return progress;
  }

  // An animation starts one or two frames after the page asked for it, and it stands
  // still where no frames are drawn. Only a box that stays the same while every
  // animation goes on for about a frame is at rest.
  const hasGoneOn = (progress, since) => [...progress].every(([animation, time]) =>
    time !== null && typeof since.get(animation) === 'number' && Math.abs(time - since.get(animation)) >= 8);

  // An endless animation must be watched for so many frames, about half a second,
  // before a click in the middle of it is safe. The page may still stop it. So must one
  // that never goes on, such as one with a rate of 0. A slow machine draws fewer frames
  // in that time.
  const settleFrames = 30;
  const settleTime = 500;
  const fewestFrames = 5;
  // A busy machine draws a frame every 150 ms. Without one for so long, the page has none.
  const noFrames = 400;
  const minOverlap = 8;
  // Compares the box of an element between looks.
  class Motion {
    constructor() {
      this.el = null;
      this.boxes = [];
      this.since = new Map();
      this.verdict = null;
      this.frame = 0;
      this.time = 0;
    }

    // Our own scrolling is not a move of the element.
    restart() {
      this.el = null;
    }

    // Returns {rest} when the element can be used: rest is null when it stands
    // still, or the area it never leaves when its animation is endless. Else it returns
    // {moving}, with until when it needs more frames. isFrozen: none came since the last look.
    look(el) {
      // Everything stands still between two looks at the same frame. Where no
      // frames are drawn, time has to do.
      const isFrozen = el === this.el && drawn === this.frame;
      if (isFrozen && now() - this.time < noFrames)
        return { ...this.verdict, isFrozen };
      if (el !== this.el)
        this.clear();
      this.verdict = this.compare(el, progressOf(el));
      this.el = el;
      this.frame = drawn;
      this.time = now();
      return { ...this.verdict, isFrozen };
    }

    compare(el, progress) {
      const box = boxOf(retarget(el, 'no-follow-label'));
      const last = this.boxes[this.boxes.length - 1];
      this.boxes.push(box);
      if (this.boxes.length > settleFrames)
        this.boxes.shift();
      const moved = last ? Math.max(...['left', 'top', 'width', 'height'].map(side => Math.abs(box[side] - last[side]))) : 0;
      const n = this.boxes.length;
      const isWatched = n >= settleFrames || n >= fewestFrames && now() - this.watched >= settleTime;
      if (last && moved === 0) {
        if (hasGoneOn(progress, this.since) || isWatched)
          return { rest: null };
        for (const [animation, time] of progress) {
          if (typeof this.since.get(animation) !== 'number')
            this.since.set(animation, time);
        }
        return { moving: 0, until: now() + noFrames };
      }
      this.since = progress; // when the box began to be where it is
      if (!last)
        return { moving: 0 };
      if (!movesForever(el)) {
        // Places on the way to a final position do not count.
        this.clear();
        this.boxes.push(box);
        return { moving: moved };
      }
      if (!isWatched)
        return { moving: moved, until: now() + noFrames };
      const rest = this.overlap();
      return rest ? { rest } : { moving: moved };
    }

    clear() {
      this.boxes = [];
      this.watched = now(); // the first box
    }

    overlap() {
      const left = Math.max(...this.boxes.map(b => b.left));
      const top = Math.max(...this.boxes.map(b => b.top));
      const right = Math.min(...this.boxes.map(b => b.right));
      const bottom = Math.min(...this.boxes.map(b => b.bottom));
      return right - left >= minOverlap && bottom - top >= minOverlap ? { left, top, right, bottom } : null;
    }
  }

  // ------------------------------------------------------------- where to click
  const area = box => (box.right - box.left) * (box.bottom - box.top);
  // What the device shows of this document. On a phone the page can be larger than the
  // screen, which then moves over it: that scrolls nothing.
  const viewport = () => {
    const screen = mobile && window.visualViewport;
    if (!screen)
      return { left: 0, top: 0, right: window.innerWidth, bottom: window.innerHeight };
    const { offsetLeft: left, offsetTop: top, width, height } = screen;
    return { left, top, right: left + width, bottom: top + height };
  };
  const inViewport = box => {
    const seen = viewport();
    return {
      left: Math.max(seen.left, box.left),
      top: Math.max(seen.top, box.top),
      right: Math.max(seen.left, Math.min(seen.right, box.right)),
      bottom: Math.max(seen.top, Math.min(seen.bottom, box.bottom)),
    };
  };
  const isUsable = box => box.right > box.left && box.bottom > box.top && area(box) > 0.99;
  const between = (box, fx, fy) => ({
    x: Math.trunc((box.left + (box.right - box.left) * fx) * 100) / 100,
    y: Math.trunc((box.top + (box.bottom - box.top) * fy) * 100) / 100,
  });

  // The children in the tree that is drawn.
  function drawnChildren(el) {
    const slotted = localName(el) === 'slot' ? el.assignedNodes({ flatten: true }) : [];
    return slotted.length ? slotted : childNodes(el.shadowRoot || el);
  }

  // The boxes that DOM.getContentQuads gives. getClientRects joins the texts and the
  // children of an inline element to one box for each line, and the middle of that can
  // be a link in a label. With inside, blocks are taken apart too, and the controls in
  // the target are left out.
  function* contentBoxes(el, inside) {
    let isEmpty = true;
    if (inside || isHTML(el) && ['inline', 'contents'].includes(styleOf(el).display)) {
      for (const child of drawnChildren(el)) {
        let boxes = [];
        if (nodeType(child) === Node.TEXT_NODE) {
          const range = document.createRange();
          range.selectNodeContents(child);
          boxes = range.getClientRects();
        } else if (nodeType(child) === Node.ELEMENT_NODE && !(inside && matches(child, controls))) {
          boxes = contentBoxes(child, inside);
        }
        for (const box of boxes) {
          isEmpty = isEmpty && !isUsable(box);
          yield box;
        }
      }
    }
    if (isEmpty)
      yield* boxesOf(el);
  }

  // Elements that take a click for themselves.
  const controls = 'a[href], button, input, select, textarea, summary, ' +
    ['button', 'link', 'checkbox', 'radio', 'switch', 'tab', 'option', 'menuitem', 'combobox'].map(role => `[role=${role}]`).join(', ');

  // The deepest element at a point. A shadow root also answers with elements around it.
  function hitAt(root, { x, y }) {
    let hit = isShadow(root) ? elementInShadow(root, x, y) : elementInDocument(root, x, y);
    for (let inner = hit; inner; ) {
      hit = inner;
      inner = hit.shadowRoot && elementInShadow(hit.shadowRoot, x, y);
      if (inner && rootOf(inner) !== hit.shadowRoot)
        break;
    }
    return hit;
  }

  // Another control inside the target that would get a click at the point.
  function controlAt(target, point) {
    for (const e of selfAndAbove(hitAt(rootOf(target), point))) {
      if (e === target)
        return null;
      if (matches(e, controls) && e !== target.control)
        return e;
    }
    return null;
  }

  // A rotated element does not fill its boxes, so their centre can miss it.
  function isTilted(el) {
    for (const e of selfAndAbove(el)) {
      const { transform, rotate } = styleOf(e);
      if (rotate !== 'none')
        return true;
      if (transform === 'none')
        continue;
      const m = new DOMMatrixReadOnly(transform);
      if (!m.is2D || m.b || m.c)
        return true;
    }
    return false;
  }

  // Points in the viewport of this frame, best first. A box of 1 x 1 is often a
  // label for screen readers, so it comes last.
  function pointsOf(el, position, rest) {
    if (position) {
      const box = boxOf(el);
      return [{ x: box.left + clientLeft(el) + position.x, y: box.top + clientTop(el) + position.y }];
    }
    let best = null;
    for (const box of rest ? [rest] : contentBoxes(el)) {
      const seen = inViewport(box);
      const isLabel = area(box) < 1.01;
      if (isUsable(seen) && (!isLabel || !best))
        best = seen;
      if (best && !isLabel)
        break;
    }
    if (!best)
      return [];
    const points = [between(best, 0.5, 0.5)];
    if (isTilted(el)) {
      for (const fy of [0.5, 0.3, 0.7, 0.1, 0.9]) {
        for (const fx of [0.5, 0.3, 0.7, 0.1, 0.9])
          points.push(between(best, fx, fy));
      }
    }
    return points;
  }

  function withoutPointerEvents(el) {
    let source = null;
    for (const e of selfAndAbove(el)) {
      if (styleOf(e).pointerEvents !== 'none')
        break;
      source = e;
    }
    return source;
  }

  // The topmost element at a point of a document or a shadow root.
  function topIn(root, { x, y }) {
    const [single, first] = isShadow(root)
      ? [elementInShadow(root, x, y), elementsInShadow(root, x, y)[0]]
      : [elementInDocument(root, x, y), elementsInDocument(root, x, y)[0]];
    // elementsFromPoint leaves out an innermost element with display: contents.
    const parent = single && (parentElement(single) || shadowHost(single));
    return parent && parent === first && styleOf(single).display === 'contents' ? single : first;
  }

  // Describes what covers the target at the point, or returns null when the target gets a
  // click there. Adapted from Playwright's InjectedScript.expectHitTarget, which goes round
  // for ever in a form with a field named parentNode.
  function coverAt(target, point) {
    const roots = [];
    for (let root = rootOf(target); ; root = rootOf(root.host)) {
      if (isShadow(root) || nodeType(root) === Node.DOCUMENT_NODE)
        roots.push(root);
      if (!isShadow(root))
        break;
    }
    // In each root, the host of the next one has to be on top.
    let hit = null;
    for (let i = roots.length - 1; i >= 0; i--) {
      const top = topIn(roots[i], point);
      if (!top)
        break;
      hit = top;
      if (i && top !== roots[i - 1].host)
        break;
    }
    const covers = [...selfAndAbove(hit)];
    if (covers.includes(target))
      return null;
    const cover = preview(covers[0] || rootElementOf(document));
    // The largest part of the page around the cover that is not around the target too.
    for (const e of selfAndAbove(target)) {
      const shared = covers.indexOf(e);
      if (shared > 1)
        return `${cover} from ${preview(covers[shared - 1])} subtree`;
      if (shared >= 0)
        break;
    }
    return cover;
  }

  // Returns null when a click at the point reaches the target or something in it.
  function missAt(target, point) {
    const cover = coverAt(target, point);
    if (!cover)
      return null;
    const source = withoutPointerEvents(target);
    if (source)
      return { cover: preview(source), reason: `not clickable: pointer-events is none on ${preview(source)}` };
    return { cover, reason: `covered by ${cover}` };
  }

  const alignments = ['center', 'end', 'start'];
  let rests = 0;
  const align = (el, block) => scrollIntoView(el, { behavior: 'instant', block, inline: block });
  const contains = (box, { x, y }) => x >= box.left && x <= box.right && y >= box.top && y <= box.bottom;

  // Brings one point of an element that is larger than its scroll area into view.
  function reveal(el, position) {
    for (const e of selfAndAbove(el)) {
      if (e === el)
        continue;
      const [point] = pointsOf(el, position);
      const box = e === document.scrollingElement ? viewport() : boxOf(e);
      if (!contains(box, point))
        scrollBy(e, { left: point.x - (box.left + box.right) / 2, top: point.y - (box.top + box.bottom) / 2, behavior: 'instant' });
    }
  }

  // A click on a label must not follow a link in it. Returns nothing for an element
  // that has only controls in it: its middle is as good as any other point.
  function besideControls(el, target) {
    let left = 50; // looks: a table can hold thousands of texts
    for (const box of contentBoxes(el, true)) {
      const seen = inViewport(box);
      const point = between(seen, 0.5, 0.5);
      if (isUsable(seen) && !missAt(target, point) && !controlAt(target, point))
        return point;
      if (--left === 0)
        return null;
    }
    return null;
  }

  // Finds a point that would hit the element now, scrolling when it has to.
  // All alignments are tried in one task: nothing is drawn in between.
  function aimAt(el, aim, rest, mayScroll) {
    const target = retarget(el, 'button-link');
    let miss = { status: 'notready', state: 'in viewport', reason: 'outside of the viewport' };
    const avoidsControls = !aim.position && guards.includes(aim.guard);
    const attempt = () => {
      for (const point of pointsOf(el, aim.position, rest)) {
        if (!contains(viewport(), point))
          continue;
        const hit = aim.guard ? missAt(target, point) : null;
        if (!hit)
          return avoidsControls && controlAt(target, point) && besideControls(el, target) || point;
        miss = { status: 'covered', ...hit, point: miss.point || point };
      }
      return null;
    };
    let point = attempt();
    if (point || !mayScroll)
      return { point, miss };
    for (const block of alignments) {
      align(el, block);
      if (aim.position)
        reveal(el, aim.position);
      rest = null;
      point = attempt();
      if (point)
        return { point, miss, scrolled: true };
    }
    // The page sees only this last position. Another one each time gives a header
    // that reacts to scrolling the chance to go away.
    align(el, alignments[rests++ % alignments.length]);
    return { point: null, miss, scrolled: true };
  }

  // Whether the top page shows the element. Only an IntersectionObserver knows
  // that from inside an iframe, also across processes.
  function shownInPage(el) {
    return new Promise(answer => {
      const observer = new IntersectionObserver(entries => {
        observer.disconnect();
        const { intersectionRatio, intersectionRect, boundingClientRect } = entries[entries.length - 1];
        const x = (boundingClientRect.left + boundingClientRect.right) / 2;
        const y = (boundingClientRect.top + boundingClientRect.bottom) / 2;
        const shown = intersectionRect;
        answer(intersectionRatio > 0.99 ||
          intersectionRatio > 0 && x > shown.left && x < shown.right && y > shown.top && y < shown.bottom);
      });
      observer.observe(el);
      after(200, () => {
        observer.disconnect();
        answer(false);
      });
    });
  }

  // --------------------------------------------------------------- click guard
  const pressEvents = ['pointerdown', 'mousedown', 'pointerup', 'mouseup', 'click', 'auxclick', 'dblclick', 'contextmenu'];
  const clickEvents = ['click', 'auxclick', 'contextmenu'];
  const touchEvents = ['touchstart', 'touchend', 'touchcancel'];
  const guards = ['mouse', 'touch', 'hover'];
  let guard = null;
  let lastGuard = 0;

  // From the window, an event does not show the inside of a closed shadow root:
  // there the outermost closed host stands for the target.
  function visibleFromWindow(target) {
    let seen = target;
    for (let root = rootOf(target); isShadow(root); root = rootOf(root.host)) {
      if (root.mode === 'closed')
        seen = root.host;
    }
    return seen;
  }
  const reaches = (event, target) => event.composedPath().includes(visibleFromWindow(target));

  // A layout change can fall between the choice of the event's target and this
  // listener. So the point and the event itself must both agree. A list that uses its
  // rows again shows other data in the same element, so the locator must agree too.
  // A button that was disabled since the look gets pointerdown, but no click.
  function judge(event, { target, wasDisabled, mayHitControl, found }) {
    if (!isConnected(target))
      return { reason: 'the element was removed when the pointer moved onto it' };
    if (!wasDisabled && matches(target, ':disabled'))
      return { reason: 'the element was disabled before the press arrived' };
    const point = { x: event.clientX, y: event.clientY };
    const miss = missAt(target, point);
    if (miss)
      return miss;
    const other = mayHitControl ? null : controlAt(target, point);
    if (other || !reaches(event, target)) {
      const cover = preview(other || event.composedPath()[0]);
      return { cover, reason: `the element moved away and ${cover} got the press` };
    }
    return found === undefined ? whyLost(guard) : found;
  }
  // Returns null when the locator still finds the element of a guard. When nothing in
  // the document changed, only a :hover style hides from the locator what it looks for,
  // so there is no need to search.
  function whyLost({ parsed, el, changes }) {
    changes.seen = changes.observer.takeRecords().length > 0 || changes.seen;
    if (!parsed || !changes.seen && !isShadow(rootOf(el)))
      return null;
    if (injected.querySelectorAll(parsed, document).includes(el))
      return null;
    return { stale: true, reason: 'the element changed and the locator does not find it any more' };
  }

  function watchChanges() {
    const changes = { seen: false, observer: new MutationObserver(() => changes.seen = true) };
    changes.observer.observe(document, { subtree: true, childList: true, characterData: true, attributes: true });
    return changes;
  }

  // The mouse on its way can make the page leave. What comes then may reach this document
  // when nobody hears it any more, so the page gets no press from here on, and Go hears why.
  // A page that stays all the same, as for a download, gets the press at the third try.
  let departures = 0;
  window.navigation?.addEventListener('navigate', ({ destination, downloadRequest }) => {
    if (!guard || guard.events.length || destination.sameDocument || downloadRequest !== null || ++departures > 2)
      return;
    guard.leaves = true;
    relay.tell('leaves');
  });

  const framed = 'iframe, frame, object, embed, fencedframe';
  function arm(el, { guard: kind, trial, position, hovered }, point, args, parsed) {
    disarm();
    const target = retarget(el, 'button-link');
    const hit = hitAt(rootOf(target), point);
    guard = {
      id: ++lastGuard,
      call: args.call,
      el,
      position,
      target,
      wasDisabled: matches(target, ':disabled'), // a drag can start on such an element
      parsed, // null: the element was given by its number
      // The page changes the element when the mouse comes, so the locator is asked before.
      // Hover itself wants that change.
      changesOnHover: kind === 'hover' || hovered === hold(el),
      found: undefined, // the answer of whyLost at the move
      changes: watchChanges(),
      mayHitControl: !!position || !!controlAt(target, point), // there was no better point
      framed: !!hit && matches(hit, framed), // its events go to another document
      types: kind === 'hover' ? ['mousemove'] : kind === 'touch' ? [...touchEvents, 'mousemove', ...pressEvents] : pressEvents,
      isTouch: kind === 'touch',
      touches: [], // the touch events that came
      follows: false, // the mouse events and the click that the browser makes of a tap have begun
      onFollow: null, // called then
      trial,
      miss: null,
      swallowed: false,
      arrived: false,
      clicked: false,
      last: null, // the last click event
      leaves: false, // the page began to leave before the press
      down: false, // the button, as far as events tell
      strayed: false, // the element moved away from the release, which is hidden
      finishing: false, // the page has seen the press of this gesture
      pointerOnly: false, // the page cancelled the mouse events
      count: 0, // all events. The list below names the first ones
      told: 0, // how many of them the last verdict was about
      events: [],
    };
    relay.listen();
    relay.handler = watch;
    return guard.id;
  }

  // The first trusted event decides. Later ones may fail the same test on a page
  // that works: a menu opens on pointerdown, a button removes itself.
  function watch(event) {
    if (!guard || !event.isTrusted)
      return;
    const { type } = event;
    if ((type === 'pointerout' || type === 'pointerover') && guard.changesOnHover && guard.found === undefined)
      guard.found = whyLost(guard);
    if (!guard.types.includes(type))
      return;
    // A dialog can take the press and leave the release. The page must not see half of it.
    if (!guard.events.length && ['pointerup', 'mouseup', 'touchend', 'touchcancel'].includes(type)) {
      hide(event, true);
      return;
    }
    // A touch begins with pointerdown, except when the browser holds an earlier finger, see free.
    if (!guard.events.length && type === 'touchstart')
      guard.miss = { stuck: true, reason: 'the browser still holds the finger of an earlier tap, whose document has left' };
    const follows = guard.isTouch && !type.startsWith('pointer') && !touchEvents.includes(type);
    if (follows && (!guard.events.length || guard.down))
      return; // a move of the mouse before the tap
    if (!guard.events.length) {
      guard.miss = guard.leaves ? { reason: 'the page began to leave before the press' } : guard.miss || judge(event, guard);
      if (guard.miss)
        relay.tell('miss');
    }
    const seen = guard.events.includes(type);
    guard.count++;
    if (type === 'pointerdown' || type === 'pointerup')
      guard.down = type === 'pointerdown';
    if (guard.events.length < 32)
      guard.events.push(type);
    if (guard.miss || guard.trial) {
      guard.swallowed = true;
      hide(event, true);
      return;
    }
    if (type === 'pointerdown') {
      guard.follows = false;
      if (!guard.strayed)
        guard.finishing = false;
    }
    if (guard.finishing && (guard.isTouch ? !follows : ['pointerdown', 'mousedown', 'contextmenu'].includes(type)) && seen) {
      // Cancelled, pointerdown would also cancel the mouse events that follow it, and a
      // touch event the click.
      hide(event, type === 'pointerdown' ? guard.pointerOnly : !guard.isTouch);
      return;
    }
    if (touchEvents.includes(type))
      guard.touches.push(event);
    if (guard.isTouch ? follows && !guard.follows : type === 'pointerup')
      guard.strayed = strays(event);
    if (follows && !guard.follows) {
      guard.follows = true;
      guard.onFollow?.();
    }
    if (guard.strayed) {
      hide(event, true);
      return;
    }
    if (!reaches(event, guard.target))
      return;
    if (type === 'pointerdown' || !guard.arrived)
      relay.tell('press');
    guard.arrived = true;
    if (clickEvents.includes(type))
      guard.clicked = true;
    if (type === 'click' || type === 'auxclick') {
      guard.last = event;
      relay.tell('click');
    }
  }

  function hide(event, cancel) {
    if (cancel)
      event.preventDefault();
    event.stopPropagation();
    event.stopImmediatePropagation();
  }

  // The element can move while the button is down: a row is added above it, or a
  // field that lost the focus shows a message. The release then falls on something
  // else, and the browser sends no click. Such a release is hidden from the page,
  // and finish makes good for it. An element that is covered did not move: a menu
  // that opens on the press covers its own trigger, and wants the release.
  function strays(event) {
    const { el, target, position, arrived } = guard;
    if (!arrived || !isConnected(target) || !missAt(target, { x: event.clientX, y: event.clientY }))
      return false;
    return !!aimAt(el, { position, guard: 'mouse' }, null, false).point;
  }

  // Prepares for a second press and release at the returned point. The page sees
  // only its release and click, because it has the press already.
  function finish({ guard: id }) {
    if (!guard || guard.id !== id || !guard.strayed)
      return { status: 'missing', reason: 'nothing to finish' };
    const { el, target, position } = guard;
    if (!isConnected(target))
      return { status: 'detached', reason: 'the page removed the element while the button was down' };
    const { point, miss } = aimAt(el, { position, guard: 'mouse' }, null, false);
    if (!point)
      return miss;
    guard.pointerOnly = !guard.events.includes('mousedown');
    guard.finishing = true;
    return { status: 'ok', point };
  }

  // Whether a click on a link starts a download that the browser announces later.
  function downloads(event, target) {
    const link = event && !event.defaultPrevented && closest(target, 'a[download][href]');
    // For another origin, the browser opens the address instead.
    return !!link && (link.protocol === 'data:' || link.origin === window.location.origin);
  }

  // The browser makes the mouse events and the click of a tap when the page has let the touch
  // pass, and sends them after its answer to the tap. They have always been here by then, but
  // nothing promises it. Without them, such as for a touch that an iframe got, the wait ends.
  const clickLimit = 500;
  const isDeclined = () => guard.touches.some(event => event.defaultPrevented);
  async function stop(args) {
    if (guard && guard.isTouch && !args.drop && guard.arrived && !guard.follows && !isDeclined()) {
      await new Promise(done => {
        guard.onFollow = () => after(0, done); // the click is in the same task
        after(clickLimit, done);
      });
    }
    return verdict(args);
  }

  // The guard of a gesture that strayed stays, for finish, and so does one that has
  // seen nothing or no release, for another one.
  function verdict({ guard: id, keep, drop }) {
    if (!guard || guard.id !== id)
      return { status: 'missing', reason: 'the guard is gone' };
    const { swallowed, arrived, clicked, strayed, isTouch, miss, count, events, target, framed, last } = guard;
    const silent = count === guard.told;
    const held = guard.down && !isTouch;
    const declined = isDeclined();
    guard.told = count;
    if (drop || !keep && !strayed && !silent && !held)
      disarm();
    return {
      status: 'ok', swallowed, arrived, clicked, declined, strayed, silent, held, events, framed,
      disabled: matches(target, ':disabled'),
      missed: !!miss,
      stale: !!miss && !!miss.stale,
      stuck: !!miss && !!miss.stuck,
      attached: isConnected(target),
      downloads: downloads(last, target),
      cover: miss && miss.cover || '',
      reason: miss ? miss.reason : '',
    };
  }

  // When the document of an iframe leaves while a finger is on it, the browser never lets go
  // of that finger: each later tap in the page has touch events and no pointer events. Only a
  // finger that begins to scroll makes it forget them all. This gives such a finger something
  // to scroll that is not of the page, and hides it.
  // The swipe goes on by itself for a moment, and a touch that comes then only stops it: it gets
  // no click. So the end waits for that.
  let scroller = null;
  let swiped = null; // resolves when the scroller stands still again
  async function free({ on }) {
    if (scroller && !on)
      await Promise.race([swiped, new Promise(done => after(1000, done))]);
    if (scroller)
      scroller.remove();
    scroller = null;
    relay.freeing = on;
    if (!on)
      return { status: 'ok' };
    const host = scroller = document.createElement('div');
    const pane = document.createElement('div');
    const content = document.createElement('div');
    const cover = 'position:fixed;inset:0;margin:0;border:0;padding:0;width:100vw;height:100vh;max-width:none;max-height:none;opacity:0;touch-action:auto;';
    host.style.cssText = cover;
    pane.style.cssText = cover + 'overflow:scroll;overscroll-behavior:none';
    content.style.cssText = 'height:calc(100vh + 100px)'; // the end is near
    swiped = new Promise(done => pane.addEventListener('scrollend', done, { once: true }));
    host.popover = 'manual'; // over everything
    host.attachShadow({ mode: 'closed' }).append(pane); // the page hears no scroll event from there
    pane.append(content);
    const modals = document.querySelectorAll('dialog:modal');
    (modals[modals.length - 1] || document.documentElement).append(host); // what is outside of a modal gets no touch
    host.showPopover();
    after(3000, () => scroller === host && free({ on: false })); // when nobody comes back
    await new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)));
    return { status: 'ok' };
  }

  // Says whether the press that came when no guard was here hit what the selector finds.
  function stray({ selector }) {
    const path = (relay.stray || []).map(node => node.deref());
    const hit = injected.querySelectorAll(injected.parseSelector(selector), document).some(el => path.includes(visibleFromWindow(retarget(el, 'button-link'))));
    return { status: hit ? 'ok' : 'covered', reason: `${path[0] ? preview(path[0]) : 'an element that is gone'} got the press` };
  }

  // -------------------------------------------------------------------- target
  function target(args) {
    const { aim } = args;
    const states = args.states || [];
    const lookup = new Lookup(args);
    const motion = new Motion();
    const inIframe = window.parent !== window;
    let scrollDue = 0;
    let hasScrolled = false;
    let shown = null;
    let shownTries = 0;
    // The answer of shownInPage takes a frame, and so does the look whether the element
    // moves: ask during that one. What happened to the page around it since then, the hit
    // test in that page finds out.
    let view = null;
    const askView = el => {
      if (!view || view.el !== el || now() - view.at > 100)
        view = { el, at: now(), answer: shownInPage(el) };
      return view.answer;
    };

    const look = async fresh => {
      const found = lookup.next(fresh);
      if (!found.el)
        return found;
      const { el } = found;
      const id = hold(el);
      const pending = (problem, pause, until) => ({ result: { ...problem, id, count: lookup.elements.length }, pause, until });
      const blocked = problem => ({ ...pending(problem), blocked: true });

      const seen = states.includes('stable') ? motion.look(el) : {};
      const { moving, rest = null } = seen;
      const mustShow = inIframe && aim && aim.scroll === 'auto' && shown !== el && shownTries < 10;
      const problem = firstUnmet(el, states, args);
      if (problem)
        return blocked(problem);
      // An iframe of another site draws no frames while it is out of view. Scroll first.
      if (moving !== undefined && !(seen.isFrozen && mustShow)) {
        if (mustShow)
          askView(el);
        const reason = moving ? `moving, ${Math.max(1, Math.round(moving))} px since the last frame` : 'not seen at rest yet';
        return pending({ status: 'notready', state: 'stable', reason }, 1, seen.until);
      }
      if (!aim)
        return done({ status: 'ok', id, count: lookup.elements.length });

      if (mustShow) {
        const isShown = await askView(el);
        view = null;
        if (isShown) {
          shown = el;
          return pending({ status: 'notready', state: 'in viewport', reason: '' }, 0);
        } else {
          if (isConnected(el) && shownTries % 5 === 0) {
            align(el, 'center');
            hasScrolled = true;
            motion.restart();
          }
          shownTries++;
        }
        return pending({ status: 'notready', state: 'in viewport', reason: 'outside of the viewport' }, 0);
      }

      const mayScroll = aim.scroll === 'auto' && now() >= scrollDue;
      const { point, miss, scrolled } = aimAt(el, aim, rest, mayScroll);
      if (scrolled) {
        hasScrolled = true;
        motion.restart();
        scrollDue = now() + 500;
      }
      if (!point)
        return blocked(miss);
      const armed = guards.includes(aim.guard) ? arm(el, aim, point, args, lookup.parsed) : 0;
      return done({ status: 'ok', id, count: lookup.elements.length, point, guard: armed, moving: !!rest, scrolled: hasScrolled });
    };

    return poll(args, async () => {
      lookup.isFresh = !!args.id;
      const first = await look(false);
      // The element may stop matching while it settles, so ask once more in the
      // same task in which the guard is armed.
      if (!first.done || first.result.status !== 'ok' || lookup.isFresh)
        return first;
      const confirmed = lookup.next(true);
      if (confirmed.el && hold(confirmed.el) === first.result.id)
        return first;
      disarm();
      return confirmed.el ? { result: { status: 'notready', state: 'stable', reason: 'replaced by another element' }, pause: 1 } : confirmed;
    });
  }

  function disarm() {
    if (guard)
      guard.changes.observer.disconnect();
    guard = null;
    relay.handler = null;
  }

  // ------------------------------------------------------------------- scripts
  // How many milliseconds the scripts of the document still get to add listeners: grace
  // after the document, and every script in it, is ready. Two limits hold for documents
  // that never get ready.
  function hydrationLeft(grace) {
    const scripts = [...queryAll(document, 'script')].filter(s => isHTML(s) && (!s.type || /module|javascript|ecmascript/i.test(s.type)));
    if (!scripts.length)
      return 0;
    const time = performance.now();
    const nav = performance.getEntriesByType('navigation')[0] || {};
    const complete = readyStateOf(document) === 'complete';
    let ready = (complete ? nav.loadEventEnd : nav.domContentLoadedEventEnd) || 0;
    const last = complete ? ready + 3 * grace : (nav.responseStart || 0) + 10 * grace;
    if (time >= last)
      return 0;
    if (!ready && !complete)
      return grace;
    for (const { src } of scripts) {
      if (!/^https?:/.test(src))
        continue;
      const loads = performance.getEntriesByName(src, 'resource');
      if (!loads.length)
        return Math.min(grace, last - time);
      ready = Math.max(ready, loads[loads.length - 1].responseEnd);
    }
    return Math.max(0, Math.min(ready + grace, last) - time);
  }

  // Finds the element, and says what an input to it has to wait for. A press of the mouse
  // can begin at a link that fills the element, as in a list of results, and needs no
  // script then. Another control in it says nothing about the listeners of the element.
  async function scripts(args) {
    const found = await target(args);
    if (found.status !== 'ok')
      return found;
    const el = heldElement(found.id);
    if (!el)
      return detached();
    const { point } = args.press ? aimAt(el, args.press, null, false) : {};
    const from = point && controlAt(retarget(el, 'button-link'), point) || el;
    const works = from === bodyOf(document) || from === rootElementOf(document) ||
        !!closest(from, 'summary, a[href]:not([href^="#"], [href^="javascript:" i])');
    return { ...found, works, leftMs: hydrationLeft(args.graceMs) };
  }

  // --------------------------------------------------------------------- focus
  const activeIn = root => isShadow(root) ? activeInShadow(root) : activeInDocument(root);

  function editingHost(el) {
    let host = el;
    while (isEditable(host) && parentElement(host) && isEditable(parentElement(host)))
      host = parentElement(host);
    return host;
  }

  // True when keys and text go to the element. Climbing from the element also
  // works inside closed shadow roots.
  function holdsFocus(el) {
    if (!isConnected(el))
      return false;
    let node = editingHost(el);
    for (;;) {
      const root = rootOf(node);
      if (activeIn(root) !== node)
        return false;
      if (!isShadow(root))
        return nodeType(root) === Node.DOCUMENT_NODE && root.hasFocus();
      node = root.host;
    }
  }

  function deepActive() {
    let active = activeInDocument(document);
    while (active && active.shadowRoot && activeInShadow(active.shadowRoot))
      active = activeInShadow(active.shadowRoot);
    return active;
  }
  const describeActive = () => {
    const active = deepActive();
    return active ? preview(active) : '';
  };

  function focusProblem(el, args) {
    const problem = unmet(el, 'non-inert', args);
    const why = problem ? problem.reason : document.hasFocus() ? `the focus stays on ${describeActive()}` : 'the page does not have the focus';
    const state = problem || isFocusable(el) ? 'focused' : 'focusable';
    return { status: 'notready', state, reason: `cannot take the focus: ${why}`, active: describeActive() };
  }
  const isFocusable = el => hasAttribute(el, 'tabindex') || isEditable(el) || tabIndex(el) >= 0 && !matches(el, 'a:not([href])');
  // Keys then reach only the listeners of the document.
  function noFieldHasFocus() {
    const active = deepActive();
    return document.hasFocus() && (!active || active === bodyOf(document) || active === document.documentElement) && !(active && isEditable(active));
  }

  // A page answers an event in microtasks, or in a timer that these set: a dialog takes
  // the focus back, a framework draws the field again. The first timer comes after the
  // microtasks, the second after the timers of the page. Only then the focus counts.
  async function settled() {
    await sleep(0);
    await sleep(0);
  }

  function moveCaretToEnd(el) {
    if (isField(el)) {
      try {
        el.setSelectionRange(el.value.length, el.value.length);
      } catch {
        // Number and email inputs have no caret position.
      }
      return;
    }
    if (!isEditable(el))
      return;
    const selection = window.getSelection();
    selection.selectAllChildren(el);
    selection.collapseToEnd();
  }

  // What gets the next key of a text that is typed key by key.
  let typing = null;

  // A form that saves when the focus leaves a field can lock the next one for that time, and
  // the keys would be lost. A date field that locks itself when it gets the focus takes them.
  // Nothing tells the two apart when a framework draws the lock later, so its time is limited.
  const isReadOnly = control => isField(control) && !!control.readOnly;
  let lock = { control: null, until: 0 };
  const isLocked = control => lock.control === control && isReadOnly(control) && now() < lock.until;

  // Moves the focus, and notes a lock.
  async function moveFocus(control, move) {
    const had = holdsFocus(control);
    const before = isReadOnly(control);
    const left = !noFieldHasFocus();
    let locked = before;
    const look = () => locked = isReadOnly(control); // before the functions of the page
    window.addEventListener('focus', look, true);
    move();
    window.removeEventListener('focus', look, true);
    const byItself = !locked && isReadOnly(control);
    if (!had)
      await settled();
    if (had ? lock.control !== control : true)
      lock = { control, until: byItself || !before && !left ? 0 : !before && locked ? Infinity : now() + 1000 };
  }

  async function focusLook(el, args) {
    const control = retarget(el, 'follow-label');
    relay.text = null;
    const within = () => args.allowWithin && deepActive() && isInside(deepActive(), el);
    const had = holdsFocus(el);
    await moveFocus(control, () => {
      injected.focusNode(el, args.caret === 'start');
      if (control !== el && !holdsFocus(el) && !holdsFocus(control))
        injected.focusNode(control, args.caret === 'start');
    });
    if (!isConnected(el))
      return { result: detached(), pause: 1 };
    const problem = args.frameInert || !holdsFocus(el) && !holdsFocus(control) && !within() ? focusProblem(control, args) : null;
    if (problem && !(args.allowNowhere && problem.state === 'focusable' && noFieldHasFocus()))
      return { result: { ...problem, id: hold(el) }, pause: 100, blocked: true };
    if (args.types && isLocked(control))
      return { result: { status: 'notready', state: 'editable', reason: 'read only since the focus left another field', id: hold(el) }, blocked: true };
    if (args.caret === 'end' && !had)
      moveCaretToEnd(control);
    typing = deepActive();
    return done({ status: 'ok', id: hold(el), focused: true });
  }

  // The element of an earlier answer, or the one that the page drew in its place.
  function heldOrDrawnAgain({ id, selector }) {
    const el = heldElement(id);
    if (el || !selector)
      return el;
    const found = injected.querySelectorAll(injected.parseSelector(selector), document);
    return found.length === 1 ? found[0] : null;
  }

  // A code of six digits often has six fields, and each hands the focus on.
  function holdsOneCharacter(el) {
    const { width, height } = boxOf(el);
    return localName(el) === 'input' && (el.maxLength === 1 || el.value.length <= 1 && width > 0 && width <= 2 * height);
  }
  // Not to a longer field: the rest of a text that is too long would land there.
  const handedOver = (from, to) => !!from && !!to && holdsOneCharacter(from) && holdsOneCharacter(to);

  // Tells whether the next key goes where the text belongs. lost means that it would
  // reach no element at all.
  async function focused(args) {
    // After a key, Chromium holds timers back until the next picture, so this takes
    // 16 ms. It has to be when the focus may move between any two keys.
    if (args.settle || args.secret || typing && holdsOneCharacter(typing))
      await settled();
    const active = deepActive();
    const el = heldOrDrawnAgain(args);
    const holds = !!el && (holdsFocus(el) || holdsFocus(retarget(el, 'follow-label')) || !args.secret && !!active && isInside(active, el));
    const stays = document.hasFocus() && (holds || active === typing || handedOver(typing, active));
    if (stays)
      typing = active;
    return { status: 'ok', focused: stays, active: describeActive(), lost: noFieldHasFocus() };
  }

  // ---------------------------------------------------------------------- fill
  const assignedTypes = ['color', 'date', 'time', 'datetime-local', 'month', 'range', 'week'];

  // Chromium turns a bad value into an empty or a default one without a word.
  function checkAssignable(input, value) {
    const probe = input.cloneNode(false);
    probe.value = value;
    const rejected = input.type === 'color' ? probe.value.toLowerCase() !== value.toLowerCase()
      : input.type === 'range' ? !value || Number(probe.value) !== Number(value)
      : value && !probe.value;
    if (rejected) {
      const nearest = input.type === 'range' && value && !isNaN(Number(value)) ? `, the nearest is ${probe.value}` : '';
      throw new Error(`the input of type "${input.type}" does not accept this value${nearest}`);
    }
  }

  // The field of the last Fill and its text before. The page may take the field away.
  let filling = null;

  const currentText = control => isField(control) ? control.value : innerText(control);

  // An input event shows the field before the page changes it. Only then a prefix that
  // the page puts back, such as +1 or $, differs from old text that was not replaced.
  function sawInput(event) {
    if (event.isTrusted && filling && filling.stayed === undefined && reaches(event, filling.control))
      filling.stayed = oldStays(currentText(filling.control), filling.wanted, filling.old);
  }

  // The page can give the field another name before the text arrives. The text then belongs to
  // another field, so the page does not see it, and Go fills again.
  function watchName(el, parsed) {
    const { control } = filling;
    const changes = watchChanges();
    const armed = now();
    relay.text = event => {
      relay.text = null;
      filling.renamed = now() - armed < 2000 && reaches(event, control) && !!whyLost({ parsed, el, changes });
      changes.observer.disconnect();
      if (filling.renamed)
        hide(event, true);
      return filling.renamed;
    };
  }

  const hasLetters = text => /\p{L}/u.test(text);
  const bare = text => text.replace(/[^\p{L}\p{N}]/gu, '').toLowerCase();

  // Whether the page can have made a text from the wanted one. A field that had this
  // text before took the wanted one, or it put its old text back: nothing else tells.
  function isFormOf(text, wanted, control) {
    if (!wanted.trim())
      return !/[\p{L}1-9]/u.test(text); // an empty mask, or 0.00
    if (control.maxLength > 0 && text === wanted.slice(0, control.maxLength))
      return true;
    // A prefix of the page: +1 of a phone number, https:// of an address.
    const extra = bare(text).slice(0, -bare(wanted).length);
    const isPrefix = text.startsWith('+') ? /^\d{1,3}$/.test(extra) : text.toLowerCase().startsWith(extra + '://');
    if (isPrefix && bare(text) === extra + bare(wanted))
      return true;
    const isSame = bare(text) !== '' && bare(text) === bare(wanted);
    if (hasLetters(text) || hasLetters(wanted))
      return isSame;
    const isNegative = t => /^\D*-/.test(t);
    const number = t => Number(t.replace(/[^\d.-]/g, '') || NaN);
    return isSame && isNegative(text) === isNegative(wanted) || number(text) === number(wanted);
  }

  // Whether the wanted text went into the old one instead of replacing it, or Clear left
  // a part of the old one.
  function oldStays(text, wanted, old) {
    [text, wanted, old] = [text, wanted, old].map(bare);
    if (!wanted)
      return text !== '' && old.includes(text);
    if (!old || text.length !== wanted.length + old.length)
      return false;
    for (let i = 0; i <= old.length; i++) {
      if (text === old.slice(0, i) + wanted + old.slice(i))
        return true;
    }
    return false;
  }

  // What became of the wanted text: exact, changed (the page made another form of it),
  // empty, old (the text from before, or what Clear left of it) or joined (both texts).
  function keeps(control, { old, wanted, stayed }) {
    const isInput = localName(control) === 'input';
    const tidy = text => {
      if (isInput)
        text = text.replace(/[\r\n]/g, '');
      if (isInput && !['text', 'search', 'password', 'tel'].includes(control.type))
        text = text.trim();
      return isField(control) ? text.replace(/\r\n?/g, '\n') : normalizeWhiteSpace(text);
    };
    const have = tidy(currentText(control));
    if (have === tidy(wanted) || control.type === 'color' && have.toLowerCase() === tidy(wanted).toLowerCase())
      return 'exact';
    if (!have)
      return 'empty';
    if (isFormOf(have, tidy(wanted), control))
      return 'changed';
    if (have === tidy(old))
      return 'old';
    if (stayed === undefined ? !oldStays(have, wanted, old) : !stayed)
      return 'changed';
    return wanted.trim() ? 'joined' : 'old';
  }

  // Selects the content of a field. An editor learns its selection from an event that
  // comes later. Text before that goes beside the old text.
  async function selectContent(control, value) {
    if (isField(control) || !isEditable(control))
      return injected.fill(control, value);
    let told;
    const event = new Promise(resolve => told = resolve);
    window.addEventListener('selectionchange', told, true);
    injected.fill(control, value);
    await Promise.race([event, frame(50)]); // no event when all was selected before
    window.removeEventListener('selectionchange', told, true);
  }

  async function fillLook(el, args, parsed) {
    const changes = watchChanges();
    try {
      return await prepareField(el, args, parsed, changes);
    } finally {
      changes.observer.disconnect();
    }
  }

  // Prepares a field so that the next text input replaces its content. The
  // answer names the input Go has to send: text, delete or none.
  async function prepareField(el, args, parsed, changes) {
    const locked = () => {
      const problem = args.force ? null : firstUnmet(el, ['visible', 'enabled', 'editable', 'non-inert'], args);
      return problem && { result: { ...problem, id }, blocked: true };
    };
    const id = hold(el);
    if (locked())
      return locked();
    const control = retarget(el, 'follow-label');
    if (localName(control) === 'input' && assignedTypes.includes(control.type))
      checkAssignable(control, args.value.trim());
    filling = { control, wanted: args.value, old: isField(control) || isEditable(control) ? currentText(control) : '', stayed: undefined, force: args.force };
    const had = holdsFocus(control);
    const isNamed = () => !whyLost({ parsed, el, changes });
    const selecting = selectContent(control, args.value);
    // A placeholder can go when the focus comes. That is still the field that was asked for.
    const keepsName = had || isNamed();
    if (await selecting === 'done')
      return done({ status: 'ok', id, input: 'none', kept: keeps(control, filling) });
    if (!had) {
      await settled();
      // The page may have moved the caret or put a mask into the field.
      if (holdsFocus(control))
        await selectContent(control, args.value);
    }
    if (!isConnected(control))
      return { result: detached(), pause: 1 };
    // A form that saves when the focus leaves a field locks its fields for that time.
    if (locked())
      return locked();
    // focus() does nothing on an element behind a dialog. Text would then go to
    // the field that has the focus, which is another one.
    if (!holdsFocus(control))
      return { result: { ...focusProblem(control, args), id }, pause: 100, blocked: true };
    if (keepsName && !had && !isNamed()) {
      // Either the page answers the focus late, or it uses the field for something else.
      for (const end = now() + 100; now() < end;) {
        await frame(16);
        if (isNamed())
          return { result: { status: 'notready', state: 'stable', reason: 'its name changes', id }, pause: 0 };
      }
      parsed = null;
    }
    watchName(el, keepsName ? parsed : null);
    filling.old = currentText(control);
    window.addEventListener('input', sawInput, true); // once: it is always the same listener
    return done({ status: 'ok', id, input: args.value ? 'text' : 'delete' });
  }

  // Looks at the field again after the text was sent. A field that is gone for good
  // counts with its last text: a page may go on by itself after the last digit.
  function filled(args) {
    const el = heldOrDrawnAgain(args);
    const now = el && retarget(el, 'follow-label');
    const control = now && (isField(now) || isEditable(now)) ? now : filling && filling.control;
    if (!control || !filling)
      return detached();
    const attached = control === filling.control && isConnected(control);
    const focused = holdsFocus(control);
    let kept = keeps(control, filling);
    // The field had the wanted text already, and the new one went elsewhere.
    if (kept === 'exact' && filling.wanted && attached && !focused && filling.stayed === undefined && currentText(control) === filling.old)
      kept = 'old';
    // The page locked the field before the text came, and no other field took it.
    const isLost = !filling.force && attached && filling.stayed === undefined && ['old', 'empty'].includes(kept) && (focused || noFieldHasFocus());
    const problem = isLost && firstUnmet(control, ['enabled', 'editable'], args);
    return { status: 'ok', attached, focused, active: describeActive(), kept, renamed: !!filling.renamed, locked: problem ? problem.reason : '' };
  }

  // -------------------------------------------------------------------- select
  // Adapted from Playwright's InjectedScript.selectOptions. Like it, this sends
  // the events also when the option was selected before.
  function selectLook(el, args) {
    const problem = args.force ? null : firstUnmet(el, ['visible', 'enabled', 'non-inert'], args);
    const id = hold(el);
    if (problem)
      return { result: { ...problem, id } };
    const select = retarget(el, 'follow-label');
    if (localName(select) !== 'select')
      throw new Error(`${preview(select)} is not a <select> element`);
    const wanted = args.choices || [];
    if (wanted.length > 1 && !select.multiple)
      throw new Error(`${preview(select)} takes one option, not ${wanted.length}`);
    const chosen = new Set();
    for (const choice of wanted) {
      const option = [...select.options].find((o, i) => fits(o, i, choice));
      if (!option)
        return { result: { status: 'notready', state: 'option', reason: `has no option with ${describeChoice(choice)}`, id } };
      if (!injected.elementState(option, 'enabled').matches)
        return { result: { status: 'notready', state: 'option', reason: `the option with ${describeChoice(choice)} is disabled`, id } };
      chosen.add(option);
    }
    const same = [...select.options].every(o => o.selected === chosen.has(o));
    const values = [...select.options].filter(o => chosen.has(o)).map(o => o.value);
    if (args.trial)
      return done({ status: 'ok', id, values, changed: false });
    select.selectedIndex = -1;
    for (const option of chosen)
      option.selected = true;
    select.dispatchEvent(new Event('input', { bubbles: true, composed: true }));
    select.dispatchEvent(new Event('change', { bubbles: true }));
    return done({ status: 'ok', id, values, changed: !same });
  }

  const given = value => value !== null && value !== undefined;
  function fits(option, index, { option: either, label, value, index: wantedIndex }) {
    const hasLabel = text => option.label === text || normalizeWhiteSpace(option.label) === normalizeWhiteSpace(text);
    return (!given(either) || option.value === either || hasLabel(either)) &&
      (!given(label) || hasLabel(label)) &&
      (!given(value) || option.value === value) &&
      (!given(wantedIndex) || index === wantedIndex);
  }
  const describeChoice = ({ option, label, value, index }) =>
    [given(option) && `value or label "${option}"`, given(label) && `label "${label}"`, given(value) && `value "${value}"`, given(index) && `index ${index}`].filter(Boolean).join(' and ');

  function selectTextLook(el, args) {
    const problem = args.force ? null : firstUnmet(el, ['visible'], args);
    const id = hold(el);
    if (problem)
      return { result: { ...problem, id }, blocked: true };
    injected.selectText(el);
    return done({ status: 'ok', id });
  }

  // -------------------------------------------------------------------- upload
  // Checks a file input before Go hands files to it, and watches how many files
  // the page sees: many pages clear the input in their change handler.
  const uploads = new Map();
  function checkFiles(input, { count, directory }) {
    if (count > 1 && !input.multiple && !input.webkitdirectory)
      throw new Error(`${preview(input)} takes one file, not ${count}`);
    if (directory && !input.webkitdirectory)
      throw new Error(`${preview(input)} takes files, not a directory`);
    if (!directory && count && input.webkitdirectory)
      throw new Error(`${preview(input)} takes a directory, not files`);
  }

  // The input of a file chooser, which can be outside of the document.
  function choose(input, args) {
    try {
      checkFiles(input, args);
      if (args.set)
        giveFiles(input, args.files);
      return { status: 'ok', count: input.files.length };
    } catch (error) {
      return { status: 'failed', reason: String(error && error.message || error) };
    }
  }

  function uploadLook(el, args) {
    const input = retarget(el, 'follow-label');
    if (localName(input) !== 'input' || input.type !== 'file')
      throw new Error(`${preview(input)} is not an <input type="file">`);
    checkFiles(input, args);
    const id = hold(input);
    if (!args.force && matches(input, ':disabled'))
      return { result: { status: 'notready', state: 'enabled', reason: whyDisabled(input), id } };
    const previous = uploads.get(id);
    if (previous)
      previous.stop();
    const upload = { count: -1, stop: () => window.removeEventListener('input', listener, true) };
    const listener = event => {
      if (event.composedPath()[0] === visibleFromWindow(input)) {
        upload.count = input.files.length;
        upload.stop();
      }
    };
    window.addEventListener('input', listener, true);
    uploads.set(id, upload);
    return done({ status: 'ok', id });
  }

  function setFiles({ id, files }) {
    const input = heldElement(id);
    if (!input)
      return detached();
    const count = giveFiles(input, files);
    const upload = uploads.get(id);
    if (upload)
      upload.count = count;
    return { status: 'ok', count };
  }

  function giveFiles(input, files) {
    const transfer = new DataTransfer();
    for (const file of files || []) {
      const bytes = Uint8Array.from(atob(file.base64 || ''), c => c.charCodeAt(0));
      transfer.items.add(new File([bytes], file.name, { type: file.mimeType, lastModified: file.lastModifiedMs }));
    }
    input.files = transfer.files;
    const count = input.files.length;
    input.dispatchEvent(new Event('input', { bubbles: true, composed: true }));
    input.dispatchEvent(new Event('change', { bubbles: true }));
    return count;
  }

  function uploaded({ id }) {
    const upload = uploads.get(id);
    if (upload) {
      upload.stop();
      uploads.delete(id);
    }
    if (upload && upload.count >= 0)
      return { status: 'ok', count: upload.count };
    const input = holding(id);
    return input ? { status: 'ok', count: input.files.length } : detached();
  }

  // -------------------------------------------------------------- expectations
  // What a missing element means. Everything not listed fails, also inverted.
  const whenMissing = {
    'to.be.hidden': true, 'to.be.detached': true,
    'to.be.visible': false, 'to.be.attached': false, 'to.be.in.viewport': false,
  };

  // Playwright reads an absent field as "not asked". JSON from Go has no absent
  // fields, so null and false become undefined here, where they mean that.
  function toPlaywright(args) {
    const text = t => {
      if (!given(t.string) && !given(t.regexSource))
        throw new Error('an expected text needs a string or a regular expression');
      return {
        string: given(t.string) ? t.string : undefined,
        regexSource: given(t.regexSource) ? t.regexSource || '(?:)' : undefined,
        regexFlags: t.regexFlags || '',
        matchSubstring: t.matchSubstring,
        ignoreCase: t.ignoreCase || undefined,
        normalizeWhiteSpace: t.normalizeWhiteSpace,
      };
    };
    const isIndeterminate = args.expression === 'to.be.indeterminate';
    return {
      expression: isIndeterminate ? 'to.be.checked' : args.expression,
      expressionArg: args.expressionArg,
      isNot: args.isNot,
      expectedText: args.expectedText ? args.expectedText.map(text) : undefined,
      expectedNumber: args.expectedNumber,
      expectedValue: { indeterminate: isIndeterminate }, // to.be.checked reads it
      pseudo: args.pseudo || undefined,
      useInnerText: args.useInnerText,
    };
  }

  // An observer never answers in a frame that is not drawn. The value then makes
  // the check fail, inverted or not.
  function compareOne(el, options, frameVisible) {
    if (options.expression === 'to.have.css' && !hasStyle(el, options))
      return { matches: options.isNot, received: null };
    const check = injected.expectSingleElement(asRead(el, options), options, frameVisible);
    if (options.expression !== 'to.be.in.viewport')
      return check;
    return Promise.race([check, sleep(500).then(() => ({ matches: options.isNot, received: 'unknown: the frame is not drawn' }))]);
  }

  // The accessible content of an element. The refs of the last snapshot stay as they are.
  function ariaTree(el, options) {
    const kept = injected._lastAriaSnapshotForQuery;
    try {
      const { json } = injected.ariaSnapshotJSON(el, options);
      return { json, root: injected._lastAriaSnapshotForQuery.root };
    } finally {
      injected._lastAriaSnapshotForQuery = kept;
    }
  }

  // Compares with a template of package aria. Adapted from Playwright,
  // packages/injected/src/ariaSnapshot.ts, which passes over /placeholder. There "/children:
  // equal" at the top also holds for any element deep inside; here it is about all of el.
  function matchAria(el, template) {
    const { json, root } = ariaTree(el, { mode: 'default' });
    const isPattern = raw => raw.length > 1 && raw.startsWith('/') && raw.endsWith('/');
    const sameText = (text, { raw, normalized }) => !!text && (text === normalized || text === raw || isPattern(raw) && new RegExp(raw.slice(1, -1)).test(text));
    // An address can look like a pattern that is wrong: /a(b/
    const sameURL = (url, wanted) => {
      try {
        return sameText(url, wanted);
      } catch {
        return false;
      }
    };
    const sameName = (name, wanted) => wanted === undefined || (typeof wanted === 'string' ? name === wanted : !!name && new RegExp(wanted.pattern).test(name));
    // The tree has an address as the page writes it.
    const sameProp = (key, value, wanted) => key !== 'url' ? sameText(value, wanted) :
      sameURL(value, wanted) || URL.canParse(value, document.baseURI) && sameURL(new URL(value, document.baseURI).href, wanted);
    const states = ['checked', 'disabled', 'expanded', 'invalid', 'level', 'pressed', 'required', 'selected'];
    const same = (node, wanted, deep) => {
      if (typeof node === 'string' || wanted.kind === 'text')
        return typeof node === 'string' && wanted.kind === 'text' && sameText(node, wanted.text);
      const { props = {}, children = [], containerMode: mode } = wanted;
      if (wanted.role !== 'fragment' && wanted.role !== node.role || !sameName(node.name, wanted.name))
        return false;
      if (states.some(state => state in wanted && wanted[state] !== node[state]) || Object.keys(props).some(key => !sameProp(key, node.props[key], props[key])))
        return false;
      const isDeep = mode ? mode === 'deep-equal' : deep;
      if (isDeep || mode === 'equal')
        return children.length === node.children.length && children.every((child, i) => same(node.children[i], child, isDeep));
      let next = 0;
      return children.every(child => {
        while (next < node.children.length) {
          if (same(node.children[next++], child, false))
            return true;
        }
        return false;
      });
    };
    const anywhere = node => same(node, template, false) || typeof node !== 'string' && node.children.some(anywhere);
    const isWhole = template.role === 'fragment' && template.containerMode && template.containerMode !== 'contain';
    const [only, second] = root.children;
    const matches = isWhole ? same(root, template, false) || second === undefined && typeof only === 'object' && same(only, template, false) : anywhere(root);
    return { matches, received: json };
  }

  // The style of a part that is not there, and an unknown property, have a value too, so
  // the check would compare nothing: an inverted one would always pass.
  function hasStyle(el, { expressionArg: property, pseudo }) {
    if (!property.startsWith('--') && !CSS.supports(property, 'inherit')) {
      const dashed = property.replace(/[A-Z]/g, c => '-' + c.toLowerCase());
      const hint = dashed !== property && CSS.supports(dashed, 'inherit') ? `: write ${dashed}` : '';
      throw new Error(`the browser knows no CSS property ${property}${hint}`);
    }
    return !pseudo || property === 'content' || getComputedStyle(el, '::' + pseudo).content !== 'none';
  }

  // What the matchers read of an element. A form shows its controls under their names, so
  // <input name=id> hides the id of the form.
  function asRead(el, { expression, useInnerText }) {
    if (useInnerText) {
      if (!isHTML(el))
        throw new Error(`${preview(el)} is not an HTML element, so it has no inner text`);
      return { innerText: innerText(el) };
    }
    if (localName(el) !== 'form')
      return el;
    if (expression === 'to.have.id')
      return { id: getAttribute(el, 'id') || '' };
    if (expression.includes('.class'))
      return { classList: classList(el) };
    if (expression.startsWith('to.have.attribute'))
      return { hasAttribute: name => hasAttribute(el, name), getAttribute: name => getAttribute(el, name) };
    return el;
  }

  function expect(args) {
    const options = toPlaywright(args);
    const isList = args.expression === 'to.have.count' || args.expression.endsWith('.array');
    const lookup = new Lookup({ ...args, strict: !isList });
    return poll(args, async () => {
      const found = lookup.next(true);
      const { elements } = lookup;
      const count = elements.length;
      if (!isList && !count) {
        const matches = args.expression in whenMissing ? whenMissing[args.expression] : args.isNot;
        const result = { status: matches !== args.isNot ? 'ok' : 'unmet', holds: matches, count, missing: true };
        return matches !== args.isNot ? done(result) : { result: { ...result, snapshot: snapshotOf(args, null) } };
      }
      if (!isList && !found.el)
        return found;
      const { matches, received } = isList ? injected.expectArray(elements.map(el => asRead(el, options)), options) :
        args.template ? matchAria(found.el, args.template) : await compareOne(found.el, options, args.frameVisible);
      const result = { status: matches !== args.isNot ? 'ok' : 'unmet', holds: matches, count, received, missing: false };
      return matches !== args.isNot ? done(result) : { result: { ...result, snapshot: snapshotOf(args, found.el) } };
    });
  }

  // Costs far more than the check, so Go asks for it once, after the last look.
  function snapshotOf({ snapshot, expression }, el) {
    const node = el && isElementVisible(el) ? el : bodyOf(document);
    if (!snapshot || expression === 'to.have.count' || !node)
      return '';
    return injected.ariaSnapshotForExpectFailure(node, { mode: 'default' });
  }

  // --------------------------------------------------------------------- reads
  const plainBox = ({ x, y, width, height }) => ({ x, y, width, height });
  const readers = {
    'text content': el => textContent(el),
    'inner text': el => {
      if (!isHTML(el))
        throw new Error(`${preview(el)} is not an HTML element`);
      return innerText(el);
    },
    'inner html': el => innerHTML(el),
    'input value': el => {
      const control = retarget(el, 'follow-label');
      if (!isField(control))
        throw new Error(`${preview(control)} is not an <input>, <textarea> or <select>`);
      return control.value;
    },
    'attribute': (el, name) => getAttribute(el, name),
    'box': el => boxesOf(el).length ? plainBox(boxOf(el)) : null,
    'preview': el => preview(el),
    'radio': el => {
      const control = retarget(el, 'follow-label');
      return localName(control) === 'input' ? control.type === 'radio' : getAriaRole(control) === 'radio';
    },
  };
  const listReaders = {
    'count': elements => elements.length,
    'text contents': elements => elements.map(el => textContent(el)),
    'inner texts': elements => elements.map(el => isHTML(el) ? innerText(el) : textContent(el)),
    'boxes': elements => elements.filter(el => isElementVisible(el)).map(el => plainBox(boxOf(el))),
  };

  function stateOf(el, state, frameVisible) {
    if (state === 'visible' || state === 'hidden')
      return (frameVisible && isElementVisible(el)) === (state === 'visible');
    const control = retarget(el, 'follow-label');
    if (isForm(control) && (state === 'enabled' || state === 'disabled'))
      return state === 'enabled';
    return state === 'unchecked' ? isUnchecked(control) : injected.elementState(control, state, frameVisible).matches;
  }

  // read answers with one value. For a missing element, visible and hidden have
  // an answer too.
  function read(args) {
    const { what } = args;
    if (listReaders[what]) {
      const elements = injected.querySelectorAll(injected.parseSelector(args.selector), document);
      return { status: 'ok', count: elements.length, value: listReaders[what](elements) };
    }
    const isVisibility = what === 'visible' || what === 'hidden';
    return withElement(args, el => {
      const value = readers[what] ? readers[what](el, args.name) : stateOf(el, what, args.frameVisible);
      return done({ status: 'ok', id: hold(el), count: 1, value });
    }).then(result => isVisibility && result.status === 'missing' ? { status: 'ok', count: 0, value: what === 'hidden' } : result);
  }

  // Only a snapshot for GetByRef may take the place of the last one, which GetByRef reads.
  let documentNumber;
  function aria({ forAI, boxes, depth, number, ...query }) {
    return withElement(query, el => {
      const result = { status: 'ok', id: hold(el), count: 1, number, iframes: [] };
      const options = { boxes, depth: depth > 0 ? depth : undefined };
      if (!forAI)
        return done({ ...result, tree: ariaTree(el, { ...options, mode: 'default' }).json });
      documentNumber = documentNumber === undefined ? number : documentNumber;
      injected._frameSeq = documentNumber;
      const { json, iframeDepths, baseURI } = injected.ariaSnapshotJSON(el, { ...options, mode: 'ai' });
      if (depth === 0) // Playwright takes this for no limit
        json.forEach(node => delete node.children);
      const isWithin = level => depth < 0 || level < depth;
      const iframes = Object.entries(iframeDepths).filter(([, level]) => isWithin(level)).map(([ref, level]) => ({ ref, depth: level }));
      return done({ ...result, tree: json, baseURI, number: documentNumber, iframes });
    });
  }

  function resolve(args) {
    return withElement(args, (el, lookup) => {
      if (args.iframe && !args.id && !matches(el, 'iframe, frame'))
        throw new Error(`${preview(el)} is not an iframe`);
      return done({
        status: 'ok', id: hold(el), count: lookup.elements.length,
        visible: args.frameVisible && isElementVisible(el), inert: args.iframe ? unmet(el, 'non-inert', args) : null,
      });
    });
  }

  function hitTest({ id, point }) {
    const el = heldElement(id);
    if (!el)
      return detached();
    const miss = missAt(retarget(el, 'button-link'), point);
    return miss ? { status: 'covered', ...miss } : { status: 'ok' };
  }

  // -------------------------------------------------------------- near matches
  const pairs = text => {
    const found = [];
    for (let i = 0; i < text.length - 1; i++)
      found.push(text.slice(i, i + 2));
    return found;
  };
  // From 0, nothing in common, to 1, equal apart from case and spaces.
  function likeness(a, b) {
    a = normalizeWhiteSpace(a).toLowerCase();
    b = normalizeWhiteSpace(b).toLowerCase();
    if (!a || !b)
      return 0;
    if (a === b)
      return 1;
    if (a.includes(b) || b.includes(a))
      return Math.max(0.5, Math.min(a.length, b.length) / Math.max(a.length, b.length));
    const rest = pairs(b);
    let common = 0;
    for (const pair of pairs(a)) {
      const at = rest.indexOf(pair);
      if (at >= 0) {
        rest.splice(at, 1);
        common++;
      }
    }
    return 2 * common / Math.max(1, a.length + b.length - 2);
  }

  // The quoted string of a selector body: button[name="Save"i], "Save"i.
  function wantedText(body, key) {
    const match = body.match(key ? new RegExp(`\\[${key}=("(?:[^"\\\\]|\\\\.)*")`) : /^("(?:[^"\\]|\\.)*")/);
    try {
      return match ? JSON.parse(match[1]) : '';
    } catch {
      return '';
    }
  }
  // Tells whether a name fits a role selector: [name="Save"i], [name="Save"s], [name=/save/i].
  function nameTest(body) {
    const [, wanted, flags] = body.match(/\[name=("(?:[^"\\]|\\.)*"|\/(?:\[(?:[^\]\\]|\\.)*\]|[^[/\\]|\\.)*\/)(\w*)\]/) || [];
    if (!wanted)
      return () => true;
    if (wanted[0] === '/')
      return name => new RegExp(wanted.slice(1, -1), flags).test(name);
    const text = normalizeWhiteSpace(wantedText(body, 'name'));
    return flags === 's' ? name => name === text : name => name.toLowerCase().includes(text.toLowerCase());
  }
  const some = (selector, scope, max) => injected.querySelectorAll(injected.parseSelector(selector), scope).slice(0, max);
  const nameOf = el => normalizeWhiteSpace(getElementAccessibleNameText(el, true));

  const named = 'a, button, input, select, textarea, summary, img, h1, h2, h3, h4, h5, h6, [role], [aria-label], [title]';
  const nearBy = {
    'internal:role': (body, scope) => {
      const role = body.match(/^[\w-]+/)[0];
      const name = wantedText(body, 'name');
      const fits = nameTest(body);
      const all = new Set([...some(`internal:role=${role}[include-hidden=true]`, scope, 200), ...name ? some(named, scope, 1000) : []]);
      return [...all].map(el => {
        const sameRole = getAriaRole(el) === role;
        const has = nameOf(el);
        const alike = name ? likeness(has, name) : 0.5;
        const notes = [];
        if (!sameRole)
          notes.push(`its role is ${getAriaRole(el) || 'none'}`);
        if (!fits(has))
          notes.push('its name differs');
        if (!notes.length && isElementVisible(el))
          notes.push('its state differs');
        return { el, score: alike + (sameRole ? 0.2 : 0), notes };
      });
    },
    'internal:label': (body, scope) => some('input, select, textarea, button, [contenteditable], [role], [aria-label]', scope, 1000).map(el => {
      const wanted = wantedText(body);
      const byPlaceholder = likeness(getAttribute(el, 'placeholder') || '', wanted);
      const byName = likeness(nameOf(el), wanted);
      return { el, score: Math.max(byName, byPlaceholder), notes: byPlaceholder >= byName && byPlaceholder > 0 ? ['its placeholder is close'] : ['its label differs'] };
    }),
    'internal:text': (body, scope) => some('*', scope, 5000).filter(el => !isEditable(el) && !isField(el) && [...childNodes(el)].some(c => nodeType(c) === Node.TEXT_NODE)).map(el => {
      const text = textContent(el);
      return { el, score: text.length > 300 ? 0 : likeness(text, wantedText(body)), notes: ['its text differs'] };
    }),
    'internal:attr': (body, scope) => nearAttribute(body, scope),
    'internal:testid': (body, scope) => nearAttribute(body, scope),
  };
  function nearAttribute(body, scope) {
    const name = (body.match(/^\["?([^\]="]+)/) || [])[1].split(',')[0];
    return some(`[${CSS.escape(name)}]`, scope, 1000).map(el => ({
      el, score: likeness(getAttribute(el, name) || '', wantedText(body, name)), notes: [`its ${name} differs`],
    }));
  }

  // Says which part of a selector finds nothing, and what comes close to it.
  // It is slow, so Go calls it once, for the error message.
  function explain({ selector }) {
    const { parts } = injected.parseSelector(selector);
    const write = list => list.map(p => (p.name === 'css' ? '' : p.name + '=') + p.source).join(' >> ');
    let scope = [document];
    let good = 0;
    for (; good < parts.length; good++) {
      const next = injected.querySelectorAll({ parts: parts.slice(0, good + 1) }, document);
      if (!next.length)
        break;
      scope = next;
    }
    const prefix = write(parts.slice(0, good));
    const prefixCount = good ? scope.length : 0;
    if (good === parts.length)
      return { status: 'ok', count: scope.length, prefix, prefixCount, matches: candidates(scope) };
    const part = parts[good];
    const near = nearBy[part.name] ? scope.slice(0, 5).flatMap(root => nearBy[part.name](part.source, root)) : [];
    const best = near.filter(n => n.score >= 0.4).sort((a, b) => b.score - a.score).slice(0, 5);
    const matches = candidates(best.map(n => n.el)).map((m, i) => ({ ...m, note: [...best[i].notes, ...m.note ? ['it is hidden'] : []].join(', ') }));
    return { status: 'missing', count: 0, prefix, prefixCount, matches: matches.filter((m, i) => matches.findIndex(o => o.selector === m.selector) === i) };
  }

  // ---------------------------------------------------------------- highlights
  // The pane is Playwright's, but it would write the locators as JavaScript.
  let drawing = null;
  function highlight({ list }) {
    const parsed = (list || []).map(({ selector, css, text }) => ({ parsed: injected.parseSelector(selector), css, text }));
    const isNew = !drawing;
    if (!parsed.length) {
      if (drawing)
        drawing.pane.uninstall();
      drawing = null;
      return { status: 'ok' };
    }
    drawing = drawing || { pane: injected.createHighlight() };
    drawing.list = parsed;
    drawing.pane.install(); // again: the page can have thrown it away, or put something over it
    draw(drawing);
    if (isNew)
      keepDrawing(drawing);
    return { status: 'ok' };
  }

  function draw({ pane, list }) {
    pane.updateHighlight(list.flatMap(({ parsed, css, text }) => {
      const elements = injected.querySelectorAll(parsed, document).filter(el => localName(el) !== 'x-pw-glass');
      const isOne = elements.length === 1;
      return elements.map((element, i) => ({
        element, cssStyle: css, color: isOne ? '#6fa8dc7f' : '#f6b26b7f', tooltipText: isOne ? text : `${text} [${i + 1} of ${elements.length}]`,
      }));
    }));
  }

  async function keepDrawing(state) {
    let cost = 0;
    while (drawing === state) {
      await sleep(pauseAfter(cost));
      await frame(1000);
      const began = now();
      if (drawing === state)
        draw(state);
      cost = now() - began;
    }
  }

  // ------------------------------------------------------- overlays and cursors
  // They have a pane of their own, so that they and the highlights come and go alone.
  let stage = null;
  // A policy of the page can forbid the styles in a text, but not these.
  function addLayer(pane, { id, html }) {
    // As pane.addUserOverlay, which a page that wants trusted types does not allow.
    const layer = document.createElement('div');
    pane._userOverlays.set(id, layer);
    pane._userOverlayContainer.append(layer);
    pane._ensureUserOverlayTimer();
    const root = layer.attachShadow({ mode: 'closed' });
    // In the document of a template nothing loads and runs.
    const holder = document.createElement('template').content.ownerDocument.createElement('div');
    try {
      holder.innerHTML = html;
    } catch (error) {
      if (!holder.setHTML)
        throw error;
      holder.setHTML(html, { sanitizer: {} }); // the page wants trusted types, and this is one way
    }
    for (const el of holder.querySelectorAll('script'))
      el.remove();
    for (const el of holder.querySelectorAll('style')) {
      const sheet = new window.CSSStyleSheet();
      sheet.replaceSync(textContent(el));
      root.adoptedStyleSheets.push(sheet);
      el.remove();
    }
    for (const el of holder.querySelectorAll('*')) {
      for (const { name } of [...attributes(el)]) {
        if (name.startsWith('on'))
          el.removeAttribute(name);
      }
    }
    root.append(...childNodes(holder));
    for (const el of root.querySelectorAll('[style]'))
      el.style.cssText = getAttribute(el, 'style');
  }
  async function decorate({ overlays, hidden, cursor, mark }) {
    overlays = overlays || [];
    if (!overlays.length && !cursor && !mark) {
      if (stage)
        stage.pane.uninstall();
      stage = null;
      return { status: 'ok' };
    }
    while (!rootElementOf(document)) // it has just begun
      await sleep(10);
    stage = stage || { pane: injected.createHighlight(), overlays: new Set(), mark: 0 };
    const { pane } = stage;
    for (const id of stage.overlays) {
      if (!overlays.some(o => o.id === id)) {
        pane.removeUserOverlay(id);
        stage.overlays.delete(id);
      }
    }
    for (const layer of overlays) {
      if (!stage.overlays.has(layer.id))
        addLayer(pane, layer);
      stage.overlays.add(layer.id);
    }
    pane.setUserOverlaysVisible(!hidden);
    if (cursor)
      pane.restoreActionCursor(cursor.x, cursor.y);
    else
      pane.hideActionCursor();
    pane.install(); // again: the page can have thrown it away, or put something over it
    if (stage.mark === (mark ? mark.id : 0))
      return { status: 'ok' };
    stage.mark = mark ? mark.id : 0;
    pane.hideScreencastDecorations();
    pane.hideActionTitle();
    if (!mark)
      return { status: 'ok' };
    const { box, point, durationMs } = mark;
    if (box && mark.highlightCss)
      pane.showScreencastHighlight(box, mark.highlightCss, durationMs);
    if (point && mark.moves)
      pane.moveActionCursor(point.x, point.y, durationMs);
    if (point && mark.pointCss)
      pane.showScreencastPoint(point.x, point.y, mark.pointCss, durationMs);
    pane.showActionTitle(mark.title, durationMs, mark.position, mark.titleCss);
    return { status: 'ok' };
  }

  // ----------------------------------------------------------------- interface
  const query = ['selector', 'id', 'strict', 'frameVisible', 'frameInert', 'budgetMs', 'ambiguityMs', 'yield', 'overlays'];
  const looks = act => args => withElement(args, (el, { parsed }) => act(el, args, parsed));
  const functions = {
    resolve: [resolve, [...query, 'iframe']],
    target: [target, [...query, 'states', 'aim', 'found']],
    scripts: [scripts, [...query, 'press', 'graceMs']],
    focus: [looks(focusLook), [...query, 'caret', 'allowWithin', 'allowNowhere', 'types']],
    focused: [focused, ['id', 'selector', 'secret', 'settle']],
    blur: [looks(el => {
      injected.blurNode(el);
      return done({ status: 'ok', id: hold(el) });
    }), query],
    fill: [looks(fillLook), [...query, 'value', 'force']],
    filled: [filled, ['id', 'selector']],
    select: [looks(selectLook), [...query, 'choices', 'force', 'trial']],
    selectText: [looks(selectTextLook), [...query, 'force']],
    upload: [looks(uploadLook), [...query, 'count', 'directory', 'force']],
    setFiles: [setFiles, ['id', 'files']],
    uploaded: [uploaded, ['id']],
    hitTest: [hitTest, ['id', 'point']],
    finish: [finish, ['guard']],
    stop: [stop, ['guard', 'keep', 'drop']],
    stray: [stray, ['selector']],
    free: [free, ['on']],
    expect: [expect, [...query, 'expression', 'expressionArg', 'isNot', 'expectedText', 'expectedNumber', 'useInnerText', 'pseudo', 'snapshot', 'template']],
    read: [read, [...query, 'what', 'name']],
    aria: [aria, [...query, 'forAI', 'boxes', 'depth', 'number']],
    explain: [explain, ['selector']],
    normalize: [looks(el => done({ status: 'ok', id: hold(el), selector: injected.generateSelectorSimple(el) })), query],
    highlight: [highlight, ['list']],
    decorate: [decorate, ['overlays', 'hidden', 'cursor', 'mark']],
  };

  const adapter = {
    abort,
    // These exchange real nodes with Go, not JSON.
    element: id => heldElement(id),
    elements: selector => injected.querySelectorAll(injected.parseSelector(selector), document),
    hold: node => ({ status: 'ok', id: hold(node) }),
    choose,
  };
  for (const [name, [fn, fields]] of Object.entries(functions)) {
    adapter[name] = async (args, call = 0) => {
      try {
        args = { ...args, call };
        // An absent field reads as false: without frameVisible, every element
        // would look hidden, and no error would say why.
        const absent = fields.filter(field => args[field] === undefined);
        if (absent.length)
          throw new Error(`${name} needs ${absent.join(', ')}`);
        return await fn(args);
      } catch (error) {
        return { status: 'failed', reason: String(error && error.message || error) };
      }
    };
  }
  return adapter;
}
