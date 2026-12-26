// Package imagediff compares two pictures as Playwright does.
//
// The comparison is that of pixelmatch, Copyright (c) 2019 Mapbox (ISC License), from
// packages/utils/third_party/pixelmatch.js of Playwright 1.66.1. See LICENSE.
//
// One thing is different. Pixelmatch looks at a picture in front of white, where a clear
// pixel and a white one are the same. Here they must also be alike in front of black.
package imagediff

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
)

// Decode reads a PNG file with at most so many pixels.
func Decode(file []byte, maxPixels int) (*image.NRGBA, error) {
	if len(file) == 0 {
		return nil, errors.New("it is empty")
	}
	config, err := png.DecodeConfig(bytes.NewReader(file))
	if err != nil {
		return nil, fmt.Errorf("it is no PNG file: %w", err)
	}
	if config.Height > 0 && config.Width > maxPixels/config.Height {
		return nil, fmt.Errorf("it has %dx%d pixels, more than %d", config.Width, config.Height, maxPixels)
	}
	picture, err := png.Decode(bytes.NewReader(file))
	if err != nil {
		return nil, fmt.Errorf("it is no whole PNG file: %w", err)
	}
	if same, ok := picture.(*image.NRGBA); ok && same.Stride == 4*same.Rect.Dx() {
		return same, nil
	}
	out := image.NewNRGBA(image.Rectangle{Max: picture.Bounds().Size()})
	draw.Draw(out, out.Rect, picture, picture.Bounds().Min, draw.Src)
	return out, nil
}

// Compare counts the pixels that differ by more than threshold, from 0 to 1. Those that only
// smooth an edge do not count. Pictures of different sizes are compared from their top left
// corner, and what only one of them has differs.
func Compare(got, want *image.NRGBA, threshold float64) int {
	return compare(got, want, threshold, nil)
}

// Draw returns want in pale grey, with the pixels that differ in red, and those that only
// smooth an edge in yellow.
func Draw(got, want *image.NRGBA, threshold float64) *image.NRGBA {
	size := union(got, want)
	out := image.NewNRGBA(image.Rectangle{Max: size})
	compare(got, want, threshold, out)
	return out
}

func union(a, b *image.NRGBA) image.Point {
	return image.Pt(max(a.Rect.Dx(), b.Rect.Dx()), max(a.Rect.Dy(), b.Rect.Dy()))
}

// enlarge adds clear pixels on the right and below.
func enlarge(p *image.NRGBA, size image.Point) *image.NRGBA {
	if p.Rect.Size() == size {
		return p
	}
	out := image.NewNRGBA(image.Rectangle{Max: size})
	draw.Draw(out, p.Rect, p, image.Point{}, draw.Src)
	return out
}

// maxDelta is the largest square of a difference, that of black and white.
const maxDelta = 35215

func compare(got, want *image.NRGBA, threshold float64, out *image.NRGBA) int {
	size := union(got, want)
	inBoth := got.Rect.Intersect(want.Rect)
	a, b := enlarge(want, size), enlarge(got, size)
	limit := maxDelta * threshold * threshold
	count := 0
	for y := range size.Y {
		for x := range size.X {
			at := 4 * (y*size.X + x)
			isBoth := image.Pt(x, y).In(inBoth)
			switch {
			case isBoth && difference(a.Pix[at:at+4], b.Pix[at:at+4]) <= limit:
				if out != nil {
					drawGrey(out, a, at)
				}
			case isBoth && (smooths(a, b, x, y) || smooths(b, a, x, y)):
				if out != nil {
					copy(out.Pix[at:], []byte{255, 255, 0, 255})
				}
			default:
				count++
				if out != nil {
					copy(out.Pix[at:], []byte{255, 0, 0, 255})
				}
			}
		}
	}
	return count
}

// smooths reports whether a pixel probably only smooths an edge. Based on "Anti-aliased Pixel
// and Intensity Slope Detector" by V. Vysniauskas, 2009.
func smooths(p, other *image.NRGBA, x1, y1 int) bool {
	at := p.PixOffset(x1, y1)
	equal := edge(p, x1, y1)
	var least, most float64
	var darkest, brightest image.Point
	for x := max(x1-1, 0); x <= min(x1+1, p.Rect.Max.X-1); x++ {
		for y := max(y1-1, 0); y <= min(y1+1, p.Rect.Max.Y-1); y++ {
			if x == x1 && y == y1 {
				continue
			}
			next := p.PixOffset(x, y)
			switch d := brightness(p.Pix[at:at+4], white) - brightness(p.Pix[next:next+4], white); {
			case d == 0:
				if equal++; equal > 2 {
					return false
				}
			case d < least:
				least, darkest = d, image.Pt(x, y)
			case d > most:
				most, brightest = d, image.Pt(x, y)
			}
		}
	}
	if least == 0 || most == 0 {
		return false
	}
	return inArea(p, darkest) && inArea(other, darkest) || inArea(p, brightest) && inArea(other, brightest)
}

// edge counts one equal neighbour for a pixel at the edge of the picture.
func edge(p *image.NRGBA, x, y int) int {
	if x == 0 || y == 0 || x == p.Rect.Max.X-1 || y == p.Rect.Max.Y-1 {
		return 1
	}
	return 0
}

// inArea reports whether at least three neighbours have the same colour.
func inArea(p *image.NRGBA, at image.Point) bool {
	equal := edge(p, at.X, at.Y)
	own := p.PixOffset(at.X, at.Y)
	for x := max(at.X-1, 0); x <= min(at.X+1, p.Rect.Max.X-1); x++ {
		for y := max(at.Y-1, 0); y <= min(at.Y+1, p.Rect.Max.Y-1); y++ {
			if x == at.X && y == at.Y {
				continue
			}
			next := p.PixOffset(x, y)
			if [4]byte(p.Pix[own:]) == [4]byte(p.Pix[next:]) {
				if equal++; equal > 2 {
					return true
				}
			}
		}
	}
	return false
}

const (
	black = 0
	white = 255
)

// difference follows "Measuring perceived color difference using YIQ NTSC transmission color
// space in mobile applications" by Y. Kotsarenko and F. Ramos.
func difference(a, b []byte) float64 {
	if [4]byte(a) == [4]byte(b) {
		return 0
	}
	d := differenceOn(a, b, white)
	if a[3] < 255 || b[3] < 255 {
		d = max(d, differenceOn(a, b, black))
	}
	return d
}

func differenceOn(a, b []byte, ground float64) float64 {
	r1, g1, b1 := blend(a, ground)
	r2, g2, b2 := blend(b, ground)
	red, green, blue := r1-r2, g1-g2, b1-b2
	y := red*0.29889531 + green*0.58662247 + blue*0.11448223
	i := red*0.59597799 - green*0.27417610 - blue*0.32180189
	q := red*0.21147017 - green*0.52261711 + blue*0.31114694
	return 0.5053*y*y + 0.299*i*i + 0.1957*q*q
}

func brightness(p []byte, ground float64) float64 {
	r, g, b := blend(p, ground)
	return r*0.29889531 + g*0.58662247 + b*0.11448223
}

// blend puts a pixel in front of a ground.
func blend(p []byte, ground float64) (r, g, b float64) {
	alpha := float64(p[3]) / 255
	on := func(c byte) float64 { return ground + (float64(c)-ground)*alpha }
	return on(p[0]), on(p[1]), on(p[2])
}

func drawGrey(out, p *image.NRGBA, at int) {
	const strength = 0.1
	pixel := p.Pix[at : at+4]
	own := brightness([]byte{pixel[0], pixel[1], pixel[2], 255}, white)
	grey := byte(math.Round(white + (own-white)*strength*float64(pixel[3])/255))
	copy(out.Pix[at:], []byte{grey, grey, grey, 255})
}
