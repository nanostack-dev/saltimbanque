package conformance

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg" // for image.Decode
	_ "image/png"
	"strconv"
	"strings"

	"github.com/nanostack-dev/saltimbanque"
)

func init() {
	register(area{commands: map[string]func(*runner, *args){
		// picture [on=LOCATOR] [save=NAME] [same=NAME] [differs=NAME] [size=WxH] [alpha=X,Y,N]
		// [pixel=X,Y,#rrggbb] [jpeg=N] [webp=N] [smaller=NAME] [lossless=true|false] [timeout=]
		// and the options of pictureOptions
		"picture": (*runner).picture,
		// looks page|LOCATOR [not] NAME [threshold=] [pixels=] [ratio=] [timeout=] and the options of
		// pictureOptions compares with a picture that "picture save=" took.
		"looks": func(r *runner, a *args) {
			target, isNot := a.next(), false
			name := a.next()
			if name == "not" {
				isNot, name = true, a.next()
			}
			o := a.options()
			opts := toCompare(r.pictureOptions(o))
			for _, p := range o {
				switch p.key {
				case "threshold":
					opts = append(opts, saltimbanque.Threshold(parseFloat(p.value)))
				case "pixels":
					opts = append(opts, saltimbanque.MaxDiffPixels(atoi(p.value)))
				case "ratio":
					opts = append(opts, saltimbanque.MaxDiffRatio(parseFloat(p.value)))
				}
			}
			ctx, cancel := r.limited(o)
			defer cancel()
			want := r.pictureOf(name)
			if target == "page" {
				e := saltimbanque.ExpectPage(r.page)
				if isNot {
					e = e.Not()
				}
				check(e.ToHaveScreenshot(ctx, want, opts...))
				return
			}
			e := saltimbanque.Expect(locate(r.at(), target))
			if isNot {
				e = e.Not()
			}
			check(e.ToHaveScreenshot(ctx, want, opts...))
		},
	}})
}

func toCompare(opts []saltimbanque.PictureOption) []saltimbanque.CompareOption {
	list := make([]saltimbanque.CompareOption, len(opts))
	for i, o := range opts {
		list[i] = o
	}
	return list
}

func parseFloat(text string) float64 {
	f, err := strconv.ParseFloat(text, 64)
	check(err)
	return f
}

func (r *runner) pictureOf(name string) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pictures[name] == nil {
		failf("no picture has the name %s", name)
	}
	return r.pictures[name]
}

// pictureOptions reads [full] [clip=X,Y,W,H] [mask=LOCATOR] [colour=] [style=]
// [animations=on|off] [caret] [transparent] [css].
func (r *runner) pictureOptions(o options) []saltimbanque.PictureOption {
	var opts []saltimbanque.PictureOption
	for _, p := range o {
		switch p.key {
		case "full":
			opts = append(opts, saltimbanque.FullPage())
		case "clip":
			var n [4]float64
			for i, text := range strings.Split(p.value, ",") {
				n[i] = parseFloat(text)
			}
			opts = append(opts, saltimbanque.Clip(saltimbanque.Rect{X: n[0], Y: n[1], Width: n[2], Height: n[3]}))
		case "mask":
			opts = append(opts, saltimbanque.Mask(locate(r.at(), p.value)))
		case "colour":
			opts = append(opts, saltimbanque.MaskColor(p.value))
		case "style":
			opts = append(opts, saltimbanque.Style(p.value))
		case "animations":
			opts = append(opts, saltimbanque.Animations(p.value == "on"))
		case "caret":
			opts = append(opts, saltimbanque.KeepCaret())
		case "transparent":
			opts = append(opts, saltimbanque.Transparent())
		case "css":
			opts = append(opts, saltimbanque.CSSScale())
		}
	}
	return opts
}

func (r *runner) picture(a *args) {
	o := a.options()
	var opts []saltimbanque.ScreenshotOption
	for _, option := range r.pictureOptions(o) {
		opts = append(opts, option)
	}
	if o.has("jpeg") {
		opts = append(opts, saltimbanque.JPEG(atoi(o.get("jpeg"))))
	}
	if o.has("webp") {
		opts = append(opts, saltimbanque.WebP(atoi(o.get("webp"))))
	}
	ctx, cancel := r.limited(o)
	defer cancel()
	var data []byte
	var err error
	if o.has("on") {
		data, err = locate(r.at(), o.get("on")).Screenshot(ctx, opts...)
	} else {
		data, err = r.page.Screenshot(ctx, opts...)
	}
	check(err)

	var picture image.Image
	for _, p := range o {
		switch p.key {
		case "save":
			r.mu.Lock()
			r.pictures[p.value] = data
			r.mu.Unlock()
		case "same", "differs":
			if bytes.Equal(data, r.pictureOf(p.value)) != (p.key == "same") {
				failf("%s=%s is wrong", p.key, p.value)
			}
		case "smaller":
			if other := len(r.pictureOf(p.value)); len(data) >= other {
				failf("it has %d bytes, and %s has %d", len(data), p.value, other)
			}
		case "lossless":
			equal(bytes.Contains(data, []byte("VP8L")), p.value == "true")
		case "size", "pixel", "alpha":
			if picture == nil {
				picture = r.decode(data)
			}
			comparePicture(picture, p)
		}
	}
}

func comparePicture(picture image.Image, p option) {
	size := picture.Bounds().Size()
	if p.key == "size" {
		equal(fmt.Sprintf("%dx%d", size.X, size.Y), p.value)
		return
	}
	parts := strings.Split(p.value, ",")
	got := color.RGBAModel.Convert(picture.At(atoi(parts[0]), atoi(parts[1]))).(color.RGBA)
	if p.key == "alpha" {
		equal(int(got.A), atoi(parts[2]))
	} else if !sameColour(got, parts[2]) {
		failf("pixel %s,%s is #%02x%02x%02x, want %s", parts[0], parts[1], got.R, got.G, got.B, parts[2])
	}
}

// decode reads a picture. Go knows no WebP, so a page turns it into a PNG.
func (r *runner) decode(data []byte) image.Image {
	if bytes.HasPrefix(data, []byte("RIFF")) {
		page, err := r.context.NewPage(r.ctx)
		check(err)
		defer func() { check(page.Close()) }()
		var out string
		check(page.Evaluate(r.ctx, `async text => {
			const image = await createImageBitmap(await (await fetch('data:image/webp;base64,' + text)).blob());
			const canvas = document.createElement('canvas');
			canvas.width = image.width;
			canvas.height = image.height;
			canvas.getContext('2d').drawImage(image, 0, 0);
			return canvas.toDataURL().split(',')[1];
		}`, &out, base64.StdEncoding.EncodeToString(data)))
		data, err = base64.StdEncoding.DecodeString(out)
		check(err)
	}
	picture, _, err := image.Decode(bytes.NewReader(data))
	check(err)
	return picture
}
