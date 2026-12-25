// Compares searches of Playwright's script with and without search.js in random pages.
// Returns the first differences, and how many searches found something.
(InjectedScript, options, faster, seed, rounds) => {
  const plain = new InjectedScript(globalThis, options);
  const fast = new InjectedScript(globalThis, options);
  faster(fast);

  // mulberry32: the same seed gives the same pages
  const random = () => {
    seed = seed + 0x6D2B79F5 | 0;
    let t = Math.imul(seed ^ seed >>> 15, 1 | seed);
    t = t + Math.imul(t ^ t >>> 7, 61 | t) ^ t;
    return ((t ^ t >>> 14) >>> 0) / 4294967296;
  };
  const pick = list => list[Math.floor(random() * list.length)];
  const often = p => random() < p;

  const words = ['foo', 'foo', 'o', 'foo', 'bar', 'Foo', 'bar', 'fo', 'o', 'foo bar', ' foo  bar ', 'ba\u00adr', 'f\u200boo', 'foo\u00a0bar', 'ΟΔΟΣ', 'οδος', 'οδοσ', 'straße', 'STRASSE', 'İx', 'ı', '\n', ' ', 'foobar', '1', '\u{10428}'];
  const tags = `a abbr address area article aside audio b bdi bdo blockquote br button canvas caption cite code col colgroup data datalist dd del details
    dfn dialog div dl dt em embed fieldset figcaption figure footer form h1 h2 h3 h4 h5 h6 header hgroup hr i iframe img input ins kbd label legend li link
    main map mark menu meter nav noscript object ol optgroup option output p param picture pre progress q rp rt ruby s samp script search section select slot
    small source span strong style sub summary sup svg table tbody td template textarea tfoot th thead time tr track u ul var video wbr x-field`.split(/\s+/);
  const common = ['div', 'span', 'button', 'a', 'li', 'ul', 'label', 'input', 'h2', 'td', 'tr', 'table', 'p', 'option', 'select', 'button', 'a', 'li'];
  const roles = ['button', 'link', 'none', 'presentation', 'tab', 'treeitem', 'cell', 'gridcell', 'grid', 'heading', 'listitem', 'nonsense button', 'BUTTON', 'menuitem', 'textbox', 'img', 'dialog', 'row', 'switch', 'checkbox', 'option', 'tooltip'];
  const types = ['text', 'submit', 'button', 'reset', 'checkbox', 'radio', 'file', 'image', 'hidden', 'range', 'number', 'search', 'email', 'color'];
  const styles = ['before', 'after', 'before-block', 'none', 'invisible', 'contents', 'replaced', 'visible'];
  let ids = 0;

  function make(depth, inSVG) {
    const name = often(0.7) ? pick(common) : pick(tags);
    const el = inSVG ? document.createElementNS('http://www.w3.org/2000/svg', pick(['a', 'g', 'text', 'title', 'style']))
      : name === 'svg' ? document.createElementNS('http://www.w3.org/2000/svg', 'svg') : document.createElement(name);
    const set = (attribute, value) => el.setAttribute(attribute, value);
    if (often(0.3)) set('id', 'i' + ++ids);
    if (often(0.15)) set('role', pick(roles));
    if (often(0.08)) set('aria-label', pick(words));
    if (often(0.05)) set('aria-labelledby', 'i' + Math.ceil(random() * (ids + 1)));
    if (often(0.03)) set('aria-owns', 'i' + Math.ceil(random() * (ids + 1)));
    if (often(0.05)) set('title', pick(words));
    if (often(0.05)) set('aria-hidden', pick(['true', 'false']));
    if (often(0.04)) set('hidden', '');
    if (often(0.12)) set('class', pick(styles));
    if (often(0.05)) set('aria-checked', pick(['true', 'false', 'mixed']));
    if (often(0.05)) set('aria-disabled', 'true');
    if (name === 'a' && often(0.8) || name === 'area') set('href', '#');
    if (name === 'img') set('alt', pick(words));
    if (name === 'label' && often(0.5)) set('for', 'i' + Math.ceil(random() * (ids + 2)));
    if (name === 'option' && often(0.2)) set('label', pick(words));
    if (name === 'td' && often(0.2)) set('scope', 'row');
    if (name === 'input') {
      set('type', pick(types));
      if (often(0.5) && !['file', 'color', 'range', 'number'].includes(el.type)) set('value', pick(words));
      if (often(0.2)) set('placeholder', pick(words));
      return el;
    }
    fill(el, depth, name === 'svg' || inSVG);
    if (!inSVG && often(0.08) && ['div', 'span', 'p', 'h2', 'x-field'].includes(name))
      fill(el.attachShadow({ mode: pick(['open', 'open', 'closed']) }), depth, false);
    if (name === 'textarea') el.value = pick(words);
    return el;
  }
  function fill(parent, depth, inSVG) {
    for (let n = Math.floor(random() * 5); n > 0; n--) {
      if (often(0.5) || depth <= 0)
        parent.append(pick(words));
      else if (often(0.06))
        parent.append(document.createComment('foo'));
      else
        parent.append(make(depth - 1, inSVG));
    }
    // A sheet of the document does not reach into a shadow root.
    if (parent instanceof ShadowRoot && often(0.5))
      parent.append(Object.assign(document.createElement('style'), { textContent: css }));
  }
  const css = `.before::before { content: 'foo' } .before-block::before { content: 'fo'; display: block } .after::after { content: 'bar' }
    .none { display: none } .invisible { visibility: hidden } .visible { visibility: visible } .contents { display: contents } .replaced { content: 'x' / 'foo' }`;

  function selector() {
    const word = pick(words).replace(/\n/g, ' ');
    const quoted = JSON.stringify(word);
    const role = pick(['article', 'button', 'cell', 'checkbox', 'columnheader', 'combobox', 'dialog', 'gridcell', 'heading', 'img', 'link', 'listitem', 'menuitem',
      'navigation', 'option', 'radio', 'row', 'rowheader', 'searchbox', 'slider', 'spinbutton', 'switch', 'tab', 'textbox', 'tooltip', 'treeitem', 'none', 'presentation',
      'button', 'button', 'link', 'link', 'listitem', 'heading', 'paragraph', 'table', 'group', 'region', 'form']);
    const flags = pick(['', '', '', '[include-hidden=true]', '[disabled=true]']);
    const engine = pick(['role', 'internal:role']);
    const one = pick([
      `${engine}=${role}`, `${engine}=${role}[name=${quoted}]${flags}`, `${engine}=${role}${flags}[name=${quoted}i]`, `${engine}=${role}[name=${quoted}s]`,
      `${engine}=${role}[name=${quoted}i]`, `${engine}=${role}[name=/fo+/i]`, `${engine}=${role}[description=${quoted}]`, `role=${role}[name*=${quoted}]`,
      `text=${word.trim() || 'foo'}`, `text=${quoted}`, `text='${word}'`, 'text=/fo+/i', `internal:text=${quoted}i`, `internal:text=${quoted}s`, `internal:text=${quoted}`,
      `internal:label=${quoted}i`, `internal:label=${quoted}s`, 'internal:label=/fo+/i',
    ]);
    return pick(['', '', '', 'div >> ', 'li >> ', 'css=:not(ul) >> ']) + one + pick(['', '', '', ' >> nth=0', ' >> visible=true', ' >> internal:has-text="o"i']);
  }

  const run = (injected, s) => {
    try {
      return injected.querySelectorAll(injected.parseSelector(s), document);
    } catch (error) {
      return [String(error.message)];
    }
  };
  const show = list => list.map(e => e.outerHTML ? e.outerHTML.slice(0, 150) : e);
  const differences = [];
  let found = 0, searches = 0;
  const compare = s => {
    const want = run(plain, s), got = run(fast, s);
    searches++;
    if (want.length && typeof want[0] !== 'string')
      found++;
    if (want.length !== got.length || want.some((e, i) => e !== got[i]))
      differences.push({ selector: s, want: show(want), got: show(got), page: document.body.innerHTML.slice(0, 3000) });
  };

  const sheet = Object.assign(document.createElement('style'), { textContent: css });
  document.head.append(sheet);
  for (let round = 0; round < rounds && differences.length < 3; round++) {
    document.body.replaceChildren();
    ids = 0;
    for (let n = 0; n < 16; n++)
      document.body.append(make(4, false));
    for (let n = 0; n < 120; n++)
      compare(selector());
  }
  // What random pages have too seldom.
  document.body.innerHTML = `<span class=host></span> <button title=foo></button> <button aria-owns=owned></button> <label for=named>foo</label><button id=named>x</button>
    <button><label>foo</label></button> <a href=# class=replaced>x</a> <a href=# class=after>foo</a> <a href=#>foo<b hidden>x</b>bar</a> <div role=button></div>
    <div role=button>foo</div> <label>foo<input></label> <label for=twice>foo</label> <label for=twice>bar</label><input id=twice> <b id=owned>foo</b>`;
  for (const host of document.querySelectorAll('div, .host'))
    host.attachShadow({ mode: 'open' }).innerHTML = '<button>foo</button><i>fo</i><i>o</i><label for=deep>foo</label><input id=deep><slot></slot>';
  for (const name of ['foo', 'foobar', 'x', 'foo bar', 'bar']) {
    for (const engine of ['role', 'internal:role']) {
      for (const role of ['button', 'link', 'textbox'])
        compare(`${engine}=${role}[name="${name}"i]`);
    }
    for (const s of [`text=${name}`, `text="${name}"`, `internal:text="${name}"i`, `internal:text="${name}"s`, `internal:label="${name}"i`])
      compare(s);
  }
  // Every tag with every role.
  for (const tag of tags) {
    document.body.replaceChildren(...['', 'role=none', 'href=#', 'aria-label=foo', 'type=checkbox', 'type=radio', 'type=range', 'type=number', 'type=search', 'type=submit', 'type=file'].map(a => {
      const el = tag === 'svg' ? document.createElementNS('http://www.w3.org/2000/svg', 'svg') : document.createElement(tag);
      const [name, value] = a.split('=');
      if (name) el.setAttribute(name, value);
      return el;
    }));
    for (const role of roles.concat('article columnheader combobox menuitemcheckbox menuitemradio navigation radio rowheader searchbox slider spinbutton tabpanel textbox'.split(' ')))
      if (!role.includes(' ')) compare('role=' + role);
  }
  return JSON.stringify({ differences: differences.slice(0, 3), found, searches });
}
