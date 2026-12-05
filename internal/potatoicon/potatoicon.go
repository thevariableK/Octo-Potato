// Package potatoicon draws potato's icon, a potato, at any size. It is
// drawn rather than shipped as an image file, so the companion's tray
// icon, its window and the programs' own icons (scripts/winres) are one
// picture. The design is pixel art on a 32-pixel grid; other sizes scale
// it.
package potatoicon

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// Sizes are the sizes the programs' icons carry: Windows picks the one
// nearest each place it shows them, from a title bar to Explorer's
// largest view.
var Sizes = []int{16, 20, 24, 32, 40, 48, 64, 128, 256}

var (
	skin = color.RGBA{0xc8, 0x8f, 0x4e, 0xff}
	edge = color.RGBA{0x6b, 0x43, 0x1c, 0xff}
	eye  = color.RGBA{0x7a, 0x50, 0x26, 0xff}
)

// Image draws the icon size pixels square.
func Image(size int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	s := float64(size) / 32
	// A tilted ellipse with a darker edge, a seventh of its radius wide.
	c := float64(size-1) / 2
	a, b := 14.5*s, 10.5*s
	sin, cos := math.Sincos(-math.Pi / 7)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx, dy := float64(x)-c, float64(y)-c
			u, v := dx*cos+dy*sin, -dx*sin+dy*cos
			d := math.Sqrt(u*u/(a*a) + v*v/(b*b))
			switch {
			case d <= 0.86:
				img.SetRGBA(x, y, skin)
			case d <= 1:
				img.SetRGBA(x, y, edge)
			}
		}
	}
	// At some sizes rounding leaves an edge pixel sticking out at a tip.
	var stray []image.Point
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if img.RGBAAt(x, y) == edge && spur(img, x, y) {
				stray = append(stray, image.Pt(x, y))
			}
		}
	}
	for _, p := range stray {
		img.SetRGBA(p.X, p.Y, color.RGBA{})
	}
	// Four eyes, each two grid pixels wide and one high.
	w, h := max(1, int(math.Round(2*s))), max(1, int(math.Round(s)))
	for _, p := range [][2]float64{{10, 12}, {19, 10}, {15, 18}, {22, 17}} {
		x0, y0 := int(math.Round(p[0]*s)), int(math.Round(p[1]*s))
		for y := y0; y < y0+h; y++ {
			for x := x0; x < x0+w; x++ {
				img.SetRGBA(x, y, eye)
			}
		}
	}
	return img
}

// spur says whether the pixel at (x, y) sticks out of the potato: joined
// to it above or below but not both, with nothing beside it, or the same
// turned sideways.
func spur(img *image.RGBA, x, y int) bool {
	filled := func(x, y int) bool { return img.RGBAAt(x, y).A != 0 }
	l, r, u, d := filled(x-1, y), filled(x+1, y), filled(x, y-1), filled(x, y+1)
	return !l && !r && u != d || !u && !d && l != r
}

// PNG is the icon size pixels square, as a PNG file.
func PNG(size int) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, Image(size)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
