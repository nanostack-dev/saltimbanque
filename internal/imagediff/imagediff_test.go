package imagediff

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math/rand/v2"
	"strings"
	"testing"
)

// scene draws lines, boxes and a slope with smooth edges. One seed gives one picture.
func scene(seed uint64, opaque bool) *image.NRGBA {
	random := rand.New(rand.NewPCG(seed, 1))
	p := image.NewNRGBA(image.Rect(0, 0, 60, 40))
	if opaque {
		draw.Draw(p, p.Rect, image.White, image.Point{}, draw.Src)
	}
	for range 6 {
		c := color.NRGBA{uint8(random.IntN(256)), uint8(random.IntN(256)), uint8(random.IntN(256)), 255}
		if !opaque {
			c.A = uint8(random.IntN(256))
		}
		x, y := random.IntN(50), random.IntN(30)
		draw.Draw(p, image.Rect(x, y, x+random.IntN(20), y+random.IntN(20)), image.NewUniform(c), image.Point{}, draw.Src)
	}
	for x := range 60 {
		y := 5 + x/3
		p.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 255})
		p.SetNRGBA(x, y+1, color.NRGBA{uint8(255 - 85*(x%3)), 0, uint8(85 * (x % 3)), 255})
	}
	return p
}

// change moves a few pixels.
func change(p *image.NRGBA, seed uint64, n int) *image.NRGBA {
	random := rand.New(rand.NewPCG(seed, 2))
	q := image.NewNRGBA(p.Rect)
	copy(q.Pix, p.Pix)
	for range n {
		i := 4 * random.IntN(60*40)
		for c := range 3 {
			q.Pix[i+c] = uint8(int(q.Pix[i+c]) + random.IntN(120) - 60)
		}
	}
	return q
}

func encode(t *testing.T, p image.Image) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := png.Encode(&out, p); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// The numbers are those of pixelmatch in Playwright 1.66.1 for the same pictures.
func TestCompareCountsAsPixelmatch(t *testing.T) {
	for _, c := range []struct {
		seed      uint64
		other     bool // another scene, and not some other pixels
		threshold float64
		want      int
	}{
		{1, false, 0, 160},
		{1, false, 0.1, 148},
		{1, false, 0.2, 140},
		{1, false, 0.5, 110},
		{2, false, 0.2, 128},
		{3, true, 0, 993},
		{3, true, 0.2, 947},
		{3, true, 0.5, 879},
		{5, false, 0.2, 131},
	} {
		want := scene(c.seed, true)
		got := change(want, c.seed, 300)
		if c.other {
			got = scene(c.seed+100, true)
		}
		if n := Compare(got, want, c.threshold); n != c.want {
			t.Errorf("scene %d with threshold %g: %d pixels, want %d", c.seed, c.threshold, n, c.want)
		}
	}
}

func filled(width, height int, c color.NRGBA) *image.NRGBA {
	p := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.Draw(p, p.Rect, image.NewUniform(c), image.Point{}, draw.Src)
	return p
}

func TestCompare(t *testing.T) {
	white, black, clear := color.NRGBA{255, 255, 255, 255}, color.NRGBA{0, 0, 0, 255}, color.NRGBA{}
	red := color.NRGBA{255, 0, 0, 255}
	oneDot := filled(20, 20, white)
	oneDot.SetNRGBA(7, 7, black)
	for name, c := range map[string]struct {
		got, want *image.NRGBA
		pixels    int
	}{
		"equal":              {filled(9, 9, red), filled(9, 9, red), 0},
		"one dot":            {oneDot, filled(20, 20, white), 1},
		"clear and white":    {filled(9, 9, clear), filled(9, 9, white), 81},
		"clear and black":    {filled(9, 9, clear), filled(9, 9, black), 81},
		"two clear colours":  {filled(9, 9, clear), filled(9, 9, color.NRGBA{255, 0, 0, 0}), 0},
		"half clear":         {filled(9, 9, color.NRGBA{0, 0, 0, 128}), filled(9, 9, color.NRGBA{127, 127, 127, 255}), 81},
		"more on the right":  {filled(10, 9, white), filled(9, 9, white), 9},
		"less at the bottom": {filled(9, 8, white), filled(9, 9, white), 9},
		"wider and lower":    {filled(10, 8, white), filled(8, 10, white), 36},
	} {
		if n := Compare(c.got, c.want, 0.2); n != c.pixels {
			t.Errorf("%s: %d pixels, want %d", name, n, c.pixels)
		}
	}

	drawn := Draw(oneDot, filled(20, 21, white), 0.2)
	if at := drawn.NRGBAAt(7, 7); drawn.Rect.Size() != image.Pt(20, 21) || at != red || drawn.NRGBAAt(3, 20) != red || drawn.NRGBAAt(3, 3) != white {
		t.Errorf("the drawn difference has %v and at the dot %v", drawn.Rect, at)
	}
}

func TestDecode(t *testing.T) {
	p := scene(4, false)
	file := encode(t, p)
	if q, err := Decode(file, 60*40); err != nil || !bytes.Equal(q.Pix, p.Pix) {
		t.Errorf("a picture did not come back: %v", err)
	}
	grey := image.NewGray(image.Rect(0, 0, 3, 3))
	grey.SetGray(1, 1, color.Gray{200})
	if q, err := Decode(encode(t, grey), 9); err != nil || q.NRGBAAt(1, 1) != (color.NRGBA{200, 200, 200, 255}) {
		t.Errorf("a grey picture: %v", err)
	}
	for name, bad := range map[string][]byte{
		"it is empty":       nil,
		"no PNG file":       []byte("\xff\xd8\xff a JPEG"),
		"no whole PNG file": file[:len(file)/2],
	} {
		if _, err := Decode(bad, 60*40); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Decode(file, 60*40-1); err == nil || !strings.Contains(err.Error(), "60x40") {
		t.Errorf("a picture that is too large: %v", err)
	}
}
