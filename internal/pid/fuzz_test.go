package pid

import "testing"

// Every opaque ID in a URL comes back through Decode. It must refuse
// anything Encode wouldn't write for a positive ID, so each row has one
// spelling and no input decodes to another row by accident.
func FuzzDecode(f *testing.F) {
	c, err := New(make([]byte, 32))
	if err != nil {
		f.Fatal(err)
	}
	for _, id := range []int64{1, 42, 1 << 40, 1<<63 - 1} {
		f.Add(c.Encode(id))
	}
	f.Add("aaaaaaaaaaaaa")
	f.Add("AAAAAAAAAAAAA")
	f.Add("1234567890123")
	f.Fuzz(func(t *testing.T, s string) {
		id, ok := c.Decode(s)
		if !ok {
			return
		}
		if id <= 0 {
			t.Fatalf("%q decodes to %d", s, id)
		}
		if back := c.Encode(id); back != s {
			t.Fatalf("%q decodes to %d, which encodes as %q", s, id, back)
		}
	})
}
