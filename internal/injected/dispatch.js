// Runs in the page's own world, so that page listeners can read event.detail. The event has
// the values of names besides those of init: they are objects of the page.
// Adapted from Playwright's InjectedScript.dispatchEvent.
function (type, init, names = [], ...values) {
  const families = [
    [/^(auxclick|click|dblclick|mouse.*)$/, 'MouseEvent'],
    [/^(keydown|keyup|keypress)$/, 'KeyboardEvent'],
    [/^(pointer.*|gotpointercapture|lostpointercapture|contextmenu)$/, 'PointerEvent'],
    [/^touch.*$/, 'TouchEvent'],
    [/^(focus|blur|focusin|focusout)$/, 'FocusEvent'],
    [/^(drag.*|drop)$/, 'DragEvent'],
    [/^wheel$/, 'WheelEvent'],
    [/^(input|beforeinput)$/, 'InputEvent'],
    [/^deviceorientation(absolute)?$/, 'DeviceOrientationEvent'],
    [/^devicemotion$/, 'DeviceMotionEvent'],
  ];
  const family = families.find(([pattern]) => pattern.test(type));
  const options = { bubbles: true, cancelable: true, composed: true, ...init };
  for (let i = 0; i < names.length; i++)
    options[names[i]] = values[i];
  const name = family ? family[1] : 'detail' in options ? 'CustomEvent' : 'Event';
  if (!window[name])
    throw new Error(`the page has no ${name}: open it over HTTPS or on localhost`);
  if (name === 'TouchEvent') {
    for (const list of ['touches', 'targetTouches', 'changedTouches']) {
      if (Array.isArray(options[list]))
        options[list] = options[list].map((t, i) => t instanceof Touch ? t : new Touch({ identifier: i, target: this, ...t }));
    }
  }
  EventTarget.prototype.dispatchEvent.call(this, new window[name](type, options));
}
