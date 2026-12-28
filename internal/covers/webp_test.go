package covers

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"math/bits"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/image/webp"
)

// bitWriter writes a lossless WebP's stream.
type bitWriter struct {
	out  []byte
	free int // bits left in the last byte
}

// put writes n bits of each of vs, the lowest first.
func (b *bitWriter) put(n int, vs ...int) {
	for _, v := range vs {
		for i := range n {
			if b.free == 0 {
				b.out, b.free = append(b.out, 0), 8
			}
			b.out[len(b.out)-1] |= byte(v>>i&1) << (8 - b.free)
			b.free--
		}
	}
}

// symbol writes an n-bit prefix code, which goes highest bit first.
func (b *bitWriter) symbol(n, code int) {
	for i := range n {
		b.put(1, code>>(n-1-i))
	}
}

// only writes a code whose one symbol, under 256, takes no bits.
func (b *bitWriter) only(symbol int) {
	b.put(1, 1, 0, 1)
	b.put(8, symbol)
}

// either writes a code of a bit for each of two symbols.
func (b *bitWriter) either(zero, one int) {
	b.put(1, 1, 1, 1)
	b.put(8, zero, one)
}

// solid writes the codes of an image all of one colour, which is all there
// is of it.
func (b *bitWriter) solid(argb int) {
	for _, shift := range []int{8, 16, 0, 24} {
		b.only(argb >> shift & 255)
	}
	b.only(0)
}

// run is some symbols in a row whose codes have the same length.
type run struct{ symbols, bits int }

// lengths writes a code by the length of each symbol's: runs' in turn. Their
// own code has 13 of 4 bits and 6 of 5, and one is repeated with a 16 where
// it can be. A run of 17 or 18 is one of those, which stand for zeros.
func (b *bitWriter) lengths(runs ...run) { b.firstLengths(-1, runs...) }

// firstLengths is lengths saying how many are written, if it's not -1; the
// rest are 0.
func (b *bitWriter) firstLengths(written int, runs ...run) {
	b.put(1, 0)
	b.put(4, 19-4)
	for range 13 {
		b.put(3, 4) // for 17, 18, 0 to 5, 16 and 6 to 9
	}
	for range 6 {
		b.put(3, 5) // for 10 to 15
	}
	length := func(n int) { // 0 to 9, 16, 17 and 18 have the codes of 4 bits, in that order
		switch {
		case n < 10:
			b.symbol(4, n)
		case n < 16:
			b.symbol(5, 2*13+n-10)
		default:
			b.symbol(4, n-6)
		}
	}
	if written < 0 {
		b.put(1, 0)
	} else {
		b.put(1, 1)
		b.put(3, 4) // in 10 bits
		b.put(10, written-2)
	}
	for _, r := range runs {
		if r.bits > 16 {
			length(r.bits)
			b.put([]int{3, 7}[r.bits-17], r.symbols-[]int{3, 11}[r.bits-17])
			continue
		}
		length(r.bits)
		for left := r.symbols - 1; left > 0; {
			if left < 3 || r.bits == 0 {
				length(r.bits)
				left--
				continue
			}
			n := min(left, 6)
			length(16)
			b.put(2, n-3)
			left -= n
		}
	}
}

// chunk is a RIFF chunk, padded to an even size.
func chunk(id string, data []byte) []byte {
	out := binary.LittleEndian.AppendUint32([]byte(id), uint32(len(data)))
	out = append(out, data...)
	return append(out, make([]byte, len(data)&1)...)
}

func riffWebP(chunks ...[]byte) []byte {
	data := append([]byte("WEBP"), bytes.Join(chunks, nil)...)
	return chunk("RIFF", data)
}

// vp8l is a lossless image's chunk, whose stream write writes after its
// size.
func vp8l(w, h int, write func(*bitWriter)) []byte {
	b := &bitWriter{}
	b.put(8, 0x2f)
	b.put(14, w-1, h-1)
	b.put(4, 0) // whether it's transparent, and its version
	write(b)
	return chunk("VP8L", b.out)
}

// vp8x is the chunk with the size of a WebP that has transparency.
func vp8x(w, h int) []byte {
	data := binary.LittleEndian.AppendUint32(nil, 0x10)
	data = append(data, byte(w-1), byte((w-1)>>8), byte((w-1)>>16))
	return chunk("VP8X", append(data, byte(h-1), byte((h-1)>>8), byte((h-1)>>16)))
}

// even is a code for so many symbols whose lengths differ by a bit at most:
// the first short of them have one of n bits, the others one more.
func even(symbols int) (n, short int) {
	n = bits.Len(uint(symbols)) - 1
	return n, 2<<n - symbols
}

// evenly writes an even code for each number of symbols.
func (b *bitWriter) evenly(symbols ...int) {
	for _, s := range symbols {
		n, short := even(s)
		if short == s {
			b.lengths(run{s, n})
		} else {
			b.lengths(run{short, n}, run{s - short, n + 1})
		}
	}
}

// of writes symbol s in an even code of so many.
func (b *bitWriter) of(symbols, s int) {
	if n, short := even(symbols); s < short {
		b.symbol(n, s)
	} else {
		b.symbol(n+1, s+short)
	}
}

// number writes a length or a distance from 1 up, whose symbol comes after
// the first before of so many.
func (b *bitWriter) number(symbols, before, v int) {
	v--
	if v < 4 {
		b.of(symbols, before+v)
		return
	}
	n := bits.Len(uint(v)) - 2
	b.of(symbols, before+2*n+v>>n)
	b.put(n, v&(1<<n-1))
}

// groups writes that an image has so many groups of codes and the image of
// which one each of its tiles of 4×4 has.
func (b *bitWriter) groups(tiles []int) {
	b.put(1, 1)
	b.put(3, 0)
	b.put(1, 0) // no cache
	b.evenly(256+24, 256)
	b.only(0)
	b.only(0)
	b.only(0)
	for _, g := range tiles {
		b.of(256+24, g&255)
		b.of(256, g>>8)
	}
}

// tables is a black image with n groups of codes of about 80 KB each, one
// for each 4×4 tile, 48 to a row.
func tables(n int) []byte {
	const across = 48
	down := (n + across - 1) / across
	return riffWebP(vp8l(4*across, 4*down, func(b *bitWriter) {
		b.put(1, 0, 1)
		b.put(4, 11) // 2048 colours are cached
		tiles := make([]int, across*down)
		for i := range tiles {
			tiles[i] = min(i, n-1)
		}
		b.groups(tiles)
		const greens = 256 + 24 + 2048
		for range n {
			b.evenly(greens, 256, 256, 256)
			b.only(0)
		}
		for range 16 * across * down {
			b.of(greens, 0)
			b.of(256, 0)
			b.of(256, 0)
			b.of(256, 255)
		}
	}))
}

// A small WebP can hold tables of codes that take far more memory than its
// pixels. One with too many is refused before it's decoded, not one that
// fits.
func TestShrinkWebPTables(t *testing.T) {
	body := tables(2400)
	var err error
	used := totalAlloc(func() { _, _, err = Shrink(body) })
	if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "192×200 webp takes 44 MB") {
		t.Errorf("2400 groups in %d KB: %v", len(body)>>10, err)
	}
	if used > maxDecodedBytes {
		t.Errorf("refusing it allocated %d MB", used>>20)
	}
	cover, _, err := Shrink(tables(480))
	if err != nil {
		t.Fatal(err)
	}
	if img, _ := decode(t, cover); size(img) != image.Pt(192, 40) || !near(img.At(100, 20), color.RGBA{A: 255}) {
		t.Errorf("480 groups: %v, %v", size(img), img.At(100, 20))
	}
}

// The estimate is what x/image allocates, give or take its buffers, the
// codes of the images within the image, and what the allocator rounds up.
// Not parallel: other tests' allocations would count.
func TestWebPEstimateMatchesDecode(t *testing.T) {
	const side = 1024
	lossless := func(write func(*bitWriter)) []byte { return riffWebP(vp8l(side, side, write)) }
	palette := func(colours int) []byte {
		return lossless(func(b *bitWriter) {
			b.put(1, 1)
			b.put(2, 3)
			b.put(8, colours-1)
			b.put(1, 0)
			b.solid(0x01000000)
			b.put(1, 0, 0, 0)
			b.solid(0)
		})
	}
	bodies := map[string][]byte{
		"plain": lossless(func(b *bitWriter) {
			b.put(1, 0, 0, 0)
			b.solid(0xff102030)
		}),
		"every transform": lossless(func(b *bitWriter) {
			b.put(1, 1)
			b.put(2, 0) // the predictor, in tiles of 4×4
			b.put(3, 0)
			b.put(1, 0)
			b.solid(0)
			b.put(1, 1)
			b.put(2, 3) // 4 colours, 4 in a pixel
			b.put(8, 3)
			b.put(1, 0)
			b.solid(0)
			b.put(1, 1)
			b.put(2, 1) // colour, in tiles of 4×4 of those
			b.put(3, 0)
			b.put(1, 0)
			b.solid(0)
			b.put(1, 1)
			b.put(2, 2) // green taken from the others
			b.put(1, 0, 0, 0)
			b.solid(0)
		}),
		"2 colours": palette(2), "3 colours": palette(3), "4 colours": palette(4), "5 colours": palette(5),
		"16 colours": palette(16), "17 colours": palette(17),
		// Groups that no tile has aren't kept when they're over 1000, or more
		// than the tiles.
		"1000 groups, 2 used": lossless(func(b *bitWriter) { few(b, side*side/16, 1000) }),
		"1001 groups, 2 used": lossless(func(b *bitWriter) { few(b, side*side/16, 1001) }),
		"tile for each group": riffWebP(vp8l(400, 32, func(b *bitWriter) { few(b, 800, 800) })),
		"tile too few":        riffWebP(vp8l(400, 32, func(b *bitWriter) { few(b, 800, 801) })),
		// Every code's own lengths are in a code too.
		"many short codes, 2 used": riffWebP(vp8l(192, 220, func(b *bitWriter) {
			fewOf(b, 48*55, 2600, func() {
				for _, symbols := range alphabets(0) {
					b.lengths(run{1, 1}, run{symbols - 1, 0})
				}
			})
		})),
		"many short codes": riffWebP(vp8l(400, 32, func(b *bitWriter) {
			fewOf(b, 800, 800, func() {
				for _, symbols := range alphabets(0) {
					b.lengths(run{2, 1}, run{symbols - 2, 0})
				}
			})
			b.put(1, make([]int, 4*400*32)...)
		})),
		"plain transparency": riffWebP(vp8x(400, 301), chunk("ALPH", make([]byte, 1+400*301)), lossyFrame(t)),
		"tables":             tables(480),
	}
	seeds, _ := filepath.Glob("testdata/seeds/*.webp")
	if len(seeds) == 0 {
		t.Fatal("no test images")
	}
	for _, path := range seeds {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		bodies[filepath.Base(path)] = body
	}
	for name, body := range bodies {
		cfg, err := webp.DecodeConfig(bytes.NewReader(body))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		need, err := webpBytes(body, image.Pt(cfg.Width, cfg.Height))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		used := int64(totalAlloc(func() { _, err = webp.Decode(bytes.NewReader(body)) }))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		slack := int64(96 << 10)
		if name == "tables" {
			slack = need / 32
		}
		if used < need-slack || used > need+slack {
			t.Errorf("%s: allocated %d bytes, estimated %d", name, used, need)
		}
	}
}

// few writes an image of one colour with that many groups of codes and
// tiles, the first tile having the last group and the others the first.
func few(b *bitWriter, tiles, groups int) {
	fewOf(b, tiles, groups, func() { b.solid(0) })
}

// fewOf is few with what writes each group.
func fewOf(b *bitWriter, tiles, groups int, group func()) {
	b.put(1, 0, 0, 1)
	b.put(3, 0) // of 4×4
	b.put(1, 0) // no cache
	last := groups - 1
	b.either(0, last&255)
	b.either(0, last>>8)
	b.only(0)
	b.only(0)
	b.only(0)
	b.put(2, 3)
	for range tiles - 1 {
		b.put(2, 0)
	}
	for range groups {
		group()
	}
}

// lossyFrame is the 400×301 lossy image of the seeds, without its
// transparency.
func lossyFrame(t *testing.T) []byte {
	t.Helper()
	body, err := os.ReadFile("testdata/seeds/lossy-alpha.webp")
	if err != nil {
		t.Fatal(err)
	}
	return body[bytes.Index(body, []byte("VP8 ")):]
}

// patch writes an image of random colours, repeats from every distance near
// a pixel and further, and colours from its cache. An image within another
// doesn't say that it has no transforms and one group.
func patch(b *bitWriter, w, h, cacheBits int, within bool) {
	rng := rand.New(rand.NewPCG(1, 2))
	if !within {
		b.put(1, 0)
	}
	greens := 256 + 24
	if cacheBits == 0 {
		b.put(1, 0)
	} else {
		greens += 1 << cacheBits
		b.put(1, 1)
		b.put(4, cacheBits)
	}
	if !within {
		b.put(1, 0)
	}
	b.evenly(greens, 256, 256, 256, 40)
	for i := 0; i < w*h; {
		from, n := 1+rng.IntN(150), min(1+rng.IntN(20), w*h-i)
		switch kind := rng.IntN(8); {
		case kind == 0 && cacheBits > 0:
			b.of(greens, 256+24+rng.IntN(1<<cacheBits))
			i++
		case kind < 4 && distance(w, from) <= i:
			b.number(greens, 256, n)
			b.number(40, 0, from)
			i += n
		default:
			b.of(greens, rng.IntN(256))
			for range 3 {
				b.of(256, rng.IntN(256))
			}
			i++
		}
	}
}

// An image within the image, which says how many groups there are, is read
// as x/image reads it.
func TestWebPPixels(t *testing.T) {
	t.Parallel()
	const w, h = 40, 60
	for _, cacheBits := range []int{0, 1, 4, 11} {
		img, err := webp.Decode(bytes.NewReader(riffWebP(vp8l(w, h, func(b *bitWriter) { patch(b, w, h, cacheBits, false) }))))
		if err != nil {
			t.Fatal(err)
		}
		var want []uint32
		for p := img.(*image.NRGBA).Pix; len(p) > 0; p = p[4:] {
			want = append(want, uint32(p[3])<<24|uint32(p[0])<<16|uint32(p[1])<<8|uint32(p[2]))
		}
		in := &bitWriter{}
		patch(in, w, h, cacheBits, true)
		b := &bitReader{data: in.out}
		if got := b.pixels(w, h); b.bad || !slices.Equal(got, want) {
			t.Errorf("%d bits of cache: read otherwise (bad: %v)", cacheBits, b.bad)
		}
		if b.at <= 8*(len(in.out)-1) {
			t.Errorf("%d bits of cache: read %d bits of %d bytes", cacheBits, b.at, len(in.out))
		}
	}
}

// What can't be read as the decoder reads it is refused before it's
// decoded, or a file could hide its tables that way.
func TestWebPBytesRefuses(t *testing.T) {
	t.Parallel()
	const side = 64
	lossless := func(write func(*bitWriter)) []byte { return riffWebP(vp8l(side, side, write)) }
	group := func(green func(*bitWriter)) []byte { // one group, whose first code is green
		return lossless(func(b *bitWriter) {
			b.put(1, 0, 0, 0)
			green(b)
			b.only(0)
			b.only(0)
			b.only(0)
			b.only(0)
			b.put(8, make([]int, side*side)...)
		})
	}
	plain := func(b *bitWriter) {
		b.put(1, 0, 0, 0)
		b.solid(0)
	}
	distances := func(only int) []byte {
		return lossless(func(b *bitWriter) {
			b.put(1, 0, 0, 0)
			for range 4 {
				b.only(0)
			}
			b.only(only)
		})
	}
	transform := func(b *bitWriter, kind int) { // of 4×4 tiles, all 0
		b.put(1, 1)
		b.put(2, kind)
		b.put(3, 0)
		b.put(1, 0)
		b.solid(0)
	}
	// repeat is one whose predictor's 16×16 pixels are one, repeated for so
	// many from a distance.
	repeat := func(n, from int) []byte {
		return lossless(func(b *bitWriter) {
			b.put(1, 1)
			b.put(2, 0)
			b.put(3, 0)
			b.put(1, 0)
			b.evenly(256 + 24)
			b.only(0)
			b.only(0)
			b.only(0)
			b.evenly(40)
			b.of(256+24, 0)
			b.number(256+24, 256, n)
			b.number(40, 0, from)
			plain(b)
		})
	}
	alpha := chunk("ALPH", append([]byte{1}, vp8l(side, side, plain)[8+5:]...))
	for name, c := range map[string]struct {
		body []byte
		ok   bool
	}{
		"plain":                      {lossless(plain), true},
		"nothing":                    {nil, false},
		"no chunks":                  {riffWebP(), false},
		"a chunk's name":             {riffWebP([]byte("VP8L\x00\x00\x00")), false},
		"only other chunks":          {riffWebP(chunk("EXIF", []byte{1, 2, 3})), false},
		"after another, padded":      {riffWebP(chunk("EXIF", []byte{1, 2, 3}), vp8l(side, side, plain)), true},
		"an empty image":             {riffWebP(chunk("VP8L", nil)), false},
		"cut short":                  {riffWebP(chunk("VP8L", vp8l(side, side, plain)[8:8+8])), false},
		"transparency":               {riffWebP(alpha, chunk("VP8 ", nil)), true},
		"empty transparency":         {riffWebP(chunk("ALPH", nil), chunk("VP8 ", nil)), false},
		"transparency cut short":     {riffWebP(chunk("ALPH", []byte{1, 0}), chunk("VP8 ", nil)), false},
		"transparency twice":         {riffWebP(alpha, alpha, chunk("VP8 ", nil)), false},
		"transparency over lossless": {riffWebP(alpha, vp8l(side, side, plain)), false},
		"two transforms": {lossless(func(b *bitWriter) {
			transform(b, 0)
			transform(b, 1)
			plain(b)
		}), true},
		"a transform twice": {lossless(func(b *bitWriter) {
			transform(b, 1)
			transform(b, 1)
			plain(b)
		}), false},
		"a cache of no bits": {lossless(func(b *bitWriter) {
			b.put(1, 0, 1)
			b.put(4, 0)
			b.put(1, 0)
			b.solid(0)
		}), false},
		"a cache of 12 bits": {lossless(func(b *bitWriter) {
			b.put(1, 0, 1)
			b.put(4, 12)
			b.put(1, 0)
			b.solid(0)
		}), false},
		"most groups": {lossless(func(b *bitWriter) { few(b, 256, 2600) }), true},
		"too many":    {lossless(func(b *bitWriter) { few(b, 256, 2601) }), false},
		"full code":   {group(func(b *bitWriter) { b.lengths(run{2, 1}, run{278, 0}) }), true},
		"one symbol":  {group(func(b *bitWriter) { b.lengths(run{1, 9}, run{279, 0}) }), true},
		// x/image reads these two, browsers don't.
		"code with room left": {group(func(b *bitWriter) { b.lengths(run{3, 2}, run{277, 0}) }), false},
		"all 15 bits":         {group(func(b *bitWriter) { b.lengths(run{280, 15}) }), false},
		"code too full":       {group(func(b *bitWriter) { b.lengths(run{3, 1}, run{277, 0}) }), false},
		"no symbols":          {group(func(b *bitWriter) { b.lengths(run{280, 0}) }), false},
		"zeros in runs": {group(func(b *bitWriter) {
			b.lengths(run{1, 1}, run{138, 18}, run{11, 18}, run{10, 17}, run{3, 17}, run{1, 1}, run{116, 18})
		}), true},
		"zeros past the end":   {group(func(b *bitWriter) { b.lengths(run{2, 1}, run{138, 18}, run{138, 18}, run{3, 17}) }), false},
		"first lengths":        {group(func(b *bitWriter) { b.firstLengths(2, run{2, 1}) }), true},
		"all as first lengths": {group(func(b *bitWriter) { b.firstLengths(280, run{2, 1}, run{278, 0}) }), true},
		"one length more":      {group(func(b *bitWriter) { b.firstLengths(281, run{2, 1}, run{278, 0}) }), false},
		"last distance":        {distances(39), true},
		"distance past those":  {distances(40), false},
		"repeats to the end":   {repeat(255, 120+1), true},
		"repeats past it":      {repeat(256, 120+1), false},
		"repeats from before":  {repeat(255, 120+2), false},
	} {
		if _, err := webpBytes(c.body, image.Pt(side, side)); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Small ones by hand, and what's too large whatever its codes, which is known
// without reading them.
func TestWebPBytesExact(t *testing.T) {
	t.Parallel()
	const (
		table  = 24 + 4*128
		node   = 9
		length = 4 // of a code, and a code
	)
	for name, c := range map[string]struct {
		green func(*bitWriter)
		want  int64
	}{
		"a symbol":    {func(b *bitWriter) { b.only(0) }, node},
		"two symbols": {func(b *bitWriter) { b.either(0, 1) }, 3 * node},
		// All 280 lengths, themselves in a code of 19 symbols.
		"a symbol by its length":   {func(b *bitWriter) { b.lengths(run{1, 1}, run{279, 0}) }, 280*length + 19*length + 37*node + node},
		"two symbols by their own": {func(b *bitWriter) { b.lengths(run{2, 1}, run{278, 0}) }, 280*length + 19*length + 37*node + 280*length + 3*node},
	} {
		body := riffWebP(vp8l(1, 1, func(b *bitWriter) {
			b.put(1, 0, 0, 0)
			c.green(b)
			for range 4 {
				b.only(0)
			}
		}))
		if need, err := webpBytes(body, image.Pt(1, 1)); need != 4+5*table+4*node+c.want || err != nil {
			t.Errorf("%s: %d bytes, %v", name, need, err)
		}
	}
	body := riffWebP(chunk("VP8L", nil))
	if need, err := webpBytes(body, image.Pt(4096, 2817)); need != 4*4096*2817 || err != nil {
		t.Errorf("%d bytes, %v", need, err)
	}
	if _, err := webpBytes(body, image.Pt(4096, 2816)); err == nil {
		t.Error("one that might fit isn't read")
	}
	// 896 of its groups take just what an image may.
	body = riffWebP(vp8l(3031, 3392, func(b *bitWriter) { few(b, 758*848, 897) }))
	if need, err := webpBytes(body, image.Pt(3031, 3392)); need != maxDecodedBytes+5*(24+4*128+9) || err != nil {
		t.Errorf("%d bytes over, %v", need-maxDecodedBytes, err)
	}
	// The decoder makes room for as much as a lossy one's chunk says it has.
	lossy := chunk("VP8 ", nil)
	lossy[6] = 100
	if need, err := webpBytes(riffWebP(lossy), image.Pt(16, 16)); need != 100<<16+16*16*3/2+4 || err != nil {
		t.Errorf("%d bytes, %v", need, err)
	}
}
