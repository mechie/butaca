package covers

import (
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// OKLab of the sRGB primaries and white, as Björn Ottosson publishes
// them; a wrong sign or coefficient in either matrix moves them.
func TestOklab(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ rgb, lab [3]float64 }{
		{[3]float64{1, 0, 0}, [3]float64{0.627955, 0.224863, 0.125846}},
		{[3]float64{0, 1, 0}, [3]float64{0.866440, -0.233888, 0.179498}},
		{[3]float64{0, 0, 1}, [3]float64{0.452014, -0.032457, -0.311528}},
		{[3]float64{1, 1, 1}, [3]float64{1, 0, 0}},
	} {
		L, a, b := oklab(tc.rgb[0], tc.rgb[1], tc.rgb[2])
		if math.Abs(L-tc.lab[0]) > 1e-5 || math.Abs(a-tc.lab[1]) > 1e-5 || math.Abs(b-tc.lab[2]) > 1e-5 {
			t.Errorf("oklab%v = %.6f %.6f %.6f, want %v", tc.rgb, L, a, b, tc.lab)
		}
		r, g, bl := fromOklab(L, a, b)
		if math.Abs(r-tc.rgb[0]) > 1e-5 || math.Abs(g-tc.rgb[1]) > 1e-5 || math.Abs(bl-tc.rgb[2]) > 1e-5 {
			t.Errorf("fromOklab back to %v gives %.6f %.6f %.6f", tc.rgb, r, g, bl)
		}
	}
}

// The sRGB transfer curve both ways, on each side of its knee.
func TestTransfer(t *testing.T) {
	t.Parallel()
	for c, want := range map[float64]float64{0: 0, 0.04: 0.04 / 12.92, 0.5: 0.214041, 1: 1} {
		if got := linear(c); math.Abs(got-want) > 1e-6 {
			t.Errorf("linear(%v) = %v, want %v", c, got, want)
		}
	}
	for c, want := range map[float64]int{-1: 0, 0: 0, 0.003: 10, 0.5: 188, 1: 255, 2: 255} {
		if got := channel(c); got != want {
			t.Errorf("channel(%v) = %d, want %d", c, got, want)
		}
	}
}

// tintOf averages only the bottom 40%, caps the chroma and keeps the hue.
func TestTintOfBand(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 5, 10))
	for y := range 10 {
		for x := range 5 {
			c := color.RGBA{255, 255, 255, 255}
			if y == 5 {
				c = color.RGBA{0, 0, 255, 255} // just above the band
			}
			if y >= 6 {
				c = color.RGBA{uint8(40 * x), uint8(60 + 20*y), uint8(200 - 30*x), 255}
			}
			img.Set(x, y, c)
		}
	}
	if got := tintOf(img); got != "#0e2e1c" {
		t.Errorf("tintOf = %s, want #0e2e1c", got)
	}
	// An image that doesn't start at 0,0 takes the same band.
	sub := img.SubImage(image.Rect(1, 5, 5, 10))
	moved := image.NewRGBA(image.Rect(0, 0, 4, 5))
	draw.Draw(moved, moved.Bounds(), sub, sub.Bounds().Min, draw.Src)
	if got, want := tintOf(sub), tintOf(moved); got != want {
		t.Errorf("an offset image: %s, at 0,0: %s", got, want)
	}
	if got := tintOf(image.NewRGBA(image.Rect(0, 0, 4, 0))); got != "" {
		t.Errorf("an empty image gives %q", got)
	}

	// A pale colour keeps its own chroma, under the cap.
	pale := image.NewUniform(color.RGBA{150, 140, 130, 255})
	_, a, b := oklab(linear(150.0/255), linear(140.0/255), linear(130.0/255))
	r, g, bl := fromOklab(tintL, a, b)
	want := image.NewRGBA(image.Rect(0, 0, 2, 2))
	want.Set(0, 0, color.RGBA{uint8(channel(r)), uint8(channel(g)), uint8(channel(bl)), 255})
	if got := tintOf(subOf(pale, 5)); got != hexOf(want.RGBAAt(0, 0)) {
		t.Errorf("a pale colour gives %s, want %s", got, hexOf(want.RGBAAt(0, 0)))
	}
}

// subOf is a size×size image of one colour.
func subOf(c *image.Uniform, size int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			img.Set(x, y, c.C)
		}
	}
	return img
}

func hexOf(c color.RGBA) string {
	const digits = "0123456789abcdef"
	return string([]byte{'#', digits[c.R>>4], digits[c.R&15], digits[c.G>>4], digits[c.G&15], digits[c.B>>4], digits[c.B&15]})
}

func TestTint(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir(), "", slog.New(slog.DiscardHandler))
	const name = "abcdefghijklmnopqrstuvwxyz.jpg"
	img := subOf(image.NewUniform(color.RGBA{200, 40, 40, 255}), 8)
	f, err := os.Create(filepath.Join(s.Dir, Thumb(name)))
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(f, img, nil); err != nil {
		t.Fatal(err)
	}
	f.Close()

	got := s.Tint(name)
	if got == "" || got[0] != '#' || len(got) != 7 {
		t.Fatalf("Tint = %q", got)
	}
	// Decoded once: the file going away leaves the tint.
	os.Remove(filepath.Join(s.Dir, Thumb(name)))
	if again := s.Tint(name); again != got {
		t.Errorf("second Tint = %q, want %q", again, got)
	}

	os.WriteFile(filepath.Join(s.Dir, Thumb("bbcdefghijklmnopqrstuvwxyz.jpg")), []byte("not a jpeg"), 0o600)
	for _, n := range []string{"bbcdefghijklmnopqrstuvwxyz.jpg", "cbcdefghijklmnopqrstuvwxyz.jpg", "../etc/passwd", "ABCDEFGHIJKLMNOPQRSTUVWXYZ.jpg"} {
		if got := s.Tint(n); got != "" {
			t.Errorf("Tint(%q) = %q", n, got)
		}
	}
	var none *Store
	if got := none.Tint(name); got != "" {
		t.Errorf("a nil store: %q", got)
	}
}
