package covers

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif" // decoders for image.Decode
	"image/jpeg"
	_ "image/png"
	"iter"
	"runtime/debug"
	"slices"
	"sync"

	"github.com/mechie/butaca/internal/covers/jpeg16"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Sizes covers are shrunk to (decision "Covers: small files, decoded
// within a budget"). The cover is shown 7rem wide (.item .cover), the
// thumbnail 3rem×4.5rem cropped to fill (.card .thumb); both have room
// for 3× screens and larger text.
const (
	coverWidth, coverHeight = 400, 800
	thumbWidth, thumbHeight = 160, 240
	jpegQuality             = 80
	// maxPixels bounds the time an image can take, maxDecodedBytes the
	// memory (same decision), and maxSide the decoders' and reduce's
	// buffers for a row.
	maxPixels       = 40_000_000
	maxDecodedBytes = 44 << 20
	maxSide         = 1 << 15
	// costly is the memory from which decoding an image starts and ends with
	// a collection, whatever its size in pixels.
	costly = 8 << 20
	// reduceTo is the longest side at which scaling starts; see reduce.
	reduceTo = 800
)

// ErrImage means a download isn't a cover Butaca can use; trying again
// won't change that.
var ErrImage = errors.New("not a usable cover image")

// decodeMu lets one image be decoded at a time, so several big covers
// arriving together don't take several times the memory.
var decodeMu sync.Mutex

// Shrink turns an image (JPEG, PNG, GIF or WebP) into the cover and the
// thumbnail Butaca serves, both JPEG. A JPEG that already fits keeps its
// own bytes if they're smaller.
func Shrink(body []byte) (cover, thumb []byte, err error) { return ShrinkFramed(body, nil) }

// Frame is the part of an image to keep, in fractions of its width and
// height as it is shown (EXIF orientation applied, as browsers do): the
// framing a user picked. A frame that doesn't fit in the image is
// clipped to it.
type Frame struct{ X, Y, W, H float64 }

// ShrinkFramed is Shrink with the image first cut down to fr (nil: all
// of it).
func ShrinkFramed(body []byte, fr *Frame) (cover, thumb []byte, err error) {
	decodeMu.Lock()
	defer decodeMu.Unlock()
	d, err := load(body)
	if err != nil {
		return nil, nil, err
	}
	img := d.img
	if fr != nil {
		img = cut(img, fr.rect(img.Bounds()))
	}
	if cover, err = encode(fit(img, coverWidth, coverHeight)); err != nil {
		return nil, nil, err
	}
	if fr == nil && d.format == "jpeg" && d.orientation == 1 && d.cfg.Width <= coverWidth && d.cfg.Height <= coverHeight && len(body) <= len(cover) {
		cover = body
	}
	if thumb, err = encode(fill(img, thumbWidth, thumbHeight)); err != nil {
		return nil, nil, err
	}
	return cover, thumb, nil
}

// photoSide is a person's photo's width and height: the largest avatar
// (6rem) on a 3× screen, with a little to spare.
const photoSide = 320

// ShrinkPhoto turns an image into a person's photo: the square fr picks
// (nil: the centre's), at most photoSide on a side, as JPEG.
func ShrinkPhoto(body []byte, fr *Frame) ([]byte, error) {
	decodeMu.Lock()
	defer decodeMu.Unlock()
	d, err := load(body)
	if err != nil {
		return nil, err
	}
	b := d.img.Bounds()
	var r image.Rectangle
	if fr != nil {
		r = fr.rect(b)
	} else {
		side := min(b.Dx(), b.Dy())
		r = image.Rect(0, 0, side, side).Add(b.Min).Add(image.Pt((b.Dx()-side)/2, (b.Dy()-side)/2))
	}
	side := min(r.Dx(), r.Dy())
	r.Max = r.Min.Add(image.Pt(side, side))
	return encode(scale(d.img, r, min(side, photoSide), min(side, photoSide)))
}

type decoded struct {
	img         image.Image
	format      string
	cfg         image.Config
	orientation int
}

// load reads an image within the limits on pixels and memory, scaled
// down if it's very large and turned upright. The caller holds decodeMu.
func load(body []byte) (decoded, error) {
	var d decoded
	var err error
	d.cfg, d.format, err = image.DecodeConfig(bytes.NewReader(body))
	if err != nil {
		return d, fmt.Errorf("%w: %w", ErrImage, err)
	}
	if d.cfg.Width <= 0 || d.cfg.Height <= 0 || max(d.cfg.Width, d.cfg.Height) > maxSide || int64(d.cfg.Width)*int64(d.cfg.Height) > maxPixels {
		return d, fmt.Errorf("%w: %d×%d pixels", ErrImage, d.cfg.Width, d.cfg.Height)
	}
	need, err := decodedBytes(d.cfg, d.format, body)
	if err != nil {
		return d, fmt.Errorf("%w: %w", ErrImage, err)
	}
	if need > maxDecodedBytes {
		return d, fmt.Errorf("%w: %d×%d %s takes %d MB to decode", ErrImage, d.cfg.Width, d.cfg.Height, d.format, need>>20)
	}
	f := max(d.cfg.Width, d.cfg.Height) / reduceTo
	collect := f >= 2 || need > costly
	if collect {
		debug.FreeOSMemory() // garbage from the last image goes before this one arrives
	}
	var img image.Image
	if d.format == "jpeg" {
		img, err = jpeg16.Decode(bytes.NewReader(body))
	} else {
		img, _, err = image.Decode(bytes.NewReader(body))
	}
	if err != nil {
		return d, fmt.Errorf("%w: %w", ErrImage, err)
	}
	if img.Bounds().Empty() {
		return d, fmt.Errorf("%w: no pixels in %v", ErrImage, img.Bounds())
	}
	if f >= 2 {
		img = reduce(img, f)
	}
	if collect {
		debug.FreeOSMemory() // what decoding left goes before the scaler's buffer arrives
	}
	d.orientation = 1
	if d.format == "jpeg" {
		if d.orientation = exifOrientation(body); d.orientation != 1 {
			// Turn a copy small enough to be quick, still bigger than
			// any output.
			img = orient(fit(img, coverHeight, coverHeight), d.orientation)
		}
	}
	d.img = img
	return d, nil
}

// rect is the frame in b's pixels, clipped to b and at least a pixel.
func (fr Frame) rect(b image.Rectangle) image.Rectangle {
	at := func(f float64, n int) int { return int(min(max(f, 0), 1)*float64(n) + 0.5) }
	r := image.Rect(at(fr.X, b.Dx()), at(fr.Y, b.Dy()), at(fr.X+fr.W, b.Dx()), at(fr.Y+fr.H, b.Dy())).Add(b.Min).Intersect(b)
	if r.Empty() {
		return b
	}
	return r
}

// cut is the r part of img.
func cut(img image.Image, r image.Rectangle) image.Image {
	if sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		return sub.SubImage(r)
	}
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), img, r.Min, draw.Src)
	return dst
}

// decodedBytes estimates the most memory the decoders hold for an image,
// without decoding it.
func decodedBytes(cfg image.Config, format string, body []byte) (int64, error) {
	var perPixel float64
	switch format {
	case "jpeg":
		perPixel = jpegBytesPerPixel(body)
	case "png":
		perPixel = 4
		transparent := pngTransparent(body) // which makes a grey image one in colour
		switch cfg.ColorModel {
		case color.GrayModel:
			if !transparent {
				perPixel = 1
			}
		case color.Gray16Model:
			perPixel = 2
			if transparent {
				perPixel = 8
			}
		case color.RGBA64Model, color.NRGBA64Model:
			perPixel = 8
		default:
			if _, paletted := cfg.ColorModel.(color.Palette); paletted {
				perPixel = 1
			}
		}
		if len(body) > 28 && body[28] == 1 { // interlaced: each pass has its own image, then they're merged
			perPixel *= 2
		}
	case "gif":
		// An interlaced one's rows are put in order in a copy. Which are isn't
		// worth looking for: at 2, one of 23 megapixels still fits.
		perPixel = 2
	default:
		return webpBytes(body, image.Pt(cfg.Width, cfg.Height))
	}
	return int64(float64(cfg.Width) * float64(cfg.Height) * perPixel), nil
}

// pngTransparent reports whether a PNG has a chunk that makes a colour
// transparent (or some of its palette's), before its pixels as it must be.
func pngTransparent(png []byte) bool {
	for rest := png[min(8, len(png)):]; len(rest) >= 8; {
		switch string(rest[4:8]) {
		case "tRNS":
			return true
		case "IDAT":
			return false
		}
		rest = rest[min(12+int(binary.BigEndian.Uint32(rest)), len(rest)):] // its length, name, data and checksum
	}
	return false
}

// jpegBytesPerPixel works out what jpeg16 needs for a JPEG, which
// image.DecodeConfig doesn't tell: 1 byte for each sample a pixel has
// after subsampling (3 for a sampling image.YCbCr has no layout for,
// which is stored at full size), 2 more per coded sample for a
// progressive file's coefficients, and a 4-byte copy for RGB and CMYK. A
// header it can't walk counts as the worst case.
func jpegBytesPerPixel(jpg []byte) float64 {
	const worst = 24
	for marker, seg := range jpegSegments(jpg) {
		if marker != 0xc0 && marker != 0xc1 && marker != 0xc2 {
			continue
		}
		if len(seg) < 6 || seg[5] == 0 || len(seg) < 6+3*int(seg[5]) {
			return worst
		}
		comps := seg[6 : 6+3*int(seg[5])]
		var sum, maxH, maxV int
		for i := 1; i < len(comps); i += 3 {
			h, v := int(comps[i]>>4), int(comps[i]&15)
			if h == 0 || v == 0 {
				return worst
			}
			sum += h * v
			maxH, maxV = max(maxH, h), max(maxV, v)
		}
		coded := float64(sum) / float64(maxH*maxV)
		stored, copied := coded, true
		switch len(comps) / 3 {
		case 1:
			coded, stored, copied = 1, 1, false
		case 3:
			y, cb, cr := comps[1], comps[4], comps[7]
			ratio := (maxH/int(cb>>4))<<4 | maxV/int(cb&15)
			if cb != cr || int(y>>4) != maxH || int(y&15) != maxV || !slices.Contains([]int{0x11, 0x12, 0x21, 0x22, 0x41, 0x42}, ratio) {
				stored = 3
			}
			copied = string([]byte{comps[0], comps[3], comps[6]}) == "RGB" || adobeRGB(jpg)
		}
		need := stored
		if marker == 0xc2 {
			need += 2 * coded
		}
		if copied {
			need += 4
		}
		return need
	}
	return worst
}

// adobeRGB reports whether jpg has an Adobe segment saying it's stored as
// RGB (transform 0) anywhere, as the decoder also reads segments between
// scans.
func adobeRGB(jpg []byte) bool {
	for {
		i := bytes.Index(jpg, []byte{0xff, 0xee})
		if i < 0 {
			return false
		}
		jpg = jpg[i+2:]
		if len(jpg) >= 14 && bytes.HasPrefix(jpg[2:], []byte("Adobe")) && jpg[13] == 0 {
			return true
		}
	}
}

// jpegSegments yields a JPEG's marker segments up to the image data. It
// stops at anything but a plain segment, where the decoder could read the
// bytes differently.
func jpegSegments(jpg []byte) iter.Seq2[byte, []byte] {
	return func(yield func(byte, []byte) bool) {
		if len(jpg) < 4 || jpg[0] != 0xff || jpg[1] != 0xd8 {
			return
		}
		for i := 2; i+4 <= len(jpg) && jpg[i] == 0xff; {
			marker := jpg[i+1]
			if marker == 0x00 || marker == 0xff || (marker >= 0xd0 && marker <= 0xda) {
				return
			}
			n := int(binary.BigEndian.Uint16(jpg[i+2:]))
			if n < 2 || i+2+n > len(jpg) || !yield(marker, jpg[i+4:i+2+n]) {
				return
			}
			i += 2 + n
		}
	}
}

// reduce averages each f×f block of img into one pixel, a row at a time. The
// Catmull-Rom scaler needs 32 bytes per output column per source row (80 MB
// for a 6,300-pixel-tall image); it only runs on what comes out of this.
func reduce(img image.Image, f int) *image.RGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, (w+f-1)/f, (h+f-1)/f))
	row := image.NewRGBA(image.Rect(0, 0, w, 1))
	sums := make([]int, dst.Stride)
	for dy := range dst.Rect.Dy() {
		clear(sums)
		rows := min(f, h-dy*f)
		for sy := range rows {
			draw.Draw(row, row.Rect, img, image.Pt(b.Min.X, b.Min.Y+dy*f+sy), draw.Src)
			for x := range w {
				for c := range 4 {
					sums[x/f*4+c] += int(row.Pix[x*4+c])
				}
			}
		}
		out := dst.Pix[dy*dst.Stride:]
		for i, sum := range sums {
			out[i] = uint8(sum / (rows * min(f, w-i/4*f))) // #nosec G115 -- the mean of bytes fits in a byte
		}
	}
	return dst
}

func encode(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// fit scales img down to fit w×h, keeping its shape.
func fit(img image.Image, w, h int) *image.RGBA {
	b := img.Bounds()
	dw, dh := b.Dx(), b.Dy()
	if dw > w {
		dw, dh = w, max(1, dh*w/dw)
	}
	if dh > h {
		dw, dh = max(1, dw*h/dh), h
	}
	return scale(img, b, dw, dh)
}

// fill crops img to w:h around its centre and scales it down to w×h (or
// leaves it at the crop's size if that's smaller).
func fill(img image.Image, w, h int) *image.RGBA {
	b := img.Bounds()
	cw, ch := b.Dx(), b.Dy()
	if cw*h > ch*w {
		cw = max(1, ch*w/h)
	} else {
		ch = max(1, cw*h/w)
	}
	x, y := b.Min.X+(b.Dx()-cw)/2, b.Min.Y+(b.Dy()-ch)/2
	crop := image.Rect(x, y, x+cw, y+ch)
	if cw > w {
		cw, ch = w, h
	}
	return scale(img, crop, cw, ch)
}

// scale draws the src part of img into a new w×h image over white, which
// flattens any transparency.
func scale(img image.Image, src image.Rectangle, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	if src.Dx() == w && src.Dy() == h {
		draw.Draw(dst, dst.Bounds(), img, src.Min, draw.Over)
	} else {
		draw.CatmullRom.Scale(dst, dst.Bounds(), img, src, draw.Over, nil)
	}
	return dst
}

// orient turns img the way an EXIF orientation (1–8) says it should be
// shown. Go's decoders ignore the tag; browsers apply it. It goes pixel
// by pixel, so img should be small.
func orient(img image.Image, o int) image.Image {
	if o < 2 || o > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range h {
		for x := range w {
			var dx, dy int
			switch o {
			case 2: // flip left to right
				dx, dy = w-1-x, y
			case 3: // turn 180°
				dx, dy = w-1-x, h-1-y
			case 4: // flip top to bottom
				dx, dy = x, h-1-y
			case 5: // flip across the top-left diagonal
				dx, dy = y, x
			case 6: // turn 90° clockwise
				dx, dy = h-1-y, x
			case 7: // flip across the top-right diagonal
				dx, dy = h-1-y, w-1-x
			case 8: // turn 90° anticlockwise
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, color.RGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)))
		}
	}
	return dst
}

// exifOrientation reads a JPEG's EXIF orientation tag; 1 (as stored) if
// there's none or the EXIF data doesn't parse.
func exifOrientation(jpg []byte) int {
	for marker, seg := range jpegSegments(jpg) {
		if marker == 0xe1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return tiffOrientation(seg[6:])
		}
	}
	return 1
}

// tiffOrientation finds tag 0x0112 in a TIFF header's first IFD.
func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	ifd := int(order.Uint32(t[4:]))
	if ifd < 8 || ifd+2 > len(t) {
		return 1
	}
	count := int(order.Uint16(t[ifd:]))
	for k := range count {
		e := ifd + 2 + 12*k
		if e+12 > len(t) {
			return 1
		}
		if order.Uint16(t[e:]) == 0x0112 && order.Uint16(t[e+2:]) == 3 { // SHORT
			if o := int(order.Uint16(t[e+8:])); o >= 1 && o <= 8 {
				return o
			}
			return 1
		}
	}
	return 1
}
