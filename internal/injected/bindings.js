// Runs in the page's own world, before its scripts, for each function that Go gives to a
// page. All of them share the one function that the driver puts under key, which only sends
// a text. Adapted from Playwright's BindingsController.
function (key, name, hidden, longest) {
  if (typeof globalThis[key] === 'function') {
    // The page can replace all of these later, and the methods of arrays and maps.
    const send = globalThis[key], { stringify } = JSON, NativePromise = Promise, NativeError = Error;
    const functions = Object.create(null), waiting = Object.create(null);
    let last = 0;
    const controller = {
      add(name, hidden) {
        const quoted = stringify(name);
        functions[name] = (...args) => new NativePromise((resolve, reject) => {
          // Each argument by itself, because a page can give arrays a toJSON.
          let list = '';
          for (let i = 0; i < args.length; i++) {
            let text;
            try {
              text = stringify(args[i]);
            } catch (e) {
              throw new NativeError(`argument ${i + 1} of ${name} is no JSON value: ${e && e.message}`);
            }
            list += (i ? ',' : '') + (text === undefined ? 'null' : text);
          }
          const text = `{"name":${quoted},"number":${++last},"args":[${list}]}`;
          if (text.length > longest)
            throw new NativeError(`the arguments of ${name} have more than ${longest} characters`);
          waiting[last] = { resolve, reject };
          send(text);
        });
        if (!hidden)
          globalThis[name] = functions[name];
      },
      remove(name) {
        if (globalThis[name] === functions[name])
          delete globalThis[name];
        delete functions[name];
      },
      // post is for a script that does not wait for an answer.
      post: send,
      // call is for our own scripts, whose functions the page does not see.
      call: (name, ...args) => functions[name](...args),
      answer(number, error, value) {
        const { resolve, reject } = waiting[number];
        delete waiting[number];
        if (error === null)
          resolve(value);
        else
          reject(new NativeError(error));
      },
    };
    Object.defineProperty(globalThis, key, { value: controller, enumerable: false });
  }
  globalThis[key].add(name, hidden);
}
