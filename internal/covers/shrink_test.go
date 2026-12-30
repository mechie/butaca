package covers

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	imagepng "image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/covers/jpeg16"
)

func solid(w, h int, c color.Color) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	return img
}

func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	if err := (&imagepng.Encoder{CompressionLevel: imagepng.BestSpeed}).Encode(&buf, img); err != nil {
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
	t.Parallel()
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
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cover, thumb, err := Shrink(encodePNG(solid(c.w, c.h, red)))
			if err != nil {
				t.Fatal(err)
			}
			ci, cf := decode(t, cover)
			ti, tf := decode(t, thumb)
			if cf != "jpeg" || tf != "jpeg" || size(ci) != c.cover || size(ti) != c.thumb {
				t.Errorf("cover %v %s, thumb %v %s; want %v and %v JPEGs", size(ci), cf, size(ti), tf, c.cover, c.thumb)
			}
		})
	}
}

// Transparency is flattened onto white.
func TestShrinkFlattens(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	for name, body := range map[string][]byte{
		"HTML":  []byte("<html>not an image</html>"),
		"empty": nil,
		// A GIF header claiming 10,000×10,000: refused before decoding.
		"too many pixels": []byte("GIF89a\x10\x27\x10\x27\x00\x00\x00"),
		"cut off":         encodePNG(solid(300, 300, red))[:200],
		// Few pixels, but reduce's row spans the width.
		"too wide": encodePNG(image.NewGray(image.Rect(0, 0, 100_000, 1))),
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
	t.Parallel()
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
	t.Parallel()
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

// jpegHeader is a JPEG up to its first scan: enough for DecodeConfig. comps
// holds each component's ID and sampling factors.
func jpegHeader(sof byte, w, h int, adobe bool, comps ...[2]byte) []byte {
	out := []byte{0xff, 0xd8}
	segment := func(marker byte, data []byte) {
		n := len(data) + 2
		out = append(out, 0xff, marker, byte(n>>8), byte(n))
		out = append(out, data...)
	}
	if adobe {
		segment(0xee, []byte("Adobe\x00\x64\x00\x00\x00\x00\x00"))
	}
	frame := []byte{8, byte(h >> 8), byte(h), byte(w >> 8), byte(w), byte(len(comps))}
	for _, c := range comps {
		frame = append(frame, c[0], c[1], 0)
	}
	segment(sof, frame)
	segment(0xda, nil)
	return out
}

var (
	ycbcr420 = [][2]byte{{1, 0x22}, {2, 0x11}, {3, 0x11}}
	ycbcr444 = [][2]byte{{1, 0x11}, {2, 0x11}, {3, 0x11}}
	rgb      = [][2]byte{{'R', 0x11}, {'G', 0x11}, {'B', 0x11}}
	cmyk     = [][2]byte{{1, 0x11}, {2, 0x11}, {3, 0x11}, {4, 0x11}}
)

func TestJPEGBytesPerPixel(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		body []byte
		want float64
	}{
		"gray":               {jpegHeader(0xc0, 8, 8, false, [2]byte{1, 0x11}), 1},
		"gray, odd sampling": {jpegHeader(0xc0, 8, 8, false, [2]byte{1, 0x22}), 1},
		"4:2:0":              {jpegHeader(0xc0, 8, 8, false, ycbcr420...), 1.5},
		"4:4:4":              {jpegHeader(0xc0, 8, 8, false, ycbcr444...), 3},
		"extended 4:2:0":     {jpegHeader(0xc1, 8, 8, false, ycbcr420...), 1.5},
		"progressive 4:2:0":  {jpegHeader(0xc2, 8, 8, false, ycbcr420...), 4.5},
		"progressive 4:4:4":  {jpegHeader(0xc2, 8, 8, false, ycbcr444...), 9},
		"RGB by ID":          {jpegHeader(0xc0, 8, 8, false, rgb...), 7},
		"RGB by Adobe":       {jpegHeader(0xc0, 8, 8, true, ycbcr444...), 7},
		"CMYK":               {jpegHeader(0xc0, 8, 8, false, cmyk...), 8},
		"RGB by Adobe after the scan": {
			append(jpegHeader(0xc0, 8, 8, false, ycbcr444...), "\xff\xee\x00\x0eAdobe\x00\x64\x00\x00\x00\x00\x00"...), 7,
		},
		// Samplings without a YCbCr layout of their own get full-size planes.
		"Cb, Cr differ":             {jpegHeader(0xc0, 8, 8, false, [2]byte{1, 0x22}, [2]byte{2, 0x11}, [2]byte{3, 0x21}), 3},
		"progressive Cb, Cr differ": {jpegHeader(0xc2, 8, 8, false, [2]byte{1, 0x22}, [2]byte{2, 0x11}, [2]byte{3, 0x21}), 6.5},
		"chroma sampled more":       {jpegHeader(0xc0, 8, 8, false, [2]byte{1, 0x11}, [2]byte{2, 0x22}, [2]byte{3, 0x22}), 3},
		"4:4:1":                     {jpegHeader(0xc0, 8, 8, false, [2]byte{1, 0x14}, [2]byte{2, 0x11}, [2]byte{3, 0x11}), 3},
		"no frame header":           {[]byte{0xff, 0xd8, 0xff, 0xd9}, 24},
		"restart marker hides the frame": {
			append([]byte{0xff, 0xd8, 0xff, 0xd0, 0, 2}, jpegHeader(0xc0, 8, 8, false, ycbcr420...)[2:]...), 24,
		},
		"cut-off components": {jpegHeader(0xc0, 8, 8, false, ycbcr420...)[:12], 24},
		"zero sampling":      {jpegHeader(0xc0, 8, 8, false, [2]byte{1, 0}), 24},
	} {
		if got := jpegBytesPerPixel(c.body); got != c.want {
			t.Errorf("%s: %v bytes a pixel, want %v", name, got, c.want)
		}
	}
}

func TestDecodedBytes(t *testing.T) {
	t.Parallel()
	interlaced := make([]byte, 29)
	interlaced[28] = 1
	transparent := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x02tRNS")
	for name, c := range map[string]struct {
		model  color.Model
		format string
		body   []byte
		want   int64
	}{
		"PNG gray":               {color.GrayModel, "png", nil, 100},
		"PNG gray 16":            {color.Gray16Model, "png", nil, 200},
		"PNG gray, one clear":    {color.GrayModel, "png", transparent, 400},
		"PNG gray 16, one clear": {color.Gray16Model, "png", transparent, 800},
		"PNG palette, clear":     {color.Palette{color.Black}, "png", transparent, 100},
		"PNG RGB, one clear":     {color.RGBAModel, "png", transparent, 400},
		"PNG palette":            {color.Palette{color.Black}, "png", nil, 100},
		"PNG RGB":                {color.RGBAModel, "png", nil, 400},
		"PNG RGBA":               {color.NRGBAModel, "png", nil, 400},
		"PNG RGB 16":             {color.RGBA64Model, "png", nil, 800},
		"PNG RGBA 16":            {color.NRGBA64Model, "png", nil, 800},
		"PNG RGBA interlace":     {color.NRGBAModel, "png", interlaced, 800},
		"GIF":                    {color.Palette{color.Black}, "gif", nil, 200},
		"WebP":                   {color.YCbCrModel, "webp", riffWebP(chunk("VP8 ", nil)), 388},
		"JPEG":                   {color.YCbCrModel, "jpeg", jpegHeader(0xc0, 10, 10, false, ycbcr420...), 150},
	} {
		cfg := image.Config{ColorModel: c.model, Width: 10, Height: 10}
		if got, err := decodedBytes(cfg, c.format, c.body); got != c.want || err != nil {
			t.Errorf("%s: %d bytes, want %d (%v)", name, got, c.want, err)
		}
	}
}

// Only a chunk named tRNS before the pixels makes a PNG transparent, not
// those letters elsewhere.
func TestPNGTransparent(t *testing.T) {
	t.Parallel()
	const signature = "\x89PNG\r\n\x1a\n"
	chunk := func(name, data string) string {
		return string(binary.BigEndian.AppendUint32(nil, uint32(len(data)))) + name + data + "\x00\x00\x00\x00"
	}
	for name, c := range map[string]struct {
		png  string
		want bool
	}{
		"first":             {signature + chunk("tRNS", ""), true},
		"after others":      {signature + chunk("IHDR", "123") + chunk("tEXt", "IDAT") + chunk("tRNS", "12"), true},
		"cut after name":    {signature + "\x00\x00\x00\x02tRNS", true},
		"cut in name":       {signature + "\x00\x00\x00\x02tRN", false},
		"in text":           {signature + chunk("tEXt", "Note\x00tRNS") + chunk("IDAT", ""), false},
		"after the pixels":  {signature + chunk("IDAT", "") + chunk("tRNS", ""), false},
		"past a long chunk": {signature + "\x00\x00\x01\x00tEXt" + chunk("tRNS", ""), false},
		"none":              {signature + chunk("IHDR", ""), false},
		"nothing":           {"", false},
	} {
		if got := pngTransparent([]byte(c.png)); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// The estimate of a PNG or GIF is what its decoder allocates, give or take
// its buffers: a grey PNG with a transparent colour is decoded in colour,
// and an interlaced GIF twice. Not parallel: other tests' allocations would
// count.
func TestEstimateMatchesDecode(t *testing.T) {
	const slack = 128 << 10
	r := image.Rect(0, 0, 1024, 1024)
	oneClear := func(img image.Image) []byte {
		body := encodePNG(img)
		data := []byte("tRNS\x00\x00")
		out := append(body[:33:33], 0, 0, 0, 2) // after the header
		out = binary.BigEndian.AppendUint32(append(out, data...), crc32.ChecksumIEEE(data))
		return append(out, body[33:]...)
	}
	var g bytes.Buffer
	if err := gif.Encode(&g, image.NewPaletted(r, color.Palette{color.Black, color.White}), nil); err != nil {
		t.Fatal(err)
	}
	interlaced := g.Bytes()
	interlaced[bytes.Index(interlaced, []byte{',', 0, 0, 0, 0, 0, 4, 0, 4})+9] |= 0x40
	for name, body := range map[string][]byte{
		"gray":               encodePNG(image.NewGray(r)),
		"gray 16":            encodePNG(image.NewGray16(r)),
		"gray, one clear":    oneClear(image.NewGray(r)),
		"gray 16, one clear": oneClear(image.NewGray16(r)),
		"interlaced GIF":     interlaced,
	} {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(body))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		need, err := decodedBytes(cfg, format, body)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		used := int64(totalAlloc(func() { _, _, err = image.Decode(bytes.NewReader(body)) }))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if used < need-slack || used > need+slack {
			t.Errorf("%s: allocated %d bytes, estimated %d", name, used, need)
		}
	}
}

// pngHeader is a PNG of 8-bit RGBA up to its header chunk.
func pngHeader(w, h uint32) []byte {
	chunk := []byte("IHDR")
	chunk = binary.BigEndian.AppendUint32(chunk, w)
	chunk = binary.BigEndian.AppendUint32(chunk, h)
	chunk = append(chunk, 8, 6, 0, 0, 0)
	out := append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0d"), chunk...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(chunk))
}

// The survey's largest cover (docs/research/covers.md) stays within the
// budget, as does a full-size book cover saved progressive at full colour
// resolution; the survey's size saved another way doesn't.
func TestShrinkMemoryBudget(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		w, h int
		body []byte
	}{
		"30-megapixel JPEG":       {6478, 4673, jpegHeader(0xc0, 6478, 4673, false, ycbcr420...)},
		"progressive 4:4:4 cover": {1800, 2700, jpegHeader(0xc2, 1800, 2700, false, ycbcr444...)},
	} {
		cfg := image.Config{ColorModel: color.YCbCrModel, Width: c.w, Height: c.h}
		if need, _ := decodedBytes(cfg, "jpeg", c.body); need > maxDecodedBytes {
			t.Errorf("%s takes %d MB", name, need>>20)
		}
	}
	for name, body := range map[string][]byte{
		"progressive": jpegHeader(0xc2, 6478, 4673, false, ycbcr420...),
		"4:4:4":       jpegHeader(0xc0, 6478, 4673, false, ycbcr444...),
		"RGBA PNG":    pngHeader(6300, 6300),
	} {
		if _, _, err := Shrink(body); !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "to decode") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// totalAlloc is the bytes f allocates, freed or not.
func totalAlloc(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// The scaler's buffer grows with the source's height. Without reduce the
// poster takes 77 MB for it alone.
func TestShrinkBoundsScaler(t *testing.T) {
	for _, c := range []struct {
		name         string
		w, h         int
		limit        uint64
		cover, thumb image.Point
	}{
		{"sliver", 1, maxSide, 8 << 20, image.Pt(1, 800), image.Pt(1, 1)},
		{"poster", 4000, 6000, 56 << 20, image.Pt(400, 600), image.Pt(160, 240)},
	} {
		body := encodePNG(image.NewGray(image.Rect(0, 0, c.w, c.h)))
		var cover, thumb []byte
		var err error
		used := totalAlloc(func() { cover, thumb, err = Shrink(body) })
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if used > c.limit {
			t.Errorf("%s: allocated %d MB", c.name, used>>20)
		}
		ci, _ := decode(t, cover)
		ti, _ := decode(t, thumb)
		if size(ci) != c.cover || size(ti) != c.thumb {
			t.Errorf("%s: cover %v, thumb %v", c.name, size(ci), size(ti))
		}
	}
}

func TestReduce(t *testing.T) {
	t.Parallel()
	// 5×3 by 2: blocks of 2×2, 1×2 on the right, 2×1 and 1×1 along the bottom.
	src := image.NewNRGBA(image.Rect(10, 20, 15, 23))
	draw.Draw(src, src.Rect, image.NewUniform(color.NRGBA{100, 100, 100, 255}), image.Point{}, draw.Src)
	src.Set(10, 20, color.NRGBA{200, 0, 40, 255})
	src.Set(14, 22, color.NRGBA{0, 0, 0, 255})
	got := reduce(src, 2)
	if got.Rect != image.Rect(0, 0, 3, 2) {
		t.Fatalf("bounds %v", got.Rect)
	}
	for _, c := range []struct {
		x, y int
		want color.RGBA
	}{
		{0, 0, color.RGBA{125, 75, 85, 255}},
		{1, 0, color.RGBA{100, 100, 100, 255}},
		{2, 0, color.RGBA{100, 100, 100, 255}},
		{0, 1, color.RGBA{100, 100, 100, 255}},
		{2, 1, color.RGBA{0, 0, 0, 255}},
	} {
		if p := got.RGBAAt(c.x, c.y); p != c.want {
			t.Errorf("(%d,%d) = %v, want %v", c.x, c.y, p, c.want)
		}
	}
	// A clear pixel adds no colour to its block's mean.
	clearBlock := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	clearBlock.Set(0, 0, color.NRGBA{200, 0, 0, 255})
	if p := reduce(clearBlock, 2).RGBAAt(0, 0); p != (color.RGBA{100, 0, 0, 127}) {
		t.Errorf("half clear: %v", p)
	}
}

// A JPEG's own bytes are kept only if the original fits, not what it was
// reduced to on the way.
func TestShrinkKeepsOnlyOriginalsThatFit(t *testing.T) {
	t.Parallel()
	big := encodeJPEG(t, solid(800, 1600, red), 1)
	cover, _, err := Shrink(big)
	if err != nil {
		t.Fatal(err)
	}
	if img, _ := decode(t, cover); size(img) != image.Pt(400, 800) {
		t.Errorf("cover is %v", size(img))
	}
}

// A large sideways photo is reduced and then turned.
func TestShrinkOrientsLargeImages(t *testing.T) {
	t.Parallel()
	img := solid(3200, 1600, blue)
	draw.Draw(img, image.Rect(0, 0, 1600, 1600), image.NewUniform(red), image.Point{}, draw.Src)
	cover, _, err := Shrink(withOrientation(encodeJPEG(t, img, 90), 6, "MM"))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := decode(t, cover)
	if size(out) != image.Pt(400, 800) || !near(out.At(200, 100), red) || !near(out.At(200, 700), blue) {
		t.Errorf("%v, top %v, bottom %v", size(out), out.At(200, 100), out.At(200, 700))
	}
}

// The estimate is what jpeg16 allocates, give or take its tables and the
// padding to whole blocks (a few dozen kilobytes): image/jpeg's progressive
// coefficients would take up to twice as much. Not parallel: other tests'
// allocations would count.
func TestJPEGEstimateMatchesDecode(t *testing.T) {
	paths, err := filepath.Glob("jpeg16/testdata/*.jpeg")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no test images: %v", err)
	}
	const slack = 48 << 10
	for _, p := range paths {
		body, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		// Segments after the scans can still make the decoder copy the
		// image as RGB: an APP0 other than JFIF's, and Adobe's.
		eoi := bytes.LastIndex(body, []byte{0xff, 0xd9})
		if eoi < 0 {
			eoi = len(body)
		}
		rgb := append(body[:eoi:eoi], "\xff\xe0\x00\x07JFXX\x00\xff\xee\x00\x0eAdobe\x00\x64\x00\x00\x00\x00\x00\xff\xd9"...)
		for name, body := range map[string][]byte{filepath.Base(p): body, filepath.Base(p) + " as RGB": rgb} {
			need, _ := decodedBytes(cfg, "jpeg", body)
			// The least of three decodes: a first one, and a garbage
			// collection or coverage counters landing in one, allocate
			// what the image doesn't.
			used := uint64(math.MaxUint64)
			for range 3 {
				used = min(used, totalAlloc(func() { _, _ = jpeg16.Decode(bytes.NewReader(body)) }))
			}
			if int64(used) > need+slack {
				t.Errorf("%s: estimated %d bytes, decoding allocated %d", name, need, used)
			}
		}
	}
}
