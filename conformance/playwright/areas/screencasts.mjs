// As in ../../commands_screencasts_test.go.
import fs from 'node:fs/promises';

import harArea from './har.mjs';

export default tools => {
  const { harFile, fits } = harArea(tools).shared;
  const count = r => r.shared.cast?.frames.length ?? 0;

  async function seen(r) {
    if (!count(r))
      return { count: 0 };
    const last = r.shared.cast.frames.at(-1);
    const reader = await r.browser.newPage();
    const picture = await reader.evaluate(async data => {
      const image = await createImageBitmap(await (await fetch('data:image/jpeg;base64,' + data)).blob());
      const canvas = new OffscreenCanvas(image.width, image.height), context = canvas.getContext('2d');
      context.drawImage(image, 0, 0);
      const [r, g, b] = context.getImageData(image.width / 2, image.height / 2, 1, 1).data;
      const color = r > 185 && g < 70 && b < 70 ? 'red' : b > 185 && g < 70 && r < 70 ? 'blue' : r > 185 && g > 185 && b > 185 ? 'white' : 'other';
      return { width: image.width, height: image.height, color };
    }, last.data.toString('base64'));
    await reader.close();
    return { count: count(r), page: [last.viewportWidth, last.viewportHeight], ...picture };
  }

  async function start(r, o) {
    const options = {}, cast = r.shared.cast = { frames: [] };
    if (o.has('file')) {
      options.path = await harFile(r, o.get('file') + (o.has('mp4') ? '.mp4' : '.webm'));
      if (o.has('mp4'))
        cast.move = () => fs.rename(options.path, options.path.replace('.mp4', '.webm')); // as played looks for it
    }
    if (o.has('size')) {
      const [width, height] = o.get('size').split('x').map(Number);
      options.size = { width, height };
    }
    if (o.has('fps'))
      options.fps = +o.get('fps');
    if (o.has('pictures')) {
      const free = o.has('held') ? new Promise(f => cast.release = f) : undefined;
      options.onFrame = frame => {
        cast.frames.push(frame);
        return free;
      };
    }
    await r.page.screencast.start(options);
  }

  return {
    commands: {
      cast: async (r, a) => {
        const { screencast } = r.page, overlays = r.shared.overlays ??= {}, what = a.next();
        switch (what) {
          case 'start': return start(r, a.options());
          case 'stop':
            await screencast.stop();
            await r.shared.cast?.move?.();
            return;
          case 'seen': return fits(await seen(r), JSON.parse(a.rest()), 'the pictures');
          case 'quiet':
            for (let last = -1; last !== count(r);) {
              last = count(r);
              await new Promise(f => setTimeout(f, 1000));
            }
            return;
          case 'release': return r.shared.cast.release();
          case 'more': {
            const before = count(r);
            return r.soon(() => tools.equal(count(r) > before, true));
          }
          case 'actions': {
            const { noCursor, title, highlight, point, ...options } = JSON.parse(a.rest());
            overlays.actions = await screencast.showActions({ ...options, cursor: noCursor ? 'none' : 'pointer', style: { title, highlight, point } });
            return;
          }
          case 'overlay': {
            const name = a.next(), duration = +a.next();
            overlays[name] = await screencast.showOverlay(a.rest(), duration ? { duration } : {});
            return;
          }
          case 'remove': return overlays[a.next()].dispose();
          case 'hide': return screencast.hideOverlays();
          case 'show': return screencast.showOverlays();
          case 'chapter': {
            const duration = +a.next();
            return screencast.showChapter(a.next(), { description: a.next(), duration });
          }
        }
        throw new Error(`cast has no ${what}`);
      },
    },
  };
};
