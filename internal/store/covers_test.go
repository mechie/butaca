package store

import "testing"

func TestSetCoverReturnsTheFileItReplaces(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	a := anime(t, s, u, 10)

	for _, c := range []struct{ file, replaced string }{
		{"a.jpg", ""},
		{"b.jpg", "a.jpg"},
		{"b.jpg", ""}, // the same file again: nothing to delete
		{"", "b.jpg"},
	} {
		if got := must[string](t)(shared(s).SetCover(ctx, a.WorkID, c.file)); got != c.replaced {
			t.Errorf("SetCover(%q) replaced %q, want %q", c.file, got, c.replaced)
		}
	}

	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Hand-made"}))
	for _, c := range []struct{ file, replaced string }{
		{"a.jpg", ""},
		{"b.jpg", "a.jpg"},
		{"b.jpg", ""},
	} {
		if got := must[string](t)(s.SetCustomCover(ctx, u, e, c.file)); got != c.replaced {
			t.Errorf("SetCustomCover(%q) replaced %q, want %q", c.file, got, c.replaced)
		}
	}
}
