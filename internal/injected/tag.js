// Adds a script or a style sheet to the page, in its own world, and waits until it is there.
async function (name, address, content, type) {
  const tag = document.createElement(name === 'script' ? 'script' : address ? 'link' : 'style');
  let refused = '';
  // The browser tells this in a task of its own.
  const onViolation = e => {
    if (e.disposition === 'enforce' && (e.target === tag || address && e.blockedURI === (tag.src || tag.href)))
      refused = `the content security policy of the page forbids it: ${e.violatedDirective}. The option BypassCSP turns the policy off`;
  };
  document.addEventListener('securitypolicyviolation', onViolation, true);
  const turn = () => new Promise(done => {
    const { port1, port2 } = new MessageChannel();
    port1.onmessage = () => { port1.close(); done(); };
    port2.postMessage(null);
  });
  const loaded = new Promise((done, failed) => {
    tag.onload = done;
    tag.onerror = () => failed(new Error(address ? `cannot load ${tag.src || tag.href}` : `the page refuses the ${name}`));
  });
  if (type)
    tag.type = type;
  if (name === 'script' && address) {
    tag.src = address;
  } else if (address) {
    tag.rel = 'stylesheet';
    tag.href = address;
  } else {
    tag.append(content);
  }
  try {
    (document.head || document.documentElement).append(tag);
    if (address || name === 'style')
      await loaded;
    else
      await turn(); // a script in the page runs at once, and nothing tells that it did
  } catch (e) {
    await turn();
    throw refused ? new Error(refused) : e;
  } finally {
    document.removeEventListener('securitypolicyviolation', onViolation, true);
  }
  if (refused)
    throw new Error(refused);
}
