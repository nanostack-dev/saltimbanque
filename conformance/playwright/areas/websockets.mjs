// As in ../../commands_websockets_test.go.
export default ({ equal, matcher, parseLines, unquote }) => {
  const wanted = (r, word) => word.startsWith('regex:') ? matcher(word.slice('regex:'.length)) : word;
  const pathOf = (r, url) => url.replace(r.server.prefix.replace('http', 'ws'), '');
  const show = m => {
    const text = typeof m === 'string' ? m : 'binary ' + m.toString();
    return text.length > 100 ? `${text.length} characters` : text;
  };
  const message = word => word.startsWith('binary:') ? Buffer.from(word.slice('binary:'.length)) : word;

  // act runs one line of a route.
  function act(r, sides, a) {
    const note = text => { r.shared.events.push(text); }, word = a.next();
    switch (word) {
      case 'note':
        return note(unquote(a.rest()));
      case 'is': {
        const side = sides[a.next()], want = JSON.parse(a.next());
        return equal({ path: pathOf(r, side.url()), protocols: side.protocols() }, want);
      }
      case 'connect':
        sides.server = sides.page.connectToServer();
        return;
      case 'send': {
        const side = sides[a.next()];
        return side.send(message(unquote(a.next())));
      }
      case 'close': {
        const side = sides[a.next()], code = a.empty ? undefined : +a.next(), reason = a.empty ? undefined : unquote(a.rest());
        return side.close(code === undefined ? undefined : { code, reason });
      }
      case 'messages': {
        const from = a.next(), table = JSON.parse(a.next());
        return sides[from].onMessage(m => {
          const what = table[m] ?? table['*'] ?? '', [to, text] = what.split(/ (.*)/s);
          if (what === 'note')
            note(`${from} ${show(m)}`);
          else if (to)
            sides[to].send(text === undefined ? m : message(text));
        });
      }
      case 'closed': {
        const from = a.next(), to = a.empty ? undefined : a.next();
        return sides[from].onClose((code, reason) => {
          note(`${from} closed ${code ?? 'gone'} ${reason ?? ''}`.trim());
          if (to)
            void sides[to].close({ code, reason });
        });
      }
      default:
        throw new Error(`a WebSocket does not know ${word}`);
    }
  }

  return {
    commands: {
      sockets: r => {
        const note = text => { r.shared.events.push(text); };
        r.page.on('websocket', ws => {
          r.shared.socket = ws;
          note(`open ${pathOf(r, ws.url())}`);
          ws.on('framesent', ({ payload }) => note(`sent ${show(payload)}`));
          ws.on('framereceived', ({ payload }) => note(`received ${show(payload)}`));
          ws.on('socketerror', text => note(`error ${text}`));
          ws.on('close', s => note(`close ${s.isClosed()}`));
        });
      },
      'next-frame': async (r, a) => {
        const { payload } = await r.shared.socket.waitForEvent(a.next() === 'sent' ? 'framesent' : 'framereceived');
        equal(show(payload), unquote(a.next()));
      },
      'mock-socket': async (r, a) => {
        const who = r[a.next()], pattern = wanted(r, unquote(a.next())), name = a.option('name');
        const lines = parseLines(a.rest().split('\n')), Args = a.constructor;
        await who.routeWebSocket(pattern, page => {
          const sides = { page };
          (r.shared.sockets ??= {})[name] = sides;
          for (const line of lines)
            act(r, sides, new Args(line.text, null));
        });
      },
      socket: (r, a) => act(r, r.shared.sockets[a.next()], a),
    },
    options: {
      base: baseURL => ({ baseURL }),
    },
  };
};
