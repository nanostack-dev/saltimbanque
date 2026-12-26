// Runs in the world of the page, whose own properties no other world sees. Go sends the
// wanted value as JSON, so a time comes as a text.
function(path, want) {
  const equal = (a, b) => {
    if (a === b)
      return true;
    if (a instanceof Date)
      return typeof b === 'string' && /^\d{4}-\d\d-\d\dT/.test(b) && a.getTime() === Date.parse(b);
    if (!a || !b || typeof a !== 'object' || typeof b !== 'object' || Array.isArray(a) !== Array.isArray(b))
      return false;
    // A Map, for example, has no keys and is not {}.
    const proto = Object.getPrototypeOf(a);
    if (!Array.isArray(a) && proto !== null && proto !== Object.prototype)
      return false;
    const keys = Object.keys(a);
    return a.length === b.length && keys.length === Object.keys(b).length &&
        keys.every(key => Object.prototype.hasOwnProperty.call(b, key) && equal(a[key], b[key]));
  };
  const show = value => {
    let text;
    if (typeof value === 'string' || value && typeof value === 'object') {
      try {
        text = JSON.stringify(value);
      } catch {} // it holds itself
    }
    return (text === undefined ? String(value) : text).slice(0, 1000);
  };
  try {
    let value = this;
    for (const key of path.split('.')) {
      if (value === null || value === undefined || !(key in Object(value)))
        return { status: 'unmet', holds: false, received: null };
      value = value[key];
    }
    return { status: 'unmet', holds: equal(value, want), received: show(value) };
  } catch (e) {
    return { status: 'notready', reason: 'the page fails when somebody reads it: ' + e };
  }
}
