// Runs in the page's own world, so that page listeners can read event.detail.
// Adapted from Playwright's InjectedScript.dispatchEvent.
function (type, init) {
  const families = [
    [/^(auxclick|click|dblclick|mouse.*)$/, 'MouseEvent'],
    [/^(keydown|keyup|keypress)$/, 'KeyboardEvent'],
    [/^(pointer.*|gotpointercapture|lostpointercapture|contextmenu)$/, 'PointerEvent'],
    [/^touch.*$/, 'TouchEvent'],
    [/^(focus|blur|focusin|focusout)$/, 'FocusEvent'],
    [/^(drag.*|drop)$/, 'DragEvent'],
    [/^wheel$/, 'WheelEvent'],
    [/^(input|beforeinput)$/, 'InputEvent'],
  ];
  const family = families.find(([pattern]) => pattern.test(type));
  const options = { bubbles: true, cancelable: true, composed: true, ...init };
  const name = family ? family[1] : 'detail' in options ? 'CustomEvent' : 'Event';
  EventTarget.prototype.dispatchEvent.call(this, new window[name](type, options));
}
