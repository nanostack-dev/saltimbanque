// As in ../../commands_elements_test.go.
export default ({ assetFile, duration, equal, locate, matcher, unquote }) => {
  const pointOf = word => {
    const [x, y] = word.split(',').map(Number);
    return { x, y };
  };
  const methods = { 'select-text': 'selectText' };

  const gestureOptions = o => {
    const options = { ...o.timeout };
    for (const [key, value] of o.list) {
      switch (key) {
        case 'from': options.sourcePosition = pointOf(value); break;
        case 'at': options.position = pointOf(value); break;
        case 'button': options.button = value; break;
        case 'count': options.clickCount = Number(value); break;
        case 'delay': options.delay = duration(value); break;
        case 'steps': options.steps = Number(value); break;
        case 'noscroll': options.scroll = 'none'; break;
        case 'nowait': options.noWaitAfter = true; break;
        case 'force': options.force = true; break;
        case 'trial': options.trial = true; break;
        case 'modifiers': options.modifiers = value.split('+'); break;
      }
    }
    return options;
  };
  // An option of Go is one here too, but Option is a plain text.
  const choiceOf = ({ option, ...others }) => option === undefined ? others : option;

  return {
    commands: {
      // Playwright has only the mouse for it.
      'drag-by': async (r, a) => {
        const target = locate(r.at, a.next()), by = pointOf(a.next()), o = a.options();
        const box = await target.boundingBox();
        const from = o.has('from') ? pointOf(o.get('from')) : { x: box.width / 2, y: box.height / 2 };
        await target.hover({ position: from });
        await r.page.mouse.down();
        await r.page.mouse.move(box.x + from.x + by.x, box.y + from.y + by.y);
        await r.page.mouse.up();
      },
      'drag-steps': (r, a) => locate(r.at, a.next()).dragTo(locate(r.at, a.next()), { steps: Number(a.next()) }),
      act: async (r, a) => {
        const name = a.next(), target = locate(r.at, a.next());
        await target[methods[name] || name](gestureOptions(a.options()));
      },
      'press-slowly': (r, a) => locate(r.at, a.next()).press(unquote(a.next()), { delay: duration(a.next()) }),
      'type-slowly': (r, a) => locate(r.at, a.next()).pressSequentially(unquote(a.next()), { delay: duration(a.next()) }),
      'set-checked': (r, a) => locate(r.at, a.next()).setChecked(a.next() === 'true'),
      drop: async (r, a) => {
        const target = locate(r.at, a.next()), o = a.options();
        const files = [], paths = [], data = {};
        for (const [key, value] of o.list) {
          const parts = value.split(':');
          if (key === 'file')
            files.push({ name: parts[0], mimeType: parts[1], buffer: Buffer.from(parts.slice(2).join(':')) });
          if (key === 'path')
            paths.push(await assetFile(r, value));
          if (key === 'text')
            data[parts[0]] = parts.slice(1).join(':');
        }
        const all = files.length ? files : paths;
        await target.drop({ ...(all.length ? { files: all } : {}), ...(Object.keys(data).length ? { data } : {}) }, gestureOptions(o));
      },
      pick: async (r, a) => {
        const target = locate(r.at, a.next()), choices = JSON.parse(a.next()).map(choiceOf), o = a.options();
        const got = await target.selectOption(choices, o.timeout);
        if (o.has('returns'))
          equal(got, matcher(o.get('returns')));
      },
      'want-all': async (r, a) => {
        const target = locate(r.at, a.next()), want = JSON.parse(a.next());
        equal(await target.evaluateAll(new Function('all', `return (${a.rest()}\n)(all)`)), want);
      },
      texts: async (r, a) => equal(await locate(r.at, a.next()).allTextContents(), matcher(a.next())),

      'key-down': (r, a) => r.page.keyboard.down(unquote(a.next())),
      'key-up': (r, a) => r.page.keyboard.up(unquote(a.next())),
      insert: (r, a) => r.page.keyboard.insertText(unquote(a.next())),
      'mouse-move': (r, a) => {
        const { x, y } = pointOf(a.next());
        return r.page.mouse.move(x, y, gestureOptions(a.options()));
      },
      'mouse-down': (r, a) => r.page.mouse.down(gestureOptions(a.options())),
      'mouse-up': (r, a) => r.page.mouse.up(gestureOptions(a.options())),
      'mouse-click': (r, a) => {
        const { x, y } = pointOf(a.next());
        return r.page.mouse.click(x, y, gestureOptions(a.options()));
      },
      'mouse-dblclick': (r, a) => {
        const { x, y } = pointOf(a.next());
        return r.page.mouse.dblclick(x, y, gestureOptions(a.options()));
      },
      'touch-tap': (r, a) => {
        const { x, y } = pointOf(a.next());
        return r.page.touchscreen.tap(x, y);
      },
    },
  };
};
