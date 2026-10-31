package pid

import (
	"bytes"
	"testing"
)

func codec(t *testing.T, fill byte) *Codec {
	t.Helper()
	c, err := New(bytes.Repeat([]byte{fill}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRoundTrip(t *testing.T) {
	c := codec(t, 1)
	seen := map[string]bool{}
	for _, id := range []int64{1, 2, 3, 41, 42, 1 << 31, 1<<32 + 1, 1<<62 + 5, 1<<63 - 1} {
		s := c.Encode(id)
		if len(s) != Len {
			t.Errorf("%d: %q is %d long", id, s, len(s))
		}
		if seen[s] {
			t.Errorf("%d: %q twice", id, s)
		}
		seen[s] = true
		if got, ok := c.Decode(s); !ok || got != id {
			t.Errorf("%d: %q decodes to %d %v", id, s, got, ok)
		}
	}
}

func TestDecodeRefuses(t *testing.T) {
	c := codec(t, 1)
	good := c.Encode(42)
	for _, s := range []string{
		"", "42", "0000000000042", good[:Len-1], good + "a", "ABCDEFGHIJKLM", "abcdefghijk1m",
		good[:Len-1] + "b", // the spare bit set: another spelling of a valid ID
	} {
		if id, ok := c.Decode(s); ok {
			t.Errorf("%q decoded to %d", s, id)
		}
	}
	if _, ok := c.Decode(c.Encode(0)); ok {
		t.Error("decoded 0")
	}
	if _, ok := c.Decode(c.Encode(-5)); ok {
		t.Error("decoded a negative ID")
	}
}

func TestKeyed(t *testing.T) {
	a, b := codec(t, 1), codec(t, 2)
	if a.Encode(7) == b.Encode(7) {
		t.Error("same encoding under different keys")
	}
	if id, ok := b.Decode(a.Encode(7)); ok && id == 7 {
		t.Error("another key's ID decoded")
	}
	if _, err := New(make([]byte, 16)); err == nil {
		t.Error("short key accepted")
	}
}

func TestNeighboursLookUnrelated(t *testing.T) {
	c := codec(t, 1)
	a, b := c.Encode(100), c.Encode(101)
	same := 0
	for i := range Len - 1 {
		if a[i] == b[i] {
			same++
		}
	}
	if same > 4 {
		t.Errorf("%q and %q share %d of %d characters", a, b, same, Len-1)
	}
}
