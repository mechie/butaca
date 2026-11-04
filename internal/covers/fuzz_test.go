package covers

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"testing"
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
