// Runs in the page's own world: Firefox takes the files out of a DataTransfer that comes
// from another one. Adapted from Playwright's ElementHandle._drop.
function ({ files, text, point }) {
  const data = new DataTransfer();
  for (const { name, mimeType, base64, lastModifiedMs } of files) {
    const bytes = Uint8Array.from(atob(base64), c => c.charCodeAt(0));
    data.items.add(new File([bytes], name, { type: mimeType, lastModified: lastModifiedMs }));
  }
  for (const [type, value] of Object.entries(text))
    data.setData(type, value);
  const send = type => {
    const event = new DragEvent(type, {
      bubbles: true, cancelable: true, composed: true, clientX: point.x, clientY: point.y, dataTransfer: data,
    });
    return !EventTarget.prototype.dispatchEvent.call(this, event);
  };
  send('dragenter');
  if (!send('dragover')) {
    send('dragleave');
    return false;
  }
  send('drop');
  return true;
}
