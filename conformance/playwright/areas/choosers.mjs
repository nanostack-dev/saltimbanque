import fs from 'node:fs';
import path from 'node:path';

// As in ../../commands_choosers_test.go.
export default ({ duration, equal, filesOf, locate, temporary }) => ({
  prefixes: {
    chooser: async (r, a) => {
      const name = a.next(), options = {};
      for (let word = a.next(); word !== 'do'; word = a.next())
        options.timeout = duration(word.slice('timeout='.length));
      const chooser = r.page.waitForEvent('filechooser', options);
      chooser.catch(() => {});
      await r.copy().do(a);
      (r.shared.choosers ??= {})[name] = await chooser;
    },
  },
  commands: {
    choose: async (r, a) => {
      const chooser = r.shared.choosers[a.next()], o = a.options();
      await chooser.setFiles(await filesOf(r, o), o.timeout);
    },
    'chooser-takes': (r, a) => {
      const chooser = r.shared.choosers[a.next()];
      equal(chooser.isMultiple() ? 'many' : 'one', a.next());
      equal(chooser.page() === r.page, true);
    },
    'chooser-on': async (r, a) => {
      const chooser = r.shared.choosers[a.next()], want = JSON.parse(a.next());
      equal(await chooser.element().evaluate(new Function(`return (${a.rest()})`)()), want);
    },
    'upload-folder': async (r, a) => {
      const folder = path.join(fs.mkdtempSync(path.join(temporary, 'folder-')), 'file-upload-test');
      fs.mkdirSync(path.join(folder, 'sub-dir'), { recursive: true });
      fs.writeFileSync(path.join(folder, 'file1.txt'), 'file1 content');
      fs.writeFileSync(path.join(folder, 'sub-dir', 'really.txt'), 'sub-dir file content');
      await locate(r.at, a.next()).setInputFiles(folder);
    },
    'count-choosers': r => {
      r.shared.chooserCount = 0;
      r.page.on('filechooser', () => r.shared.chooserCount++);
    },
    choosers: (r, a) => {
      const n = Number(a.next());
      return r.soon(() => equal(r.shared.chooserCount, n));
    },
  },
});
