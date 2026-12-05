package potatoicon

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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

// The tray's icon is the potato the tray always showed, byte for byte:
// the other sizes scale it, and a change to the drawing shows here.
func TestTraySizeUnchanged(t *testing.T) {
	b, err := PNG(32)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	if got, want := hex.EncodeToString(sum[:]), "5593534a1a5da9992b98d5537de03a3ebb068c92c5f6a8958ba323e005b9abe3"; got != want {
		t.Fatalf("32-pixel icon's SHA-256 is %s, want %s", got, want)
	}
}

// No size has an edge pixel sticking out of the potato.
func TestNoSpur(t *testing.T) {
	for _, size := range Sizes {
		img := Image(size)
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				if img.RGBAAt(x, y) == edge && spur(img, x, y) {
					t.Errorf("size %d: edge pixel sticking out at %d,%d", size, x, y)
				}
			}
		}
	}
}
