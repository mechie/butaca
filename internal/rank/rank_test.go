package rank

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func TestBetween(t *testing.T) {
	cases := [][2]string{
		{"", ""}, {"", "V"}, {"V", ""}, {"a", "b"}, {"a", "a1"}, {"a1", "a2"},
		{"0001", "0002"}, {"", "01"}, {"z", ""}, {"zz", ""}, {"", "001"}, {"Az", "B"},
	}
	for _, c := range cases {
		k, err := Between(c[0], c[1])
		if err != nil {
			t.Errorf("Between(%q, %q): %v", c[0], c[1], err)
			continue
		}
		if !(c[0] < k) || (c[1] != "" && !(k < c[1])) || !valid(k) {
			t.Errorf("Between(%q, %q) = %q", c[0], c[1], k)
		}
	}
	for _, bad := range [][2]string{{"b", "a"}, {"a", "a"}, {"a0", ""}, {"", "a-"}} {
		if k, err := Between(bad[0], bad[1]); err == nil {
			t.Errorf("Between(%q, %q) = %q, want an error", bad[0], bad[1], k)
		}
	}
}

// Random inserts and moves keep the list in key order with short keys.
func TestRandomInserts(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	keys := []string{midpoint("", "")}
	for range 5000 {
		i := r.IntN(len(keys) + 1)
		a, b := "", ""
		if i > 0 {
			a = keys[i-1]
		}
		if i < len(keys) {
			b = keys[i]
		}
		k, err := Between(a, b)
		if err != nil {
			t.Fatal(err)
		}
		keys = slices.Insert(keys, i, k)
	}
	if !slices.IsSorted(keys) {
		t.Fatal("keys out of order")
	}
	if len(slices.Compact(slices.Clone(keys))) != len(keys) {
		t.Fatal("duplicate keys")
	}
	longest := 0
	for _, k := range keys {
		longest = max(longest, len(k))
	}
	if longest > 12 {
		t.Errorf("longest key %d characters", longest)
	}
}

// Always inserting at the top, the worst case for a list kept by hand.
func TestRepeatedTop(t *testing.T) {
	first := midpoint("", "")
	for range 1000 {
		k, err := Between("", first)
		if err != nil {
			t.Fatal(err)
		}
		first = k
	}
	if len(first) > 200 {
		t.Errorf("key grew to %d characters", len(first))
	}
}

func TestSpread(t *testing.T) {
	for _, n := range []int{0, 1, 2, 61, 62, 63, 3843, 3844, 5000} {
		keys := Spread(n)
		if len(keys) != n || !slices.IsSorted(keys) || len(slices.Compact(slices.Clone(keys))) != n {
			t.Fatalf("Spread(%d): %d keys, sorted %v", n, len(keys), slices.IsSorted(keys))
		}
		for _, k := range keys {
			if !valid(k) || k == "" || len(k) > 3 {
				t.Fatalf("Spread(%d) made %q", n, k)
			}
		}
		if n > 0 {
			if _, err := Between("", keys[0]); err != nil {
				t.Errorf("Spread(%d): no room before %q: %v", n, keys[0], err)
			}
		}
	}
}
