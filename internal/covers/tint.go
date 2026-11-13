package covers

import (
	"fmt"
	"image"
	_ "image/jpeg" // thumbnails are JPEG
	"math"
	"os"
	"path/filepath"
)

// Tint is the colour pages lay under a cover's title and behind an
// item's header: the average of the bottom 40% of the cover (where a
// title is drawn over it), darkened to one lightness and muted, so white
// text reads on any cover. As "#rrggbb", or "" when the thumbnail can't
// be read. It decodes the thumbnail once per name.
func (s *Store) Tint(name string) string {
	if s == nil || !FileName.MatchString(name) {
		return ""
	}
	if v, ok := s.tints.Load(name); ok {
		return v.(string)
	}
	f, err := os.Open(filepath.Join(s.Dir, Thumb(name))) // #nosec G703 -- built from a name that matched FileName
	if err != nil {
		return ""
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return ""
	}
	t := tintOf(img)
	s.tints.Store(name, t)
	return t
}

// Tint's lightness and most chroma, in OKLab.
const (
	tintL      = 0.27
	tintChroma = 0.05
)

func tintOf(img image.Image) string {
	b := img.Bounds()
	var r, g, bl, n float64
	for y := b.Max.Y - b.Dy()*2/5; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			r += linear(float64(cr) / 0xffff)
			g += linear(float64(cg) / 0xffff)
			bl += linear(float64(cb) / 0xffff)
			n++
		}
	}
	if n == 0 {
		return ""
	}
	_, a, bb := oklab(r/n, g/n, bl/n)
	if c := math.Hypot(a, bb); c > tintChroma {
		a, bb = a*tintChroma/c, bb*tintChroma/c
	}
	lr, lg, lb := fromOklab(tintL, a, bb)
	return fmt.Sprintf("#%02x%02x%02x", channel(lr), channel(lg), channel(lb))
}

func linear(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func channel(c float64) int {
	c = min(max(c, 0), 1)
	if c <= 0.0031308 {
		c *= 12.92
	} else {
		c = 1.055*math.Pow(c, 1/2.4) - 0.055
	}
	return int(math.Round(c * 255))
}

// oklab and fromOklab convert linear sRGB (Björn Ottosson's matrices).
func oklab(r, g, b float64) (L, A, B float64) {
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return 0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s
}

func fromOklab(L, A, B float64) (r, g, b float64) {
	l := L + 0.3963377774*A + 0.2158037573*B
	m := L - 0.1055613458*A - 0.0638541728*B
	s := L - 0.0894841775*A - 1.2914855480*B
	l, m, s = l*l*l, m*m*m, s*s*s
	return 4.0767416621*l - 3.3077115913*m + 0.2309699292*s,
		-1.2684380046*l + 2.6097574011*m - 0.3413193965*s,
		-0.0041960863*l - 0.7034186147*m + 1.7076147010*s
}
