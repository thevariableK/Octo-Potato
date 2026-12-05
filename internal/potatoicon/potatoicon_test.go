package potatoicon

import (
	"bytes"
	"image/png"
	"testing"
)

// Every size is the potato: skin in the middle, the edge around it,
// clear corners, and its eyes.
func TestImage(t *testing.T) {
	for _, size := range Sizes {
		img := Image(size)
		if b := img.Bounds(); b.Dx() != size || b.Dy() != size {
			t.Fatalf("size %d: bounds %v", size, b)
		}
		if c := img.RGBAAt(size/2, size/2+size/8); c != skin {
			t.Errorf("size %d: middle is %v, want skin", size, c)
		}
		for _, p := range [][2]int{{0, 0}, {size - 1, 0}, {0, size - 1}, {size - 1, size - 1}} {
			if c := img.RGBAAt(p[0], p[1]); c.A != 0 {
				t.Errorf("size %d: corner %v isn't clear", size, p)
			}
		}
		var edges, eyes int
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				switch img.RGBAAt(x, y) {
				case edge:
					edges++
				case eye:
					eyes++
				}
			}
		}
		if edges == 0 || eyes < 4 {
			t.Errorf("size %d: %d edge and %d eye pixels", size, edges, eyes)
		}
	}
}

func TestPNG(t *testing.T) {
	b, err := PNG(48)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 48 {
		t.Fatalf("decoded %v", img.Bounds())
	}
}
