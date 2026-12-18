package provider

import "testing"

// FuzzScrubEmail checks that no email address is left in a title after
// scrubbing, however the pieces taken out leave the rest.
func FuzzScrubEmail(f *testing.F) {
	for _, s := range []string{
		"Harbor Tales (private feed for someone@example.com)", "Harbor Tales: a+b@mail.example.org",
		"a@b(x@y.z).c", "x (a) b@c.d", "Q@A", "[a@b.c] [d@e.f]",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out, _ := ScrubEmail(s)
		if HasEmail(out) {
			t.Fatalf("ScrubEmail(%q) = %q, which holds an address", s, out)
		}
	})
}
