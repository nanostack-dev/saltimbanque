// The selector engines of the program. One that runs in this world becomes an engine of
// Playwright's script. One of the page's world is asked with an event, because worlds share
// nothing but the document: the event goes out from the root, the other side answers with one
// event on each element that it finds, and all of that happens before dispatchEvent returns.
{
  make(create) {
    const made = create();
    const engine = typeof made === 'function' ? made() : made;
    if (!engine || typeof engine.queryAll !== 'function')
      throw new Error('it has no function queryAll');
    return engine;
  },

  find(engine, root, body) {
    const found = [...engine.queryAll(root, body) || []];
    for (const node of found) {
      if (!(node instanceof Node))
        throw new Error(`queryAll returned ${Object.prototype.toString.call(node)} in place of an element`);
    }
    return found;
  },

  // In the isolated world. list holds {name, create}, without create for the page's world.
  install(injected, key, list) {
    for (const { name, create } of list) {
      let engine = null;
      injected._engines.set(name, {
        queryAll: (root, body) => {
          try {
            if (!create)
              return this.ask(key, name, root, body);
            engine = engine || this.make(create);
            return this.find(engine, root, body);
          } catch (error) {
            throw new Error(`selector engine "${name}": ${error && error.message || error}`);
          }
        },
      });
    }
  },

  ask(key, name, root, body) {
    const found = [];
    let failure = null;
    const onFound = event => found.push(event.composedPath()[0]);
    const onFailed = event => failure = event.detail;
    window.addEventListener(`${key}-found`, onFound, true);
    window.addEventListener(`${key}-failed`, onFailed, true);
    try {
      const event = new CustomEvent(key, { composed: true, cancelable: true, detail: JSON.stringify([name, body]) });
      if (root.dispatchEvent(event))
        throw new Error('the page does not answer: does it take away the listeners of its window?');
    } finally {
      window.removeEventListener(`${key}-found`, onFound, true);
      window.removeEventListener(`${key}-failed`, onFailed, true);
    }
    if (failure !== null)
      throw new Error(failure);
    return found;
  },

  // In the page's world.
  serve(key, list) {
    const engines = new Map();
    const { dispatchEvent, addEventListener } = EventTarget.prototype;
    const { CustomEvent, JSON } = window;
    const answer = event => {
      event.stopImmediatePropagation();
      event.preventDefault();
      try {
        const [name, body] = JSON.parse(event.detail);
        if (!engines.has(name))
          engines.set(name, this.make(list.find(e => e.name === name).create));
        for (const node of this.find(engines.get(name), event.composedPath()[0], body))
          dispatchEvent.call(node, new CustomEvent(`${key}-found`, { composed: true }));
      } catch (error) {
        dispatchEvent.call(window, new CustomEvent(`${key}-failed`, { detail: String(error && error.message || error) }));
      }
    };
    // document.open() takes the listeners of the window away. Adding one twice does nothing.
    const listen = () => addEventListener.call(window, key, answer, true);
    listen();
    new MutationObserver(listen).observe(document, { childList: true });
    return {};
  },
}
