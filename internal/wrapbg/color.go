package wrapbg

import (
	"image/color"
	"math"
	"strconv"
)

// hex reads "#rrggbb"; anything else is the "other" type's grey.
func hex(s string) color.NRGBA {
	if len(s) != 7 || s[0] != '#' {
		return color.NRGBA{0x8f, 0x87, 0x7f, 255}
	}
	v, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return color.NRGBA{0x8f, 0x87, 0x7f, 255}
	}
	return color.NRGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 255} // #nosec G115 -- 24 bits, split into bytes
}

func linear(c uint8) float64 {
	v := float64(c) / 255
	if v <= 0.04045 { //nomutant:conditionals-boundary no byte is exactly 0.04045 of 255
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

// luminance is WCAG's relative luminance.
func luminance(c color.NRGBA) float64 {
	return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
}

// contrast is WCAG's contrast ratio between two luminances.
func contrast(a, b float64) float64 {
	if a < b { //nomutant:conditionals-boundary equal ones swap to the same
		a, b = b, a
	}
	return (a + 0.05) / (b + 0.05)
}

// minContrast is what every colour drawn under text keeps against it:
// WCAG AA asks 4.5, and the grain takes a little.
const minContrast = 5.0

// shapeContrast is what a shape keeps against its ground, by its fill or
// its edge: WCAG AA asks 3 of graphics, and the grain takes a little.
const shapeContrast = 3.3

func oklab(c color.NRGBA) (L, a, b float64) {
	r, g, bl := linear(c.R), linear(c.G), linear(c.B)
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*bl)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*bl)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*bl)
	return 0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s
}

func fromOklab(L, a, b float64) color.NRGBA {
	l := L + 0.3963377774*a + 0.2158037573*b
	m := L - 0.1055613458*a - 0.0638541728*b
	s := L - 0.0894841775*a - 1.2914855480*b
	l, m, s = l*l*l, m*m*m, s*s*s
	ch := func(v float64) uint8 {
		v = min(max(v, 0), 1)
		if v <= 0.0031308 { //nomutant:conditionals-boundary the two curves meet there
			v *= 12.92
		} else {
			v = 1.055*math.Pow(v, 1/2.4) - 0.055
		}
		return uint8(math.Round(v * 255))
	}
	return color.NRGBA{
		ch(4.0767416621*l - 3.3077115913*m + 0.2309699292*s),
		ch(-1.2684380046*l + 2.6097574011*m - 0.3413193965*s),
		ch(-0.0041960863*l - 0.7034186147*m + 1.7076147010*s),
		255,
	}
}

// tone moves a colour's lightness by dL (OKLab), then on until it keeps
// minContrast against text: lighter under dark text, darker under light.
func tone(c color.NRGBA, dL float64, text color.NRGBA) color.NRGBA {
	return toneTo(c, dL, text, minContrast)
}

// toneTo is tone for any contrast against any colour.
func toneTo(c color.NRGBA, dL float64, against color.NRGBA, ratio float64) color.NRGBA {
	L, a, b := oklab(c)
	L += dL
	lt := luminance(against)
	step := 0.01
	if lt > 0.18 { //nomutant:conditionals-boundary the texts and grounds are far from it
		step = -0.01
	}
	for range 100 {
		o := fromOklab(L, a, b)
		if contrast(lt, luminance(o)) >= ratio { //nomutant:conditionals-boundary an exact ratio doesn't come from bytes
			return o
		}
		L += step
	}
	if step > 0 { //nomutant:conditionals-boundary step is ±0.01, never 0
		return color.NRGBA{255, 255, 255, 255}
	}
	return color.NRGBA{0, 0, 0, 255}
}
