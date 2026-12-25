// Makes searches by role, text and label cheaper on large pages, with the same results.
//
// Playwright's script decides what matches. This file only spares it the elements that
// cannot match, which it would otherwise ask for their style, name and text one by one.
// Each filter lets through too much rather than too little, and where nothing cheap can be
// said, the whole search goes to Playwright. TestSearchFindsTheSame compares the two.
injected => {
  'use strict';
  const { document } = injected;
  const engines = injected._engines;
  const evaluator = injected._evaluator;
  const read = (type, name) => {
    const { get } = Object.getOwnPropertyDescriptor(type.prototype, name);
    return node => get.call(node);
  };
  const shadowOf = read(Element, 'shadowRoot');
  const parentOf = read(Node, 'parentNode');
  const firstChild = read(Node, 'firstChild');
  const nextSibling = read(Node, 'nextSibling');
  const nodeType = read(Node, 'nodeType');
  const nodeName = read(Node, 'nodeName');
  const textContent = read(Node, 'textContent');
  const firstElementChild = read(Element, 'firstElementChild');
  const isHost = node => nodeType(node) === Node.ELEMENT_NODE && !!shadowOf(node);
  const hasAttribute = (el, name) => Element.prototype.hasAttribute.call(el, name);
  // A node that comes from an iframe is no instance of the types here, but has these.
  const queries = new Map([[Node.DOCUMENT_NODE, Document], [Node.DOCUMENT_FRAGMENT_NODE, DocumentFragment], [Node.ELEMENT_NODE, Element]]
      .map(([type, { prototype }]) => [type, prototype.querySelectorAll]));
  const all = (root, css) => queries.get(nodeType(root)).call(root, css);

  // Texts are compared without white space and in one case. Playwright joins white space and
  // compares texts in lower case, names in upper case, so what matches there matches here.
  const bare = text => text.toLowerCase().replace(/[\s\u200b\u00ad]+/g, '');
  const bareName = text => text.toUpperCase().replace(/[\s\u200b\u00ad]+/g, '');

  // ------------------------------------------------------------------ labels
  // The browser walks through the whole document for the labels of one control: 44 us in a
  // page of 3,000 buttons, for each of them. During a search, one walk serves all.
  let labels = null; // by root, then by control
  for (const type of [HTMLButtonElement, HTMLInputElement, HTMLMeterElement, HTMLOutputElement, HTMLProgressElement, HTMLSelectElement, HTMLTextAreaElement]) {
    const native = Object.getOwnPropertyDescriptor(type.prototype, 'labels');
    Object.defineProperty(type.prototype, 'labels', { ...native, get() { return labels ? labelsOf(this) : native.get.call(this); } });
  }
  function labelsOf(control) {
    const root = Node.prototype.getRootNode.call(control);
    if (!labels.has(root)) {
      const byControl = new Map();
      for (const label of root.querySelectorAll ? all(root, 'label') : []) {
        const { control } = label;
        if (control)
          byControl.set(control, [...byControl.get(control) || [], label]);
      }
      labels.set(root, byControl);
    }
    return labels.get(root).get(control) || [];
  }
  const withLabels = search => (...args) => {
    const outer = labels;
    labels = outer || new Map();
    try {
      return search(...args);
    } finally {
      labels = outer;
    }
  };

  // -------------------------------------------------------------------- roles
  // The tags that can have a role without a role attribute, for roles that people look for.
  // TestSearchFindsTheSame tries every tag.
  const tagsOf = {
    article: 'article', button: 'button, input', cell: 'td', checkbox: 'input', columnheader: 'th', combobox: 'input, select',
    dialog: 'dialog', gridcell: 'td', heading: 'h1, h2, h3, h4, h5, h6', img: 'img, svg', link: 'a, area', listitem: 'li',
    menuitem: '', menuitemcheckbox: '', menuitemradio: '', navigation: 'nav', option: 'option', radio: 'input', row: 'tr',
    rowheader: 'th', searchbox: 'input', slider: 'input', spinbutton: 'input', switch: '', tab: '', tabpanel: '',
    textbox: 'input, textarea', tooltip: '', treeitem: '',
  };
  // An element of these whose children are all texts has its name from them, from the
  // content that CSS adds, or from one of these attributes. A button can have a label too.
  const plainTags = new Set(['A', 'BUTTON', 'DIV', 'H1', 'H2', 'H3', 'H4', 'H5', 'H6', 'LI', 'P', 'SPAN', 'TD', 'TH']);
  const naming = ['aria-label', 'aria-labelledby', 'aria-owns', 'title'];
  const hasContent = (el, pseudo) => !['none', 'normal'].includes(window.getComputedStyle(el, pseudo).content);

  // The texts right in the element, null when it also has text that is not a text node.
  function ownText(el) {
    let text = '';
    for (let node = firstChild(el); node; node = nextSibling(node)) {
      const type = nodeType(node);
      if (type === Node.CDATA_SECTION_NODE)
        return null;
      if (type === Node.TEXT_NODE)
        text += node.data;
    }
    return text;
  }

  // Whether the name can be what the selector wants.
  function mayBeNamed(el, wanted) {
    if (!plainTags.has(nodeName(el)) || firstElementChild(el) || shadowOf(el) || naming.some(name => hasAttribute(el, name)))
      return true;
    const own = ownText(el);
    const text = own === null ? wanted.name : bareName(own);
    return (wanted.whole ? text === wanted.name : text.includes(wanted.name)) || nodeName(el) === 'BUTTON' && labelsOf(el).length > 0 ||
      hasContent(el, '::before') || hasContent(el, '::after') || hasContent(el, null);
  }

  // What the body of a role selector wants, null when this file does not know.
  function wantedRole(body, internal) {
    const role = /^[a-z]+(?=\[|$)/.exec(body);
    if (!role || !Object.hasOwn(tagsOf, role[0]))
      return null;
    // A name that is an expression or has a quote in it gets no filter, and neither does one
    // beside another text.
    // Of two names the last one counts.
    const [, name = '', flag] = /^[a-z]+(?:\[[a-z-]+(?:=[a-z0-9]+)?\])*\[name="([^"\\]*)"([is]?)\](?:\[(?!name)[a-z-]+(?:=[a-z0-9]+)?\])*$/.exec(body) || [];
    return { tags: new Set(tagsOf[role[0]].toUpperCase().split(', ')), name: bareName(name), whole: !internal || flag === 's' };
  }

  // Playwright asks the document and each shadow root for all their elements, in its order.
  // During a search they answer with those that can match, and with those that have a
  // shadow root, because Playwright goes on into it.
  let mayMatch = null;
  Object.defineProperty(DocumentFragment.prototype, 'querySelectorAll', {
    ...Object.getOwnPropertyDescriptor(DocumentFragment.prototype, 'querySelectorAll'),
    value(css) { return mayMatch && css === '*' ? [...all(this, css)].filter(mayMatch) : all(this, css); },
  });

  function roleSearch({ queryAll }, internal) {
    return withLabels((scope, body) => {
      const wanted = wantedRole(body, internal);
      if (!wanted)
        return queryAll(scope, body);
      // A name in small letters is that of an element of XML or SVG.
      const fits = new Map();
      const hasTag = name => {
        if (!fits.has(name))
          fits.set(name, wanted.tags.has(name.toUpperCase()));
        return fits.get(name);
      };
      const outer = mayMatch;
      mayMatch = el => !!shadowOf(el) || (hasTag(nodeName(el)) || hasAttribute(el, 'role')) && (!wanted.name || mayBeNamed(el, wanted));
      try {
        const shadowRoot = isHost(scope) ? shadowOf(scope) : null;
        return queryAll({ shadowRoot, querySelectorAll: css => [...all(scope, css)].filter(mayMatch) }, body);
      } finally {
        mayMatch = outer;
      }
    });
  }

  // -------------------------------------------------------------------- texts
  const skipped = new Set(['SCRIPT', 'NOSCRIPT', 'STYLE']);
  const maxPlaces = 200;

  // The text that a selector looks for, null when this file does not know.
  function wantedText(body, internal) {
    const m = internal ? /^("(?:[^"\\]|\\.)*")[is]?$/.exec(body) : /^(["'])([^"'\\]*)\1$|^([^"'/\\][^"'\\]*)$/.exec(body);
    if (!m)
      return null;
    const text = internal ? JSON.parse(m[1]) : m[2] === undefined ? m[3] : m[2];
    // The lower case of a sigma depends on what follows, which differs between an element
    // and the one around it.
    return /[\u03a3\u03c3\u03c2]/.test(text) ? null : bare(text) || null;
  }

  // Finds the elements that can be the smallest ones with a text: for each place where the
  // text of the document has it, the element around that place. Returns null for a page
  // that this does not hold for, and for a text with too many places.
  function aroundText(wanted) {
    let isStrange = false; // elements in one whose content does not count, or half a letter
    const { head } = document; // its texts do not count
    if (head && [...all(head, '*')].some(shadowOf))
      return null;
    const ends = []; // of each piece in the text
    const owners = [];
    let text = '';
    const add = (piece, owner) => {
      if (piece = bare(piece)) {
        text += piece;
        ends.push(text.length);
        owners.push(owner);
      }
    };
    const collect = parent => {
      for (let node = firstChild(parent); node; node = nextSibling(node)) {
        const type = nodeType(node);
        if (type === Node.TEXT_NODE) {
          const { data } = node;
          isStrange = isStrange || /[\ud800-\udbff]$/.test(data); // half a letter
          add(data, parent);
        } else if (type === Node.ELEMENT_NODE && node !== head) {
          const name = nodeName(node);
          const isButton = (name === 'INPUT' || name === 'input') && node instanceof HTMLInputElement && ['submit', 'button', 'reset'].includes(node.type);
          if (isButton)
            add(node.value, node);
          if (isButton || skipped.has(name)) {
            isStrange = isStrange || !!firstElementChild(node);
            continue;
          }
          collect(node);
          const shadow = shadowOf(node);
          if (shadow)
            collect(shadow);
        }
      }
    };
    collect(document);
    if (isStrange)
      return null;
    const found = new Set();
    let piece = 0;
    let places = 0;
    for (let at = text.indexOf(wanted); at >= 0; at = text.indexOf(wanted, at + 1)) {
      if (++places > maxPlaces)
        return null;
      while (ends[piece] <= at)
        piece++;
      let last = piece;
      while (ends[last] < at + wanted.length)
        last++;
      found.add(commonParent(owners[piece], owners[last]));
    }
    return found;
  }
  const outside = node => parentOf(node) || node.host || null;
  function commonParent(a, b) {
    const above = new Set();
    for (let n = a; n; n = outside(n))
      above.add(n);
    let n = b;
    while (!above.has(n))
      n = outside(n);
    return nodeType(n) === Node.DOCUMENT_FRAGMENT_NODE ? n.host : n;
  }

  // Playwright's evaluator lists the elements for its engines.
  function onlyAmong(list, search) {
    evaluator._queryCSS = () => list;
    try {
      return search();
    } finally {
      delete evaluator._queryCSS;
    }
  }

  function textSearch({ queryAll }, internal) {
    return (scope, body) => {
      const wanted = scope === document ? wantedText(body, internal) : null;
      const found = wanted && aroundText(wanted);
      if (!found)
        return queryAll(scope, body);
      if (found.size < 2)
        return onlyAmong([...found], () => queryAll(scope, body));
      const every = evaluator._queryCSS({ scope, pierceShadow: true }, '*'); // in its order
      return onlyAmong(every.filter(el => found.has(el)), () => queryAll(scope, body));
    };
  }

  const canHaveLabel = 'button, input, meter, output, progress, select, textarea, [aria-label], [aria-labelledby]';
  function labelSearch({ queryAll }) {
    return withLabels((scope, body) => {
      const every = evaluator._queryCSS({ scope, pierceShadow: true }, '*');
      const list = every.filter(el => Element.prototype.matches.call(el, canHaveLabel) || nodeName(el).includes('-'));
      return onlyAmong(list, () => queryAll(scope, body));
    });
  }

  const replace = (name, search) => engines.set(name, { queryAll: search(engines.get(name)) });
  replace('role', engine => roleSearch(engine, false));
  replace('internal:role', engine => roleSearch(engine, true));
  replace('text', engine => textSearch(engine, false));
  replace('internal:text', engine => textSearch(engine, true));
  replace('internal:label', labelSearch);
}
