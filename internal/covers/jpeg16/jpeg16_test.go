package jpeg16

import (
	"bytes"
	"image/jpeg"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// testdata holds Go's own JPEG test images: progressive ones in every
// subsampling, a truncated one, and baseline, CMYK and RGB for the paths
// this copy leaves alone.
func testImages(t testing.TB) map[string][]byte {
	paths, err := filepath.Glob("testdata/*.jpeg")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no test images: %v", err)
	}
	out := map[string][]byte{}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(p)] = b
	}
	return out
}

// same reports whether this copy decodes b as image/jpeg does: the same
// image, or an error from both. A file image/jpeg decodes but whose
// coefficients don't fit in 16 bits, or with too many scans, may be
// refused instead.
func same(t *testing.T, b []byte) {
	t.Helper()
	want, wantErr := jpeg.Decode(bytes.NewReader(b))
	got, err := Decode(bytes.NewReader(b))
	switch {
	case err != nil && wantErr != nil:
	case err != nil && err == FormatError("coefficient out of range"):
	case err == errTooManyScans:
	case err != nil || wantErr != nil:
		t.Fatalf("error %v, image/jpeg's %v", err, wantErr)
	case !reflect.DeepEqual(got, want):
		t.Fatalf("decoded %T %v differs from image/jpeg's %T %v", got, got.Bounds(), want, want.Bounds())
	}
}

func TestDecodeMatchesStandardLibrary(t *testing.T) {
	t.Parallel()
	for name, b := range testImages(t) {
		t.Run(name, func(t *testing.T) { same(t, b) })
	}
}

func TestDecodeConfigMatchesStandardLibrary(t *testing.T) {
	t.Parallel()
	for name, b := range testImages(t) {
		got, err := DecodeConfig(bytes.NewReader(b))
		want, wantErr := jpeg.DecodeConfig(bytes.NewReader(b))
		if (err == nil) != (wantErr == nil) || got.Width != want.Width || got.Height != want.Height || got.ColorModel != want.ColorModel {
			t.Errorf("%s: %+v, %v; image/jpeg %+v, %v", name, got, err, want, wantErr)
		}
	}
}

func FuzzDecode(f *testing.F) {
	for _, b := range testImages(f) {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if cfg, err := jpeg.DecodeConfig(bytes.NewReader(b)); err != nil || cfg.Width*cfg.Height > 1<<20 {
			return
		}
		same(t, b)
	})
}

func TestNarrow(t *testing.T) {
	t.Parallel()
	var b block
	b[0], b[63] = -32768, 32767
	n, err := b.narrow()
	if err != nil || n[0] != -32768 || n[63] != 32767 || n.widen() != b {
		t.Fatalf("%v, %v", n, err)
	}
	for _, v := range []int32{32768, -32769} {
		b[5] = v
		if _, err := b.narrow(); err == nil {
			t.Errorf("%d fits in 16 bits", v)
		}
	}
}
