package covers

import (
	"encoding/binary"
	"errors"
	"image"
)

var errWebP = errors.New("a broken WebP")

// webpBytes works out what golang.org/x/image/webp allocates for a WebP of
// this size, freed before it ends or not. Its header doesn't tell: a lossy
// one takes 1.5 bytes a pixel, and more with transparency, and a lossless one
// 4 to 7 and the tables of codes it holds, about 80 KB at most for each of
// up to 2600 groups.
func webpBytes(webp []byte, size image.Point) (int64, error) {
	var need int64
	alpha := false
	for rest := webp[min(12, len(webp)):]; len(rest) >= 8; {
		n := int(binary.LittleEndian.Uint32(rest[4:]))
		data := rest[8:min(8+n, len(rest))]
		switch string(rest[:4]) {
		case "ALPH": // a byte a pixel, as it is or as the green of a lossless image
			if alpha || len(data) == 0 {
				return 0, errWebP
			}
			alpha = true
			need = int64(size.X * size.Y)
			if data[0]&3 == 1 {
				lossless, err := losslessBytes(data[1:], size)
				if err != nil {
					return 0, err
				}
				need += lossless
			}
		case "VP8 ": // whole blocks of 16×16 pixels, and a copy of the chunk, as long as it says it is
			return need + int64(tiles(size.X, 4)*tiles(size.Y, 4)*(16*16*3/2+4)+n), nil
		case "VP8L":
			if alpha { // it holds its own
				return 0, errWebP
			}
			return losslessBytes(data[min(5, len(data)):], size) // after a header with the size
		}
		rest = rest[min(8+n+n&1, len(rest)):]
	}
	return 0, errWebP
}

// losslessBytes is webpBytes for a lossless image. It reads the stream up to
// the image's own pixels, as x/image/vp8l does: what it's named after is in
// https://developers.google.com/speed/webp/docs/webp_lossless_bitstream_specification.
func losslessBytes(stream []byte, size image.Point) (int64, error) {
	need := int64(4 * size.X * size.Y)
	if need > maxDecodedBytes {
		return need, nil // too much already, and the rest takes longer to read the larger it is
	}
	b := &bitReader{data: stream}
	w := size.X
	for seen := [4]bool{}; b.read(1) == 1; {
		transform := b.read(2)
		if seen[transform] {
			return 0, errWebP
		}
		seen[transform] = true
		switch transform {
		case 0, 1: // predictor and colour: an image with a pixel for each tile
			bits := b.read(3) + 2
			need += int64(4 * len(b.pixels(tiles(w, bits), tiles(size.Y, bits))))
		case 3: // a palette: with 16 colours or fewer, a pixel holds several, copied out at the end
			colours := b.read(8) + 1
			b.pixels(colours, 1)
			bits := 0
			switch {
			case colours <= 2:
				bits = 3
			case colours <= 4:
				bits = 2
			case colours <= 16:
				bits = 1
			}
			if bits > 0 {
				w = tiles(w, bits)
				need += int64(4 * w * size.Y)
			}
		}
	}
	cache := b.cache()
	groups, used := 1, []bool(nil) // nil: all of them
	if b.read(1) == 1 {
		bits := b.read(3) + 2
		of := b.pixels(tiles(w, bits), tiles(size.Y, bits)) // each tile's group, in its red and green
		need += int64(4 * len(of))
		for _, argb := range of {
			groups = max(groups, int(argb>>8&0xffff)+1)
		}
		if groups > 2600 { // the most the decoder takes
			return 0, errWebP
		}
		if groups > 1000 || groups > len(of) { // it keeps only those a tile has
			used = make([]bool, groups)
			for _, argb := range of {
				used[argb>>8&0xffff] = true
			}
		}
	}
	for g := range groups {
		if b.bad || need > maxDecodedBytes {
			break
		}
		for _, symbols := range alphabets(cache) {
			c := b.code(symbols)
			need += int64(c.reading)
			if used != nil && !used[g] {
				continue
			}
			if !c.valid {
				return 0, errWebP
			}
			need += int64(24 + 4*128 + c.tree) // with a table to look symbols up
		}
	}
	if b.bad {
		return 0, errWebP
	}
	return need, nil
}

// tiles is how many tiles of 1<<bits cover n.
func tiles(n, bits int) int { return (n + 1<<bits - 1) >> bits }

// bitReader reads a lossless WebP's stream. Past its end, or once it makes
// no sense, it's bad and reads zeros.
type bitReader struct {
	data []byte
	at   int // in bits
	bad  bool
}

// read reads a number of n bits, the lowest first.
func (b *bitReader) read(n int) int {
	v := 0
	for i := range n {
		if b.bad = b.bad || b.at>>3 >= len(b.data); b.bad {
			return 0
		}
		v |= int(b.data[b.at>>3]>>(b.at&7)&1) << i
		b.at++
	}
	return v
}

// cache reads the size of an image's cache of colours, 0 without one.
func (b *bitReader) cache() int {
	if b.read(1) == 0 {
		return 0
	}
	bits := b.read(4)
	if bits < 1 || bits > 11 {
		b.bad = true
	}
	return 1 << bits
}

// alphabets is how many symbols each code of a group has: green (with the
// lengths to repeat, and the cache's colours), red, blue, alpha and the
// distances to repeat from.
func alphabets(cache int) [5]int { return [5]int{256 + 24 + cache, 256, 256, 256, 40} }

// code is a prefix code: how many symbols have a code of each length, and
// the symbols in the order of their codes.
type code struct {
	count   [16]int
	symbols []uint16
	valid   bool
	// What x/image allocates to read it and for its tree.
	reading, tree int
}

// nodes is what a tree of n symbols takes: 8 bytes for each and for each
// fork before them, or 9 with what the allocator rounds up.
func nodes(n int) int { return 9 * (2*n - 1) }

// newCode makes a code from the length of each symbol's. It's valid when no
// bits are left without a symbol, as browsers ask too: x/image reads those
// in a way of its own.
func newCode(lengths []uint8) code {
	var c code
	for _, l := range lengths {
		c.count[l]++
	}
	c.count[0] = 0
	var next [17]int
	left := 1
	for l, n := range c.count {
		next[l+1] = next[l] + n
		left = left<<min(l, 1) - n
		if left < 0 {
			return c
		}
	}
	c.symbols = make([]uint16, next[16])
	for s, l := range lengths {
		if l > 0 {
			c.symbols[next[l]] = uint16(s)
			next[l]++
		}
	}
	c.valid = left == 0 || len(c.symbols) == 1
	c.tree = nodes(len(c.symbols))
	if len(c.symbols) > 1 {
		c.tree += 4 * len(lengths) // their codes
	}
	return c
}

// code reads a code for this many symbols.
func (b *bitReader) code(symbols int) code {
	if b.read(1) == 1 {
		two := b.read(1)
		c := code{symbols: []uint16{uint16(b.read(1 + 7*b.read(1)))}} // #nosec G115 -- 8 bits
		if two == 1 {
			c.symbols, c.count[1] = append(c.symbols, uint16(b.read(8))), 2 // #nosec G115 -- 8 bits
		}
		c.valid = int(max(c.symbols[0], c.symbols[two])) < symbols
		c.tree = nodes(1 + two)
		return c
	}
	// The lengths are written in a code too, whose own lengths come first.
	of := make([]uint8, 19)
	order := [...]int{17, 18, 0, 1, 2, 3, 4, 5, 16, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	for _, s := range order[:b.read(4)+4] {
		of[s] = uint8(b.read(3)) // #nosec G115 -- 3 bits
	}
	in := newCode(of)
	if !in.valid {
		b.bad = true
	}
	written := symbols
	if b.read(1) == 1 {
		if written = b.read(2+2*b.read(3)) + 2; written > symbols {
			b.bad = true
		}
	}
	lengths := make([]uint8, 0, symbols)
	last := 8
	for ; written > 0 && len(lengths) < symbols && !b.bad; written-- {
		l, times := b.next(in), 1
		switch l {
		case 0:
		case 16:
			l, times = last, 3+b.read(2)
		case 17:
			l, times = 0, 3+b.read(3)
		case 18:
			l, times = 0, 11+b.read(7)
		default:
			last = l
		}
		if len(lengths)+times > symbols {
			b.bad = true
			break
		}
		for range times {
			lengths = append(lengths, uint8(l))
		}
	}
	c := newCode(lengths[:symbols])
	c.reading = 4*symbols + in.tree
	return c
}

// next reads a symbol.
func (b *bitReader) next(c code) int {
	if !c.valid {
		b.bad = true
		return 0
	}
	if len(c.symbols) == 1 {
		return int(c.symbols[0])
	}
	at, first, index := 0, 0, 0 // the bits read, and the first code of their length and its symbol
	for _, n := range c.count[1:] {
		at |= b.read(1)
		if at < first+n {
			return int(c.symbols[index+at-first])
		}
		index += n
		first, at = (first+n)<<1, at<<1
	}
	return 0
}

// pixels reads an image within the image, as ARGB.
func (b *bitReader) pixels(w, h int) []uint32 {
	cache := make([]uint32, b.cache())
	var group [5]code
	for i, symbols := range alphabets(len(cache)) {
		group[i] = b.code(symbols)
	}
	pix := make([]uint32, 0, w*h)
	cached := 0 // how many of pix are in the cache
	for len(pix) < w*h && !b.bad {
		green := b.next(group[0])
		switch {
		case green < 256:
			red, blue, alpha := b.next(group[1]), b.next(group[2]), b.next(group[3])
			pix = append(pix, uint32(alpha<<24|red<<16|green<<8|blue)) // #nosec G115 -- each is a byte
		case green < 256+24:
			n := b.number(green - 256)
			from := len(pix) - distance(w, b.number(b.next(group[4])))
			if from < 0 || len(pix)+n > w*h {
				b.bad = true
				break
			}
			for i := range n {
				pix = append(pix, pix[from+i])
			}
		default:
			for _, argb := range pix[cached:] {
				cache[uint64(argb*0x1e35a7bd)*uint64(len(cache))>>32] = argb // the hash's highest bits
			}
			cached = len(pix)
			pix = append(pix, cache[green-256-24])
		}
	}
	return pix
}

// number reads what a length or a distance's symbol stands for.
func (b *bitReader) number(symbol int) int {
	if symbol < 4 {
		return symbol + 1
	}
	bits := (symbol - 2) >> 1
	return (2+symbol&1)<<bits + b.read(bits) + 1
}

// nearby are the pixels that the first 120 distances stand for, nearest first:
// how many rows up, and 8 less how many columns left, a hexadecimal digit
// each.
const nearby = "\x18\x07\x17\x19\x28\x06\x27\x29\x16\x1a\x26\x2a\x38\x05\x37\x39\x15\x1b\x36\x3a" +
	"\x25\x2b\x48\x04\x47\x49\x14\x1c\x35\x3b\x46\x4a\x24\x2c\x58\x45\x4b\x34\x3c\x03" +
	"\x57\x59\x13\x1d\x56\x5a\x23\x2d\x44\x4c\x55\x5b\x33\x3d\x68\x02\x67\x69\x12\x1e" +
	"\x66\x6a\x22\x2e\x54\x5c\x43\x4d\x65\x6b\x32\x3e\x78\x01\x77\x79\x53\x5d\x11\x1f" +
	"\x64\x6c\x42\x4e\x76\x7a\x21\x2f\x75\x7b\x31\x3f\x63\x6d\x52\x5e\x00\x74\x7c\x41" +
	"\x4f\x10\x20\x62\x6e\x30\x73\x7d\x51\x5f\x40\x72\x7e\x61\x6f\x50\x71\x7f\x60\x70"

// distance is how many pixels back a distance goes in rows of w.
func distance(w, code int) int {
	if code > len(nearby) {
		return code - len(nearby)
	}
	at := int(nearby[code-1])
	return max(1, at>>4*w+8-at&15)
}
