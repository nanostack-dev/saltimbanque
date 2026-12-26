// As in ../../commands_pictures_test.go.
export default ({ equal, locate }) => {
  const pictureOptions = (r, o) => {
    const options = { ...o.timeout }, masks = o.list.filter(p => p[0] === 'mask');
    if (masks.length)
      options.mask = masks.map(p => locate(r.at, p[1]));
    for (const [key, value] of o.list) {
      switch (key) {
        case 'full': options.fullPage = true; break;
        case 'clip': {
          const [x, y, width, height] = value.split(',').map(Number);
          options.clip = { x, y, width, height };
          break;
        }
        case 'colour': options.maskColor = value; break;
        case 'style': options.style = value; break;
        case 'animations': options.animations = value === 'on' ? 'allow' : 'disabled'; break;
        case 'caret': options.caret = 'initial'; break;
        case 'transparent': options.omitBackground = true; break;
        case 'css': options.scale = 'css'; break;
      }
    }
    return options;
  };

  // Decodes a picture in a page of its own.
  const decode = async (r, data, points) => {
    const page = await r.context.newPage();
    try {
      return await page.evaluate(async ([base64, points]) => {
        const image = await createImageBitmap(await (await fetch('data:image/png;base64,' + base64)).blob());
        const canvas = new OffscreenCanvas(image.width, image.height).getContext('2d');
        canvas.drawImage(image, 0, 0);
        return { size: `${image.width}x${image.height}`, colours: points.map(([x, y]) => [...canvas.getImageData(x, y, 1, 1).data]) };
      }, [data.toString('base64'), points]);
    } finally {
      await page.close();
    }
  };

  const pictureOf = (r, name) => {
    if (!r.shared.pictures[name])
      throw new Error(`no picture has the name ${name}`);
    return r.shared.pictures[name];
  };

  return {
    commands: {
      picture: async (r, a) => {
        const o = a.options();
        const type = o.has('jpeg') ? 'jpeg' : o.has('webp') ? 'webp' : 'png';
        const data = await (o.has('on') ? locate(r.at, o.get('on')) : r.page).screenshot({
          ...pictureOptions(r, o), type, ...(type === 'png' ? {} : { quality: Number(o.get(type)) }),
        });
        const wanted = o.list.filter(p => p[0] === 'pixel' || p[0] === 'alpha').map(([key, value]) => [key, ...value.split(',')]);
        const image = wanted.length || o.has('size') ? await decode(r, data, wanted.map(([, x, y]) => [+x, +y])) : null;
        for (const [key, value] of o.list) {
          switch (key) {
            case 'save': r.shared.pictures[value] = data; break;
            case 'same':
            case 'differs':
              if (data.equals(pictureOf(r, value)) !== (key === 'same'))
                throw new Error(`${key}=${value} is wrong`);
              break;
            case 'smaller':
              if (data.length >= pictureOf(r, value).length)
                throw new Error(`it has ${data.length} bytes`);
              break;
            case 'lossless': equal(data.includes('VP8L'), value === 'true'); break;
            case 'size': equal(image.size, value); break;
          }
        }
        wanted.forEach(([key, x, y, value], i) => {
          const got = image.colours[i];
          if (key === 'alpha')
            return equal(got[3], +value);
          const n = parseInt(value.slice(1), 16);
          if (![n >> 16, n >> 8 & 255, n & 255].every((c, j) => Math.abs(c - got[j]) <= 2))
            throw new Error(`pixel ${x},${y} is ${got}, want ${value}`);
        });
      },

      // toHaveScreenshot works in the test runner only. This is what it does, see
      // packages/playwright/src/matchers/toMatchSnapshot.ts.
      looks: async (r, a) => {
        const target = a.next();
        let isNot = false, name = a.next();
        if (name === 'not') {
          isNot = true;
          name = a.next();
        }
        const o = a.options(), limits = {};
        for (const [key, option] of [['threshold', 'threshold'], ['pixels', 'maxDiffPixels'], ['ratio', 'maxDiffPixelRatio']]) {
          if (o.has(key))
            limits[option] = Number(o.get(key));
        }
        const { errorMessage } = await r.page._expectScreenshot({
          animations: 'disabled', caret: 'hide', timeout: 5000, type: 'png', ...pictureOptions(r, o), ...limits, isNot, expected: pictureOf(r, name),
          ...(target === 'page' ? {} : { locator: locate(r.at, target) }),
        });
        if (errorMessage)
          throw new Error(`expect(page).toHaveScreenshot(expected) failed: ${errorMessage}`);
      },
    },
  };
};
