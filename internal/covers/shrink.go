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
	// maxPixels caps what is decoded: a decoded image takes up to 4 bytes
	// a pixel, 160 MB at the cap.
	maxPixels = 40_000_000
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
	decodeMu.Lock()
	defer decodeMu.Unlock()
	img, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrImage, err)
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
	b := img.Bounds()
	if format == "jpeg" && orientation == 1 && b.Dx() <= coverWidth && b.Dy() <= coverHeight && len(body) <= len(cover) {
		cover = body
	}
	if thumb, err = encode(fill(img, thumbWidth, thumbHeight)); err != nil {
		return nil, nil, err
	}
	return cover, thumb, nil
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
	if len(jpg) < 4 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		return 1
	}
	for i := 2; i+4 <= len(jpg); {
		if jpg[i] != 0xff {
			return 1
		}
		marker := jpg[i+1]
		if marker == 0xda || marker == 0xd9 { // image data starts: no EXIF before it
			return 1
		}
		n := int(binary.BigEndian.Uint16(jpg[i+2:]))
		if n < 2 || i+2+n > len(jpg) {
			return 1
		}
		seg := jpg[i+4 : i+2+n]
		if marker == 0xe1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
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
