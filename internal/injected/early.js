// Runs at document start in saltimbanque's isolated world, before any page script.
// Listeners of a window run in the order they were added, so only a listener
// that is added this early can stop an event before the page sees it. The
// adapter plugs its click guard into the relay later.
(() => {
  if (globalThis.__saltimbanqueRelay)
    return;
  const types = ['pointerout', 'pointerover', 'mousemove', 'pointerdown', 'mousedown', 'pointerup', 'mouseup', 'click', 'auxclick', 'dblclick', 'contextmenu', 'keydown', 'beforeinput'];
  const touches = ['touchstart', 'touchend', 'touchcancel']; // of a device with a touch screen
  const swipes = ['touchmove', 'pointermove', 'pointercancel'];
  const relay = {
    handler: null, // of the click guard
    freeing: false, // a swipe is under way that the page must not see
    text: null, // looks at the next key or text, and returns true when it kept it from the page
    listen: null,
    stray: null, // the path of a press that came when no guard was here
    // Go hears it at once. A document that leaves answers no question.
    tell: what => globalThis.__saltimbanqueTell && globalThis.__saltimbanqueTell(what),
  };
  let isDown = false; // the press before a click was here, and hit something
  const unguarded = event => {
    // The browser makes the click of a tap after the touch, and then looks again what is there.
    const isTap = event.type === 'click' && event.pointerType === 'touch';
    if (!event.isTrusted || event.type !== 'pointerdown' && event.type !== 'pointerup' && !isTap)
      return;
    if (event.type === 'pointerup')
      return relay.tell('release');
    if (!isTap || !isDown) {
      const path = event.composedPath();
      // An empty page, or a document that has just begun: such a press did nothing.
      const isBlank = path[0] === document.documentElement || path[0] === document.body;
      relay.stray = isBlank ? null : path.map(node => new WeakRef(node));
      relay.tell(isBlank ? 'blank' : 'stray');
      isDown = !isBlank;
    }
    if (isTap) {
      isDown = false;
      relay.tell('tapped');
    }
  };
  const typed = event => {
    if (event.isTrusted && !(relay.text && relay.text(event)))
      relay.tell('text');
  };
  const forward = event => {
    if (relay.freeing && event.isTrusted && !['keydown', 'beforeinput'].includes(event.type))
      event.stopImmediatePropagation();
    else if (event.type === 'keydown' || event.type === 'beforeinput')
      typed(event);
    else
      (relay.handler || unguarded)(event);
  };
  // Adding a listener twice does nothing, so this is also the repair after
  // document.open(), which removes the listeners of the window.
  relay.listen = () => {
    for (const type of navigator.maxTouchPoints ? [...types, ...touches] : types)
      window.addEventListener(type, forward, { capture: true, passive: false });
    for (const type of navigator.maxTouchPoints ? swipes : []) // passive, or every swipe would wait for it
      window.addEventListener(type, forward, { capture: true, passive: true });
  };
  relay.listen();
  new MutationObserver(relay.listen).observe(document, { childList: true });
  globalThis.__saltimbanqueRelay = relay;
})();
