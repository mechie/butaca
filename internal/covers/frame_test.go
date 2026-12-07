package covers

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
)

// halves is a w×h image, red on the left half and blue on the right.
func halves(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, image.Rect(0, 0, w/2, h), image.NewUniform(color.RGBA{255, 0, 0, 255}), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(w/2, 0, w, h), image.NewUniform(color.RGBA{0, 0, 255, 255}), image.Point{}, draw.Src)
	return img
}

func isBlue(c color.Color) bool {
	r, _, b, _ := c.RGBA()
	return b > 0xc000 && r < 0x4000
}

func TestShrinkFramed(t *testing.T) {
	t.Parallel()
	body := encodeJPEG(t, halves(900, 600), 95)
	cover, thumb, err := ShrinkFramed(body, &Frame{X: 0.5, Y: 0, W: 0.5, H: 1})
	if err != nil {
		t.Fatal(err)
	}
	ci, _ := decode(t, cover)
	if size(ci) != image.Pt(400, 533) || !isBlue(ci.At(5, 5)) || !isBlue(ci.At(395, 528)) {
		t.Errorf("cover %v, corners %v %v", size(ci), ci.At(5, 5), ci.At(395, 528))
	}
	ti, _ := decode(t, thumb)
	if size(ti) != image.Pt(160, 240) || !isBlue(ti.At(2, 2)) {
		t.Errorf("thumb %v", size(ti))
	}
	// A frame past the edge is clipped to the image.
	if _, _, err := ShrinkFramed(body, &Frame{X: 0.9, Y: -1, W: 3, H: 3}); err != nil {
		t.Error(err)
	}
}

func TestShrinkPhoto(t *testing.T) {
	t.Parallel()
	body := encodeJPEG(t, halves(1200, 800), 95)
	p, err := ShrinkPhoto(body, nil)
	if err != nil {
		t.Fatal(err)
	}
	img, _ := decode(t, p)
	if size(img) != image.Pt(photoSide, photoSide) {
		t.Errorf("centred photo %v", size(img))
	}
	// The right third, as a square.
	p, err = ShrinkPhoto(body, &Frame{X: 2.0 / 3, Y: 0.25, W: 1.0 / 3, H: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	img, _ = decode(t, p)
	if size(img) != image.Pt(photoSide, photoSide) || !isBlue(img.At(3, 3)) || !isBlue(img.At(photoSide-3, photoSide-3)) {
		t.Errorf("framed photo %v", size(img))
	}
	if _, err := ShrinkPhoto([]byte("not an image"), nil); err == nil {
		t.Error("no error for a non-image")
	}
}
