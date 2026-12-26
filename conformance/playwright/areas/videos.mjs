// As in ../../commands_videos_test.go.
import fs from 'node:fs';
import { fileURLToPath } from 'node:url';

import harArea from './har.mjs';

const play = fs.readFileSync(fileURLToPath(new URL('../../../internal/testserver/assets/play.js', import.meta.url)), 'utf8');

export default tools => {
  const { harFile, fits } = harArea(tools).shared;
  return {
    options: {
      video: value => {
        const [size, fps] = value.split('@'), [width, height] = size.split('x').map(Number);
        return { recordVideo: { ...(size === 'page' ? {} : { size: { width, height } }), ...(fps ? { fps: +fps } : {}) } };
      },
    },
    commands: {
      paint: async (r, a) => {
        for (const color of a.rest().split(' ')) {
          await r.page.evaluate(color => new Promise(ok => {
            document.body.style.background = color;
            requestAnimationFrame(() => setTimeout(ok, 500));
          }), color);
        }
      },
      video: async (r, a) => {
        const what = a.next(), video = r.page.video();
        switch (what) {
          case 'none': tools.equal(video, null); break;
          case 'save': await video.saveAs(await harFile(r, a.next() + '.webm')); break;
          case 'delete': await video.delete(); break;
          default: throw new Error(`video has no ${what}`);
        }
      },
      played: async (r, a) => {
        const file = await harFile(r, a.next() + '.webm'), want = JSON.parse(a.rest());
        const player = await r.browser.newPage();
        await player.setContent('<input type=file>');
        await player.setInputFiles('input', file);
        const got = await player.locator('input').evaluate((input, script) => eval(script)(input), play);
        await player.close();
        fits(got, want, 'the video');
      },
    },
  };
};
