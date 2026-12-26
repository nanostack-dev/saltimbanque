// Runs in the page's own world, before its scripts, while Go routes WebSockets. The class
// takes the place of WebSocket: Go plays the server, or opens the real connection, or lets
// all of it pass. Adapted from Playwright's webSocketMock.
function (binding, key, longest) {
  if (globalThis[key])
    return;
  // The page can replace all of these later.
  const post = typeof globalThis[binding] === 'function' ? globalThis[binding] : globalThis[binding].post;
  const { stringify } = JSON, { atob, btoa, Blob, ArrayBuffer, Uint8Array, DOMException, Event, CloseEvent, MessageEvent, URL, TextEncoder } = globalThis;
  const Native = globalThis.WebSocket, fromCharCode = String.fromCharCode;
  const sockets = new Map();
  let last = 0, orders;

  const tell = (id, type, more) => post(stringify({ socket: { id, type, ...more } }));

  // A text that is too long for one call goes in parts.
  const tellMessage = (id, type, data, binary) => {
    while (data.length > longest) {
      const end = longest - /[\uD800-\uDBFF]/.test(data[longest - 1]); // not between the halves of a character
      tell(id, type, { data: data.slice(0, end), binary, more: true });
      data = data.slice(end);
    }
    tell(id, type, { data, binary });
  };

  const toBase64 = bytes => {
    let text = '';
    for (let i = 0; i < bytes.length; i += 8192)
      text += fromCharCode(...bytes.subarray(i, i + 8192));
    return btoa(text);
  };

  const toBytes = text => Uint8Array.from(atob(text), c => c.charCodeAt(0)).buffer;

  // 1005 stands for a close without a code. No script may send it.
  const closeNative = (ws, code, reason) => code === 1005 ? ws.close() : ws.close(code, reason);

  class Socket extends EventTarget {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSING = 2;
    static CLOSED = 3;

    #id = ++last;
    #url;
    #protocols;
    #state = 0;
    #binaryType = 'blob';
    #listeners = {};
    #real; // the connection to the server, if there is one
    #passing = false; // Go has no route for it
    #early = []; // messages for a server that is not connected yet
    #reading; // a Blob: what follows has to wait for it

    constructor(url, protocols = []) {
      super();
      try {
        this.#url = new URL(url, document.baseURI);
      } catch {
        throw new DOMException(`Failed to construct 'WebSocket': The URL '${url}' is invalid.`, 'SyntaxError');
      }
      this.#url.protocol = this.#url.protocol.replace(/^http/, 'ws');
      if (!/^wss?:$/.test(this.#url.protocol))
        throw new DOMException(`Failed to construct 'WebSocket': The URL's scheme must be either 'http', 'https', 'ws', or 'wss'. '${this.#url.protocol.slice(0, -1)}' is not allowed.`, 'SyntaxError');
      if (this.#url.hash)
        throw new DOMException(`Failed to construct 'WebSocket': The URL contains a fragment identifier ('${this.#url.hash.slice(1)}'). Fragment identifiers are not allowed in WebSocket URLs.`, 'SyntaxError');
      this.#protocols = typeof protocols === 'string' ? [protocols] : Array.from(protocols, String);
      if (new Set(this.#protocols).size !== this.#protocols.length || this.#protocols.some(p => !/^[!#$%&'*+\-.^`|~\w]+$/.test(p)))
        throw new DOMException(`Failed to construct 'WebSocket': The subprotocols '${this.#protocols}' are invalid, or not different from each other.`, 'SyntaxError');
      sockets.set(this.#id, this);
      tell(this.#id, 'open', { url: this.url, protocols: this.#protocols.join(' ') });
    }

    get url() { return this.#url.href; }
    get readyState() { return this.#state; }
    get bufferedAmount() { return this.#real ? this.#real.bufferedAmount : 0; }
    get extensions() { return this.#real ? this.#real.extensions : ''; }
    get protocol() {
      if (this.#real)
        return this.#real.protocol;
      return this.#state ? this.#protocols[0] || '' : '';
    }

    get binaryType() { return this.#binaryType; }
    set binaryType(type) {
      if (type !== 'blob' && type !== 'arraybuffer')
        return;
      this.#binaryType = type;
      if (this.#passing)
        this.#real.binaryType = type;
    }

    get onopen() { return this.#listeners.open || null; }
    set onopen(fn) { this.#listen('open', fn); }
    get onmessage() { return this.#listeners.message || null; }
    set onmessage(fn) { this.#listen('message', fn); }
    get onerror() { return this.#listeners.error || null; }
    set onerror(fn) { this.#listen('error', fn); }
    get onclose() { return this.#listeners.close || null; }
    set onclose(fn) { this.#listen('close', fn); }

    #listen(type, fn) {
      if (this.#listeners[type])
        this.removeEventListener(type, this.#listeners[type]);
      this.#listeners[type] = typeof fn === 'function' ? fn : null;
      if (this.#listeners[type])
        this.addEventListener(type, fn);
    }

    send(message) {
      if (this.#state === 0)
        throw new DOMException(`Failed to execute 'send' on 'WebSocket': Still in CONNECTING state.`, 'InvalidStateError');
      if (this.#state !== 1)
        return;
      if (this.#passing) {
        this.#real.send(message);
        return;
      }
      if (message instanceof Blob) {
        const bytes = message.arrayBuffer();
        this.#inOrder(async () => tellMessage(this.#id, 'fromPage', toBase64(new Uint8Array(await bytes)), true));
      } else if (message instanceof ArrayBuffer) {
        const text = toBase64(new Uint8Array(message));
        this.#inOrder(() => tellMessage(this.#id, 'fromPage', text, true));
      } else if (ArrayBuffer.isView(message)) {
        const text = toBase64(new Uint8Array(message.buffer, message.byteOffset, message.byteLength));
        this.#inOrder(() => tellMessage(this.#id, 'fromPage', text, true));
      } else {
        this.#inOrder(() => tellMessage(this.#id, 'fromPage', String(message), false));
      }
    }

    // inOrder runs fn now, or after what a Blob holds up.
    #inOrder(fn) {
      if (!this.#reading) {
        const reading = fn();
        if (reading)
          this.#wait(reading);
        return;
      }
      this.#wait(this.#reading.then(fn));
    }

    #wait(reading) {
      this.#reading = reading;
      reading.then(() => {
        if (this.#reading === reading)
          this.#reading = undefined;
      });
    }

    close(code, reason = '') {
      if (code !== undefined && code !== 1000 && !(code >= 3000 && code <= 4999))
        throw new DOMException(`Failed to execute 'close' on 'WebSocket': The close code must be either 1000, or between 3000 and 4999. ${code} is neither.`, 'InvalidAccessError');
      if (new TextEncoder().encode(reason).length > 123)
        throw new DOMException(`Failed to execute 'close' on 'WebSocket': The close reason must not be greater than 123 UTF-8 bytes.`, 'SyntaxError');
      if (this.#state > 1)
        return;
      this.#state = 2;
      if (this.#passing)
        closeNative(this.#real, code ?? 1005, reason);
      else
        this.#inOrder(() => tell(this.#id, 'pageClosed', { code: code ?? 1005, reason: String(reason) }));
    }

    #connect() {
      let ws;
      try {
        ws = new Native(this.url, this.#protocols);
      } catch (e) { // the page may not open this address
        console.error(e);
        this.#fail();
        this.#serverClosed(1006, '', false);
        return;
      }
      this.#real = ws;
      ws.binaryType = this.#passing ? this.#binaryType : 'arraybuffer';
      ws.onopen = () => {
        for (const message of this.#early.splice(0))
          ws.send(message);
        this.#opened();
      };
      ws.onmessage = event => {
        if (this.#passing)
          this.#deliver(event.data);
        else if (typeof event.data === 'string')
          tellMessage(this.#id, 'fromServer', event.data, false);
        else
          tellMessage(this.#id, 'fromServer', toBase64(new Uint8Array(event.data)), true);
      };
      ws.onerror = () => this.#fail();
      ws.onclose = event => this.#serverClosed(event.code, event.reason, event.wasClean);
      if (this.#passing && this.#state === 2) // the page did not wait
        ws.close();
    }

    #fail() { this.dispatchEvent(new Event('error')); }

    #serverClosed(code, reason, clean) {
      this.#early = [];
      if (this.#passing)
        this.#closePage(code, reason, clean);
      else
        tell(this.#id, 'serverClosed', { code, reason });
      this.#forget();
    }

    #opened() {
      if (this.#state === 0) {
        this.#state = 1;
        this.dispatchEvent(new Event('open'));
      }
    }

    #deliver(data) {
      if (this.#state === 1)
        this.dispatchEvent(new MessageEvent('message', { data, origin: this.#url.origin }));
    }

    #closePage(code, reason, clean = code !== 1006) {
      if (this.#state === 3)
        return;
      this.#state = 3;
      this.dispatchEvent(new CloseEvent('close', { code, reason, wasClean: clean }));
      this.#forget();
    }

    // forget lets go of a socket that Go can do nothing with any more.
    #forget() {
      if (this.#state === 3 && (!this.#real || this.#real.readyState === 3))
        sockets.delete(this.#id);
    }

    // What Go calls. It answers 'open' with 'pass', or with 'opened' after the handler.
    static {
      orders = {
        pass: s => {
          s.#passing = true;
          s.#connect();
        },
        connect: s => s.#connect(),
        opened: s => s.#opened(),
        sendToPage: (s, data, binary) => {
          s.#opened();
          const bytes = binary && toBytes(data);
          s.#deliver(!binary ? data : s.#binaryType === 'blob' ? new Blob([bytes]) : bytes);
        },
        sendToServer: (s, data, binary) => {
          const message = binary ? toBytes(data) : data;
          if (s.#real && s.#real.readyState === 0)
            s.#early.push(message);
          else if (s.#real)
            s.#real.send(message);
        },
        closePage: (s, code, reason) => s.#closePage(code, reason),
        closeServer: (s, code, reason) => {
          if (s.#real)
            closeNative(s.#real, code, reason);
        },
      };
    }
  }

  for (const name of ['CONNECTING', 'OPEN', 'CLOSING', 'CLOSED'])
    Object.defineProperty(Socket.prototype, name, { value: Socket[name], enumerable: true });
  Object.defineProperty(Socket.prototype, Symbol.toStringTag, { value: 'WebSocket', configurable: true });
  Object.defineProperty(Socket, 'name', { value: 'WebSocket' });
  globalThis.WebSocket = Socket;
  Object.defineProperty(globalThis, key, { value: (id, order, ...args) => {
    const socket = sockets.get(id);
    if (socket)
      orders[order](socket, ...args);
  }, enumerable: false });
}
