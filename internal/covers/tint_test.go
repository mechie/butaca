package covers

import (
	"image"
	"image/color"
	"testing"
)

func TestTintOf(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 10, 15))
	for y := range 15 {
		for x := range 10 {
			c := color.RGBA{255, 255, 255, 255} // the top: ignored
			if y >= 9 {
				c = color.RGBA{200, 40, 40, 255}
			}
			img.Set(x, y, c)
		}
	}
	got := tintOf(img)
	r, g, b := hex(got)
	if !(r > g && r > b) {
		t.Errorf("a red bottom gives %s, not a red tint", got)
	}
	if L, _, _ := oklab(linear(float64(r)/255), linear(float64(g)/255), linear(float64(b)/255)); L < tintL-0.01 || L > tintL+0.01 {
		t.Errorf("%s has lightness %.3f, want %.2f", got, L, tintL)
	}
	if r, g, b := hex(tintOf(image.NewGray(image.Rect(0, 0, 4, 6)))); r != g || g != b || r < 0x20 {
		t.Errorf("black gives #%02x%02x%02x, want a neutral dark grey", r, g, b)
	}
}

func hex(s string) (r, g, b int) {
	var v [3]int
	for i := range v {
		for _, c := range s[1+2*i : 3+2*i] {
			d := int(c - '0')
			if c >= 'a' {
				d = int(c-'a') + 10
			}
			v[i] = v[i]*16 + d
		}
	}
	return v[0], v[1], v[2]
}
