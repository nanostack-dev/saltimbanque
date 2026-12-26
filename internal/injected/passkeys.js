// Runs in the page's own world, before its scripts. It answers navigator.credentials for
// passkeys: Go has the keys and signs. Adapted from Playwright's webAuthn.ts.
function (key, name) {
  // The page can replace all of these later.
  const { call } = globalThis[key], { origin } = globalThis;
  const NativePromise = Promise, NativeException = DOMException, Bytes = Uint8Array, encode = btoa, decode = atob;
  const { create, assign, defineProperty, entries } = Object, char = String.fromCharCode;

  // navigator.credentials is only there on https and on this machine.
  if (!navigator.credentials)
    defineProperty(navigator, 'credentials', { configurable: true, writable: true, value: { create: async () => null, get: async () => null } });
  const container = navigator.credentials;

  const toText = data => {
    let text = '';
    if (data)
      for (const byte of data.buffer ? new Bytes(data.buffer, data.byteOffset, data.byteLength) : new Bytes(data))
        text += char(byte);
    return encode(text).replace(/\+/g, '-').replace(/\//g, '_').replace(/=/g, '');
  };
  const toBuffer = text => {
    const plain = decode(text.replace(/-/g, '+').replace(/_/g, '/')), bytes = new Bytes(plain.length);
    for (let i = 0; i < plain.length; i++)
      bytes[i] = plain.charCodeAt(i);
    return bytes.buffer;
  };
  // An object with the class of the browser, so that instanceof works.
  const instance = (type, fields, methods) => {
    const object = create(type ? type.prototype : Object.prototype);
    for (const [name, value] of entries(fields))
      defineProperty(object, name, { value, enumerable: true, configurable: true });
    return assign(object, methods);
  };
  const { PublicKeyCredential, AuthenticatorAttestationResponse, AuthenticatorAssertionResponse } = globalThis;
  const passkey = (id, response, json) => {
    const shared = { id, type: 'public-key', authenticatorAttachment: 'platform' };
    return instance(PublicKeyCredential, { ...shared, rawId: toBuffer(id), response }, {
      getClientExtensionResults: () => ({}),
      toJSON: () => ({ ...shared, rawId: id, clientExtensionResults: {}, response: json }),
    });
  };

  // ask waits for Go, or for the page to give up.
  const ask = async (request, { signal, mediation }) => {
    if (signal && signal.aborted)
      throw signal.reason;
    const given = signal && new NativePromise((_, reject) => signal.addEventListener('abort', () => reject(signal.reason), { once: true }));
    const until = work => given ? NativePromise.race([work, given]) : work;
    const { failure, message, ...answer } = await until(call(name, { ...request, sealed: origin === 'null' }));
    if (!failure)
      return answer;
    // The browser would offer passkeys in a field of the form, and there is none to offer.
    if (mediation === 'conditional' && failure === 'NotAllowedError')
      await until(new NativePromise(() => {}));
    throw new NativeException(message, failure);
  };
  const ids = list => [...(list || [])].map(c => toText(c.id));

  const native = { create: container.create.bind(container), get: container.get.bind(container) };
  container.create = async function create(options) {
    const p = options && options.publicKey;
    if (!p)
      return native.create(options);
    const { id, ...texts } = await ask({
      create: true,
      challenge: toText(p.challenge),
      rpId: p.rp && p.rp.id || '',
      user: toText(p.user && p.user.id),
      algorithms: [...(p.pubKeyCredParams || [])].map(a => a.alg),
      ids: ids(p.excludeCredentials),
      hidden: !/^(required|preferred)$/.test(p.authenticatorSelection && p.authenticatorSelection.residentKey),
    }, options);
    const data = { transports: ['internal'], publicKeyAlgorithm: -7 };
    return passkey(id, instance(AuthenticatorAttestationResponse, {
      clientDataJSON: toBuffer(texts.clientDataJSON),
      attestationObject: toBuffer(texts.attestationObject),
    }, {
      getTransports: () => [...data.transports],
      getAuthenticatorData: () => toBuffer(texts.authenticatorData),
      getPublicKey: () => toBuffer(texts.publicKey),
      getPublicKeyAlgorithm: () => data.publicKeyAlgorithm,
    }), { ...texts, ...data });
  };
  container.get = async function get(options) {
    const p = options && options.publicKey;
    if (!p)
      return native.get(options);
    const { id, ...texts } = await ask({ challenge: toText(p.challenge), rpId: p.rpId || '', ids: ids(p.allowCredentials) }, options);
    const fields = { userHandle: null };
    for (const [name, text] of entries(texts))
      fields[name] = toBuffer(text);
    return passkey(id, instance(AuthenticatorAssertionResponse, fields), texts);
  };
  if (PublicKeyCredential) {
    PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable = async () => true;
    PublicKeyCredential.isConditionalMediationAvailable = async () => true;
  }
}
