package pid

import (
	"bytes"
	"strings"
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
		spareBitSet(good), // another spelling of a valid ID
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

// spareBitSet is s with the 65th bit set: 13 base32 characters hold 65
// bits, and the last character's lowest one carries none of the ID.
func spareBitSet(s string) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz234567"
	i := strings.IndexByte(alphabet, s[Len-1])
	return s[:Len-1] + string(alphabet[i|1])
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

func TestToken(t *testing.T) {
	a := codec(t, 1)
	got := a.Token("bookmark", 1)
	if len(got) != 32 || got != a.Token("bookmark", 1) {
		t.Errorf("token %q isn't 32 characters, the same each time", got)
	}
	for name, other := range map[string]string{
		"user": a.Token("bookmark", 2), "purpose": a.Token("other", 1), "key": codec(t, 2).Token("bookmark", 1),
	} {
		if other == got {
			t.Errorf("another %s has the same token", name)
		}
	}
}
