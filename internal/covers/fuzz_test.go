package covers

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/webp"
)

// Covers come from providers' servers, and from any host for podcast
// artwork: Shrink must refuse what it can't use, and whatever it returns
// is a JPEG within the sizes pages expect.
func FuzzShrink(f *testing.F) {
	f.Add(png)
	f.Add(encodePNG(solid(500, 900, color.NRGBA{10, 20, 30, 255})))
	var j bytes.Buffer
	jpeg.Encode(&j, solid(30, 45, color.NRGBA{200, 200, 0, 255}), nil)
	f.Add(j.Bytes())
	var g bytes.Buffer
	gif.Encode(&g, solid(5, 5, color.NRGBA{0, 0, 200, 255}), nil)
	f.Add(g.Bytes())
	f.Add([]byte("GIF89a"))
	f.Add(withOrientation(j.Bytes(), 6, "MM"))
	f.Add(withOrientation(j.Bytes(), 3, "II"))
	var gray bytes.Buffer
	jpeg.Encode(&gray, image.NewGray(image.Rect(0, 0, 9, 7)), nil)
	f.Add(gray.Bytes())
	pal := color.Palette{color.Black, color.White, color.NRGBA{200, 0, 0, 128}}
	for _, img := range []image.Image{
		solid(1700, 40, color.NRGBA{10, 200, 30, 255}), // long enough to be reduced before scaling
		solid(6, 6, color.NRGBA{10, 20, 30, 0}),
		image.NewGray16(image.Rect(0, 0, 7, 9)),
		image.NewRGBA64(image.Rect(0, 0, 9, 7)),
		image.NewPaletted(image.Rect(0, 0, 8, 8), pal),
	} {
		f.Add(encodePNG(img))
	}
	var frame bytes.Buffer
	gif.EncodeAll(&frame, &gif.GIF{
		Image:  []*image.Paletted{image.NewPaletted(image.Rect(10, 20, 30, 25), pal)},
		Delay:  []int{0},
		Config: image.Config{ColorModel: pal, Width: 40, Height: 40},
	})
	f.Add(frame.Bytes())
	// Formats Go can't write (progressive and CMYK JPEG, interlaced PNG,
	// WebP), from Go's own test images.
	seeds, _ := filepath.Glob("testdata/seeds/*.*")
	for _, path := range seeds {
		b, err := os.ReadFile(path)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		cover, thumb, err := Shrink(body)
		if err != nil {
			return
		}
		for _, out := range []struct {
			name string
			b    []byte
			w, h int
		}{{"cover", cover, coverWidth, coverHeight}, {"thumb", thumb, thumbWidth, thumbHeight}} {
			cfg, format, err := image.DecodeConfig(bytes.NewReader(out.b))
			if err != nil || format != "jpeg" {
				t.Fatalf("%s isn't a JPEG: %s %v", out.name, format, err)
			}
			if cfg.Width > out.w || cfg.Height > out.h || cfg.Width == 0 || cfg.Height == 0 {
				t.Fatalf("%s is %dx%d", out.name, cfg.Width, cfg.Height)
			}
		}
	})
}

// A WebP can come from any host, and what it takes to decode is worked out
// from a stream read just for that: it must never take more than a sixteenth
// over that and a megabyte. The megabyte is for what isn't counted: some
// 95 KB for the codes and cache of each of the four images that can be within
// it, and the half a megabyte that a lossy one's first part can say it has.
func FuzzWebPBytes(f *testing.F) {
	seeds, _ := filepath.Glob("testdata/seeds/*.webp")
	for _, path := range seeds {
		b, err := os.ReadFile(path)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Add(tables(3))
	f.Add(riffWebP(vp8l(8, 8, func(b *bitWriter) { few(b, 4, 5) })))
	f.Add(riffWebP(vp8l(40, 60, func(b *bitWriter) { patch(b, 40, 60, 4, false) })))
	f.Fuzz(func(t *testing.T, body []byte) {
		cfg, err := webp.DecodeConfig(bytes.NewReader(body))
		if err != nil || cfg.Width*cfg.Height > 1<<20 {
			return
		}
		need, err := webpBytes(body, image.Pt(cfg.Width, cfg.Height))
		if err != nil || need > maxDecodedBytes { // never decoded, and counted no further
			return
		}
		used := int64(totalAlloc(func() { _, _ = webp.Decode(bytes.NewReader(body)) }))
		if limit := need + need/16 + 1<<20; used > limit {
			t.Fatalf("allocated %d bytes, estimated %d", used, need)
		}
	})
}
