package covers

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The limits on a header's size are inclusive: a side of maxSide, exactly
// maxPixels and exactly maxDecodedBytes get past them (to fail later, as
// these are headers alone), one more doesn't.
func TestLoadLimits(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		body []byte
		err  string
	}{
		{"widest", pngHeader(maxSide, 1), "EOF"},
		{"too wide", pngHeader(maxSide+1, 1), "32769×1 pixels"},
		{"tallest", pngHeader(1, maxSide), "EOF"},
		{"too tall", pngHeader(1, maxSide+1), "1×32769 pixels"},
		// 8000×5000 is maxPixels; at 4 bytes each it's over the memory budget.
		{"most pixels", pngHeader(8000, 5000), "takes 152 MB to decode"},
		{"too many pixels", pngHeader(8000, 5001), "8000×5001 pixels"},
		// 4096×2816×4 bytes is maxDecodedBytes.
		{"most memory", pngHeader(4096, 2816), "EOF"},
		{"too much memory", pngHeader(4096, 2817), "4096×2817 png takes 44 MB to decode"},
		{"no width", []byte("GIF89a\x00\x00\x01\x00\x00\x00\x00"), "0×1 pixels"},
		{"no height", []byte("GIF89a\x01\x00\x00\x00\x00\x00\x00"), "1×0 pixels"},
	} {
		_, err := load(c.body)
		if err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: %v, want …%s", c.name, err, c.err)
		}
	}
}

// From twice reduceTo on its longest side an image is reduced as it
// loads; under that it isn't.
func TestLoadReduces(t *testing.T) {
	t.Parallel()
	for w, want := range map[int]image.Point{2*reduceTo - 1: {2*reduceTo - 1, 4}, 2 * reduceTo: {reduceTo, 2}} {
		d, err := load(encodePNG(solid(w, 4, red)))
		if err != nil {
			t.Fatal(err)
		}
		if size(d.img) != want {
			t.Errorf("%d wide loads as %v, want %v", w, size(d.img), want)
		}
	}
}

// Before an image that takes much memory, what the last one left is
// collected, and after it what decoding it left, even if it's few pixels. Not
// parallel: other tests collect too.
func TestLoadCollects(t *testing.T) {
	forced := func(w, h int) uint32 {
		body := encodePNG(image.NewRGBA64(image.Rect(0, 0, w, h))) // 8 bytes a pixel
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if _, err := load(body); err != nil {
			t.Fatalf("%d×%d: %v", w, h, err)
		}
		runtime.ReadMemStats(&after)
		return after.NumForcedGC - before.NumForcedGC
	}
	if n := forced(1024, 1024); n != 0 {
		t.Errorf("%d collections for one of 8 MB", n)
	}
	if n := forced(1024, 1025); n != 2 {
		t.Errorf("%d collections for a larger one", n)
	}
	if n := forced(2*reduceTo, 1); n != 2 {
		t.Errorf("%d collections for one to reduce", n)
	}
}

// A JPEG exactly the cover's size keeps its own bytes when they're
// smaller; one a pixel wider or taller doesn't.
func TestShrinkKeepsJPEGAtTheLimit(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		w, h int
		kept bool
	}{
		{coverWidth, coverHeight, true}, {coverWidth + 1, coverHeight, false}, {coverWidth, coverHeight + 1, false},
	} {
		body := encodeJPEG(t, solid(c.w, c.h, red), 10)
		cover, _, err := Shrink(body)
		if err != nil {
			t.Fatal(err)
		}
		if kept := bytes.Equal(cover, body); kept != c.kept {
			t.Errorf("%d×%d: kept %v, want %v", c.w, c.h, kept, c.kept)
		}
	}
}

// thirds is an image in three bands of red, blue and red, across or down.
func thirds(w, h int, across bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(red), image.Point{}, draw.Src)
	mid := image.Rect(w/3, 0, w-w/3, h)
	if !across {
		mid = image.Rect(0, h/3, w, h-h/3)
	}
	draw.Draw(img, mid, image.NewUniform(blue), image.Point{}, draw.Src)
	return img
}

// allBlue reports whether every pixel a step apart, away from the edges,
// is blue.
func allBlue(img image.Image) bool {
	b := img.Bounds()
	for y := b.Min.Y + 2; y < b.Max.Y-2; y += 3 {
		for x := b.Min.X + 2; x < b.Max.X-2; x += 3 {
			if !near(img.At(x, y), blue) {
				return false
			}
		}
	}
	return true
}

// A photo without a frame is its centre square, from a wide image or a
// tall one.
func TestShrinkPhotoCentre(t *testing.T) {
	t.Parallel()
	for name, img := range map[string]image.Image{"wide": thirds(300, 100, true), "tall": thirds(100, 300, false)} {
		p, err := ShrinkPhoto(encodePNG(img), nil)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := decode(t, p)
		if size(out) != image.Pt(100, 100) || !allBlue(out) {
			t.Errorf("%s: %v, not the blue centre", name, size(out))
		}
	}
}

// fill crops to the thumbnail's shape around the centre, either way.
func TestFillCentre(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		img  image.Image
		want image.Point
	}{
		// 100 wide: 150 tall at 160:240; the middle third is 100 of 300.
		"tall":  {thirds(100, 450, false), image.Pt(100, 150)},
		"wide":  {thirds(300, 120, true), image.Pt(80, 120)},
		"large": {thirds(1200, 600, true), image.Pt(thumbWidth, thumbHeight)},
	} {
		out := fill(c.img, thumbWidth, thumbHeight)
		if size(out) != c.want || !allBlue(out) {
			t.Errorf("%s: %v, not the blue centre", name, size(out))
		}
	}
}

// scale only copies when both sides keep their size.
func TestScaleOneSide(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		img  image.Image
		w, h int
		at   image.Point // where blue should be
	}{
		"narrower": {halves(20, 10), 10, 10, image.Pt(8, 5)},
		"shorter":  {thirds(10, 30, false), 10, 15, image.Pt(5, 7)},
		"same":     {halves(10, 10), 10, 10, image.Pt(8, 5)},
	} {
		out := scale(c.img, c.img.Bounds(), c.w, c.h)
		if size(out) != image.Pt(c.w, c.h) || !isBlue(out.At(c.at.X, c.at.Y)) {
			t.Errorf("%s: %v at %v", name, out.At(c.at.X, c.at.Y), c.at)
		}
	}
}

// grid is a w×h image whose pixel x,y has red x and green y.
func grid(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{uint8(x), uint8(y), 0, 255})
		}
	}
	return img
}

func pixels(img image.Image) string {
	var sb strings.Builder
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, _, _ := img.At(x, y).RGBA()
			fmt.Fprintf(&sb, "%d%d ", r>>8, g>>8)
		}
		sb.WriteString("/ ")
	}
	return sb.String()
}

// Every EXIF orientation, on a 3×2 image whose pixels say where they came
// from: 2, 4 and 5 by hand, the rest as combinations of them.
func TestOrientEach(t *testing.T) {
	t.Parallel()
	src := grid(3, 2)
	for o, want := range map[int]string{
		1: "00 10 20 / 01 11 21 / ",
		2: "20 10 00 / 21 11 01 / ",
		4: "01 11 21 / 00 10 20 / ",
		5: "00 01 / 10 11 / 20 21 / ",
		9: "00 10 20 / 01 11 21 / ",
	} {
		if got := pixels(orient(src, o)); got != want {
			t.Errorf("orientation %d: %s, want %s", o, got, want)
		}
	}
	for o, steps := range map[int][]int{3: {2, 4}, 6: {5, 2}, 7: {5, 2, 4}, 8: {5, 4}} {
		var img image.Image = src
		for _, s := range steps {
			img = orient(img, s)
		}
		if got, want := pixels(orient(src, o)), pixels(img); got != want {
			t.Errorf("orientation %d: %s, want %s", o, got, want)
		}
	}
	if orient(src, 0) != image.Image(src) || orient(src, 9) != image.Image(src) {
		t.Error("an orientation out of range isn't left alone")
	}
}

// segments lists the markers jpegSegments yields.
func segments(jpg []byte) []byte {
	var out []byte
	for m := range jpegSegments(jpg) {
		out = append(out, m)
	}
	return out
}

func TestJPEGSegments(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		jpg  string
		want []byte
	}{
		"empty segment at the end": {"\xff\xd8\xff\xe1\x00\x02", []byte{0xe1}},
		"two":                      {"\xff\xd8\xff\xe1\x00\x02\xff\xe2\x00\x03a", []byte{0xe1, 0xe2}},
		"not a marker after one":   {"\xff\xd8\xff\xe1\x00\x02\x00\xe2\x00\x02", []byte{0xe1}},
		"no start of image":        {"\x00\x00\xff\xe1\x00\x02", nil},
		"start cut short":          {"\xff\x00\xff\xe1\x00\x02", nil},
		"half a start":             {"\x00\xd8\xff\xe1\x00\x02", nil},
		"start of scan":            {"\xff\xd8\xff\xda\x00\x02", nil},
		"fill byte":                {"\xff\xd8\xff\xff\x00\x02", nil},
		"stuffed zero":             {"\xff\xd8\xff\x00\x00\x02", nil},
		"length too short":         {"\xff\xd8\xff\xe1\x00\x01", nil},
		"length past the end":      {"\xff\xd8\xff\xe1\x00\x10ab", nil},
		"length a byte too long":   {"\xff\xd8\xff\xe1\x00\x04a", nil},
		"length cut off":           {"\xff\xd8\xff\xe1\x00", nil},
	} {
		if got := segments([]byte(c.jpg)); !slices.Equal(got, c.want) {
			t.Errorf("%s: % x, want % x", name, got, c.want)
		}
	}
}

func TestJPEGBytesPerPixelEdges(t *testing.T) {
	t.Parallel()
	frame := func(count byte, comps ...byte) []byte {
		data := append([]byte{8, 0, 8, 0, 8, count}, comps...)
		n := len(data) + 2
		return append([]byte{0xff, 0xd8, 0xff, 0xc0, byte(n >> 8), byte(n)}, data...)
	}
	for name, c := range map[string]struct {
		body []byte
		want float64
	}{
		"no components":          {frame(0), 24},
		"fewer than it says":     {frame(3, 1, 0x22, 0), 24},
		"no vertical sampling":   {frame(1, 1, 0x10, 0), 24},
		"no horizontal sampling": {frame(1, 1, 0x01, 0), 24},
		// Chroma at half of a luma sampled 4×2 or 2×4: still a YCbCr layout.
		"4:2:0 over 4×2": {jpegHeader(0xc0, 8, 8, false, [2]byte{1, 0x42}, [2]byte{2, 0x21}, [2]byte{3, 0x21}), 1.5},
		"4:2:0 over 2×4": {jpegHeader(0xc0, 8, 8, false, [2]byte{1, 0x24}, [2]byte{2, 0x12}, [2]byte{3, 0x12}), 1.5},
	} {
		if got := jpegBytesPerPixel(c.body); got != c.want {
			t.Errorf("%s: %v bytes a pixel, want %v", name, got, c.want)
		}
	}
}

func TestAdobeRGB(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		jpg  string
		want bool
	}{
		"at the start":    {"\xff\xee\x00\x0eAdobe\x00\x64\x00\x00\x00\x00\x00", true},
		"YCbCr transform": {"\xff\xee\x00\x0eAdobe\x00\x64\x00\x00\x00\x00\x01", false},
		"not Adobe":       {"\xff\xee\x00\x0eXdobe\x00\x64\x00\x00\x00\x00\x00", false},
		"cut short":       {"\xff\xee\x00\x07Adobe", false},
		"second segment":  {"\xff\xee\x00\x07Adobe\xff\xee\x00\x0eAdobe\x00\x64\x00\x00\x00\x00\x00", true},
	} {
		if got := adobeRGB([]byte(c.jpg)); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// tiff is a big-endian TIFF header with its first IFD at ifd, holding
// entries of tag, type and value, and then n bytes of padding.
func tiff(ifd uint32, count uint16, entries [][3]uint16, pad int) []byte {
	t := []byte("MM\x00\x2a")
	t = binary.BigEndian.AppendUint32(t, ifd)
	t = append(t, make([]byte, max(int(ifd)-8, 0))...)
	t = binary.BigEndian.AppendUint16(t, count)
	for _, e := range entries {
		t = binary.BigEndian.AppendUint16(t, e[0])
		t = binary.BigEndian.AppendUint16(t, e[1])
		t = binary.BigEndian.AppendUint32(t, 1)
		t = binary.BigEndian.AppendUint16(t, e[2])
		t = append(t, 0, 0)
	}
	return append(t, make([]byte, pad)...)
}

func TestTIFFOrientation(t *testing.T) {
	t.Parallel()
	orientation := func(o uint16) [3]uint16 { return [3]uint16{0x0112, 3, o} }
	width := [3]uint16{0x0100, 3, 7} // a SHORT that isn't the orientation
	for name, c := range map[string]struct {
		t    []byte
		want int
	}{
		"second entry":            {tiff(8, 2, [][3]uint16{width, orientation(6)}, 4), 6},
		"last entry at the end":   {tiff(8, 1, [][3]uint16{orientation(6)}, 0), 6},
		"orientation 8":           {tiff(8, 1, [][3]uint16{orientation(8)}, 0), 8},
		"orientation 0":           {tiff(8, 1, [][3]uint16{orientation(0)}, 0), 1},
		"orientation as a LONG":   {tiff(8, 1, [][3]uint16{{0x0112, 4, 6}}, 0), 1},
		"entry missing":           {tiff(8, 2, [][3]uint16{width}, 0), 1},
		"IFD past the end":        {tiff(8, 0, nil, 0)[:8], 1},
		"IFD far past the end":    {append([]byte("MM\x00\x2a\x00\x00\x03\xe8"), make([]byte, 8)...), 1},
		"IFD on the last byte":    {append([]byte("MM\x00\x2a\x00\x00\x00\x09"), 0, 1), 1},
		"IFD inside the header":   {[]byte("MM\x00\x2a\x00\x00\x00\x04\x00\x00\x00\x00"), 1},
		"neither byte order":      {[]byte("XX\x00\x2a\x00\x00\x00\x08\x00\x00"), 1},
		"shorter than the header": {[]byte("MM\x00\x2a\x00\x00\x00"), 1},
	} {
		if got := tiffOrientation(c.t); got != c.want {
			t.Errorf("%s: orientation %d, want %d", name, got, c.want)
		}
	}
}

// Only the APP1 segment that holds EXIF is read, not XMP before it.
func TestEXIFAfterXMP(t *testing.T) {
	t.Parallel()
	jpg := withOrientation(encodeJPEG(t, solid(4, 4, red), 90), 6, "MM")
	xmp := "http://ns.adobe.com/xap/1.0/\x00MM\x00\x2a\x00\x00\x00\x08"
	n := len(xmp) + 2
	withXMP := append([]byte{0xff, 0xd8, 0xff, 0xe1, byte(n >> 8), byte(n)}, xmp...)
	withXMP = append(withXMP, jpg[2:]...)
	if o := exifOrientation(withXMP); o != 6 {
		t.Errorf("orientation %d, want 6", o)
	}
}

// A PNG body too short to hold the interlace byte isn't read past.
func TestDecodedBytesShortPNG(t *testing.T) {
	t.Parallel()
	cfg := image.Config{ColorModel: color.NRGBAModel, Width: 10, Height: 10}
	if got, _ := decodedBytes(cfg, "png", make([]byte, 28)); got != 400 {
		t.Errorf("%d bytes, want 400", got)
	}
}
