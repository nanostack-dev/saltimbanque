// As in ../../commands_persistent_test.go.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const assets = fileURLToPath(new URL('../../../internal/testserver/assets/playwright/', import.meta.url));

export default ({ full, playwright, program, settingsOf, temporary }) => ({
  commands: {
    persistent: async (r, a) => {
      const profile = a.next(), options = a.options(), args = [];
      const dir = profile === 'temporary' ? '' : path.join(r.shared.profiles ??= fs.mkdtempSync(path.join(temporary, 'profiles-')), profile);
      if (options.has('arg'))
        args.push(options.get('arg'));
      const launch = { ...program };
      if (options.has('extension')) {
        const extension = path.join(assets, 'extension-mv3-' + options.get('extension'));
        args.push('--disable-extensions-except=' + extension, '--load-extension=' + extension);
        Object.assign(launch, full ? { executablePath: full } : { executablePath: undefined, channel: 'chromium' });
      }
      const { navigationTimeout, ...own } = await settingsOf(options);
      const context = await playwright.chromium.launchPersistentContext(dir, { ...launch, ...own, args });
      r.shared.contexts.push(context);
      r.browser = context.browser();
      r.use(context, context.pages()[0], navigationTimeout);
    },
    'other-context': (r, a) => r.openContext(a.options()),
  },
});
