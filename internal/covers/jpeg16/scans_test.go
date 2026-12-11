package jpeg16

import (
	"bytes"
	"errors"
	"testing"
)

// manyScans is a progressive grayscale w×h JPEG with n scans that each
// skip every block in end-of-band runs, a few bytes a scan.
func manyScans(w, h, n int) []byte {
	out := []byte{0xff, 0xd8}
	segment := func(marker byte, data ...byte) {
		out = append(out, 0xff, marker, byte((len(data)+2)>>8), byte(len(data)+2))
		out = append(out, data...)
	}
	segment(dqtMarker, append([]byte{0}, bytes.Repeat([]byte{1}, blockSize)...)...)
	segment(sof2Marker, 8, byte(h>>8), byte(h), byte(w>>8), byte(w), 1, 1, 0x11, 0)
	// AC table 0 has one code, 0, for the longest run: 14 more bits.
	table := make([]byte, 18)
	table[0], table[1], table[17] = 0x10, 1, 0xe0
	segment(dhtMarker, table...)

	var data []byte
	var acc, nBits uint32
	put := func(v, n uint32) {
		acc, nBits = acc<<n|v, nBits+n
		for nBits >= 8 {
			nBits -= 8
			b := byte(acc >> nBits)
			data = append(data, b)
			if b == 0xff {
				data = append(data, 0)
			}
		}
	}
	for blocks := ((w + 7) / 8) * ((h + 7) / 8); blocks > 0; blocks -= 1<<15 - 1 {
		put(0, 1)
		put(1<<14-1, 14)
	}
	put(0x7f, 7)
	for range n {
		segment(sosMarker, 1, 1, 0x00, 1, blockSize-1, 0)
		out = append(out, data...)
	}
	return append(out, 0xff, eoiMarker)
}

// Each scan of a grayscale image is a pass over its blocks.
func TestScanBudget(t *testing.T) {
	t.Parallel()
	same(t, manyScans(100, 60, maxScanPasses))
	if _, err := Decode(bytes.NewReader(manyScans(100, 60, maxScanPasses+1))); !errors.Is(err, errTooManyScans) {
		t.Errorf("%d scans: %v", maxScanPasses+1, err)
	}
}
