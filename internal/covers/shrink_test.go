package covers

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	imagepng "image/png"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func solid(w, h int, c color.Color) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	return img
}

func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	if err := imagepng.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func encodeJPEG(t *testing.T, img image.Image, quality int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func decode(t *testing.T, b []byte) (image.Image, string) {
	t.Helper()
	img, format, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return img, format
}

func decodeFile(t *testing.T, path string) (image.Image, string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return decode(t, b)
}

func size(img image.Image) image.Point { return img.Bounds().Size() }

// near says whether c is within a JPEG's rounding of want.
func near(c color.Color, want color.RGBA) bool {
	r, g, b, _ := c.RGBA()
	d := func(x uint32, y uint8) bool { return int(x>>8)-int(y) < 24 && int(y)-int(x>>8) < 24 }
	return d(r, want.R) && d(g, want.G) && d(b, want.B)
}

var (
	red   = color.RGBA{220, 30, 30, 255}
	blue  = color.RGBA{30, 30, 220, 255}
	white = color.RGBA{255, 255, 255, 255}
)

func TestShrinkSizes(t *testing.T) {
	for _, c := range []struct {
		name         string
		w, h         int
		cover, thumb image.Point
	}{
		{"big poster", 1695, 2560, image.Pt(400, 604), image.Pt(160, 240)},
		{"wide box", 3500, 2500, image.Pt(400, 285), image.Pt(160, 240)},
		{"tall strip", 400, 2000, image.Pt(160, 800), image.Pt(160, 240)},
		{"small cover", 230, 328, image.Pt(230, 328), image.Pt(160, 240)},
		{"tiny cover", 100, 100, image.Pt(100, 100), image.Pt(66, 100)}, // cropped, not enlarged
	} {
		cover, thumb, err := Shrink(encodePNG(solid(c.w, c.h, red)))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		ci, cf := decode(t, cover)
		ti, tf := decode(t, thumb)
		if cf != "jpeg" || tf != "jpeg" || size(ci) != c.cover || size(ti) != c.thumb {
			t.Errorf("%s: cover %v %s, thumb %v %s; want %v and %v JPEGs", c.name, size(ci), cf, size(ti), tf, c.cover, c.thumb)
		}
	}
}

// Transparency is flattened onto white.
func TestShrinkFlattens(t *testing.T) {
	cover, _, err := Shrink(encodePNG(solid(40, 60, color.NRGBA{0, 0, 0, 0})))
	if err != nil {
		t.Fatal(err)
	}
	img, _ := decode(t, cover)
	if c := img.At(20, 30); !near(c, white) {
		t.Errorf("transparent pixel came out %v", c)
	}
}

// A JPEG that already fits keeps its bytes when they're smaller.
func TestShrinkKeepsSmallJPEG(t *testing.T) {
	small := encodeJPEG(t, solid(264, 352, red), 40)
	cover, _, err := Shrink(small)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cover, small) {
		t.Errorf("re-encoded a JPEG that fits: %d bytes from %d", len(cover), len(small))
	}
}

func TestShrinkRefuses(t *testing.T) {
	for name, body := range map[string][]byte{
		"HTML":  []byte("<html>not an image</html>"),
		"empty": nil,
		// A GIF header claiming 10,000×10,000: refused before decoding.
		"too many pixels": []byte("GIF89a\x10\x27\x10\x27\x00\x00\x00"),
		"cut off":         encodePNG(solid(300, 300, red))[:200],
	} {
		if _, _, err := Shrink(body); !errors.Is(err, ErrImage) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// withOrientation adds an EXIF block with the orientation tag to a JPEG.
func withOrientation(jpg []byte, o byte, order string) []byte {
	tiff := []byte("MM\x00\x2a\x00\x00\x00\x08" + // header, IFD at 8
		"\x00\x01" + // one entry
		"\x01\x12\x00\x03\x00\x00\x00\x01\x00" + string(o) + "\x00\x00" + // orientation, SHORT, 1, value
		"\x00\x00\x00\x00") // no next IFD
	if order == "II" {
		tiff = []byte("II\x2a\x00\x08\x00\x00\x00" +
			"\x01\x00" +
			"\x12\x01\x03\x00\x01\x00\x00\x00" + string(o) + "\x00\x00\x00" +
			"\x00\x00\x00\x00")
	}
	seg := append([]byte("Exif\x00\x00"), tiff...)
	n := len(seg) + 2
	out := []byte{0xff, 0xd8, 0xff, 0xe1, byte(n >> 8), byte(n)}
	out = append(out, seg...)
	return append(out, jpg[2:]...)
}

// A photo stored sideways, red on the left and blue on the right, is
// turned the way its EXIF tag says.
func TestShrinkOrientation(t *testing.T) {
	img := solid(600, 300, blue)
	draw.Draw(img, image.Rect(0, 0, 300, 300), image.NewUniform(red), image.Point{}, draw.Src)
	jpg := encodeJPEG(t, img, 90)
	for _, order := range []string{"MM", "II"} {
		tagged := withOrientation(jpg, 6, order)
		if o := exifOrientation(tagged); o != 6 {
			t.Fatalf("%s: orientation %d", order, o)
		}
		cover, _, err := Shrink(tagged)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := decode(t, cover)
		// Turned clockwise: the left (red) half is now on top.
		if size(out) != image.Pt(300, 600) || !near(out.At(150, 100), red) || !near(out.At(150, 500), blue) {
			t.Errorf("%s: %v, top %v, bottom %v", order, size(out), out.At(150, 100), out.At(150, 500))
		}
	}
	if o := exifOrientation(jpg); o != 1 {
		t.Errorf("no EXIF: orientation %d", o)
	}
	if o := exifOrientation(withOrientation(jpg, 9, "MM")); o != 1 {
		t.Errorf("orientation 9 (invalid): %d", o)
	}
	// A truncated EXIF block isn't read past its end.
	broken := withOrientation(jpg, 6, "MM")
	broken[5] = 12
	if o := exifOrientation(broken); o != 1 {
		t.Errorf("truncated EXIF: orientation %d", o)
	}
}

func TestOrientAll(t *testing.T) {
	// 2×1: red at (0,0), blue at (1,0). Where red ends up, per orientation.
	src := solid(2, 1, blue)
	src.Set(0, 0, red)
	for o, want := range map[int]image.Point{
		2: {1, 0}, 3: {1, 0}, 4: {0, 0}, 5: {0, 0}, 6: {0, 0}, 7: {0, 1}, 8: {0, 1},
	} {
		out := orient(src, o)
		if !near(out.At(want.X, want.Y), red) {
			t.Errorf("orientation %d: red not at %v", o, want)
		}
	}
}

func TestShrinkFile(t *testing.T) {
	s := New(t.TempDir(), "", slog.New(slog.DiscardHandler))
	os.WriteFile(filepath.Join(s.Dir, coverName), encodePNG(solid(800, 1200, red)), 0o600)
	name, err := s.ShrinkFile(coverName)
	if err != nil || name == coverName || !FileName.MatchString(name) {
		t.Fatalf("%q %v", name, err)
	}
	if img, _ := decodeFile(t, filepath.Join(s.Dir, name)); size(img) != image.Pt(400, 600) {
		t.Errorf("shrunk to %v", size(img))
	}
	if _, err := os.Stat(filepath.Join(s.Dir, coverName)); err != nil {
		t.Error("old file removed before the work points at the new one")
	}
	if again, err := s.ShrinkFile(name); again != name || err != nil {
		t.Errorf("shrinking a shrunk cover: %q %v", again, err)
	}
	// A cover still named by work ID, from before random names.
	os.WriteFile(filepath.Join(s.Dir, "12.jpg"), encodeJPEG(t, solid(300, 450, red), 80), 0o600)
	if renamed, err := s.ShrinkFile("12.jpg"); err != nil || !FileName.MatchString(renamed) {
		t.Errorf("work-ID name: %q %v", renamed, err)
	}
	if err := s.Remove("12.jpg"); err != nil {
		t.Errorf("removing a work-ID name: %v", err)
	}
	if _, err := s.ShrinkFile("../butaca.db"); err == nil {
		t.Error("read a file that isn't a cover")
	}
}
