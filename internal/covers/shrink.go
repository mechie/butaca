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
	"sync"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Sizes covers are shrunk to (decision "Covers are shrunk to the sizes
// pages show"). The cover is shown 7rem wide (.item .cover), the
// thumbnail 3rem×4.5rem cropped to fill (.card .thumb); both have room
// for 3× screens and larger text.
const (
	coverWidth, coverHeight = 400, 800
	thumbWidth, thumbHeight = 160, 240
	jpegQuality             = 80
	// maxPixels bounds the time an image can take, maxDecodedBytes the
	// memory (decision "Cover decoding fits the container's memory").
	maxPixels       = 40_000_000
	maxDecodedBytes = 44 << 20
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
func Shrink(body []byte) (cover, thumb []byte, err error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrImage, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return nil, nil, fmt.Errorf("%w: %d×%d pixels", ErrImage, cfg.Width, cfg.Height)
	}
	if need := decodedBytes(cfg, format, body); need > maxDecodedBytes {
		return nil, nil, fmt.Errorf("%w: %d×%d %s takes %d MB to decode", ErrImage, cfg.Width, cfg.Height, format, need>>20)
	}
	decodeMu.Lock()
	defer decodeMu.Unlock()
	f := max(cfg.Width, cfg.Height) / reduceTo
	if f >= 2 {
		debug.FreeOSMemory() // garbage from the last image goes before this one arrives
	}
	img, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrImage, err)
	}
	if img.Bounds().Empty() {
		return nil, nil, fmt.Errorf("%w: no pixels in %v", ErrImage, img.Bounds())
	}
	if f >= 2 {
		img = reduce(img, f)
		debug.FreeOSMemory() // the scaler's buffer replaces the decoded image instead of adding to it
	}
	orientation := 1
	if format == "jpeg" {
		if orientation = exifOrientation(body); orientation != 1 {
			// Turn a copy small enough to be quick, still bigger than
			// either output.
			img = orient(fit(img, coverHeight, coverHeight), orientation)
		}
	}
	if cover, err = encode(fit(img, coverWidth, coverHeight)); err != nil {
		return nil, nil, err
	}
	if format == "jpeg" && orientation == 1 && cfg.Width <= coverWidth && cfg.Height <= coverHeight && len(body) <= len(cover) {
		cover = body
	}
	if thumb, err = encode(fill(img, thumbWidth, thumbHeight)); err != nil {
		return nil, nil, err
	}
	return cover, thumb, nil
}

// decodedBytes estimates the most memory the decoders hold for an image,
// from its header alone.
func decodedBytes(cfg image.Config, format string, body []byte) int64 {
	var perPixel float64
	switch format {
	case "jpeg":
		perPixel = jpegBytesPerPixel(body)
	case "png":
		perPixel = 4
		switch cfg.ColorModel {
		case color.GrayModel:
			perPixel = 1
		case color.Gray16Model:
			perPixel = 2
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
		perPixel = 1
	default: // WebP: lossless takes 4, and its header can report lossy's colour model
		perPixel = 4
	}
	return int64(float64(cfg.Width) * float64(cfg.Height) * perPixel)
}

// jpegBytesPerPixel works out what the standard library's decoder needs for
// a JPEG, which image.DecodeConfig doesn't tell: 1 byte for each sample a
// pixel has after subsampling, 4 more per sample for a progressive file's
// coefficients, and a 4-byte copy for RGB and CMYK. A header it can't
// walk counts as the worst case.
func jpegBytesPerPixel(jpg []byte) float64 {
	const worst = 24
	var (
		samples     float64
		progressive bool
		copied      bool
	)
	for marker, seg := range jpegSegments(jpg) {
		switch marker {
		case 0xc0, 0xc1, 0xc2:
			if samples != 0 || len(seg) < 6 || len(seg) < 6+3*int(seg[5]) || seg[5] == 0 {
				return worst
			}
			progressive = marker == 0xc2
			comps := seg[6:]
			var sum, maxH, maxV int
			for i := range int(seg[5]) {
				h, v := int(comps[3*i+1]>>4), int(comps[3*i+1]&15)
				if h == 0 || v == 0 {
					return worst
				}
				sum += h * v
				maxH, maxV = max(maxH, h), max(maxV, v)
			}
			samples = float64(sum) / float64(maxH*maxV)
			switch seg[5] {
			case 1:
				samples = 1
			case 3:
				copied = copied || string([]byte{comps[0], comps[3], comps[6]}) == "RGB"
			default:
				copied = true
			}
		case 0xee: // Adobe's marker: transform 0 means stored as RGB
			if len(seg) >= 12 && bytes.HasPrefix(seg, []byte("Adobe")) && seg[11] == 0 {
				copied = true
			}
		}
	}
	if samples == 0 {
		return worst
	}
	if progressive {
		samples *= 5
	}
	if copied {
		samples += 4
	}
	return samples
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
