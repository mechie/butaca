package store

import (
	"slices"
	"testing"
)

func TestSimilar(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	user := func(login string) int64 {
		t.Helper()
		return must[User](t)(shared(s).EnsureUser(ctx, login, "")).ID
	}
	u := user("sim@example.com")
	add := func(typ, title, original string) {
		t.Helper()
		if _, err := s.AddEntry(ctx, u, NewEntry{Type: typ, Title: title, OriginalTitle: original}); err != nil {
			t.Fatal(err)
		}
	}
	add("movie", "The Glass Orchard", "")
	add("movie", "Glass Orchard: The Return", "")
	add("movie", "Orchards of the North", "")
	add("movie", "Night Ferry", "El ferri de nit")
	add("book", "Glass Orchard", "")
	add("movie", "Die Hard", "")
	add("game", "Final Fantasy VII", "")
	add("game", "Final Fantasy XIV", "")
	add("movie", "Rocky III", "")
	add("movie", "Rocky 3: Redux", "")
	add("movie", "!", "")
	add("movie", "?", "")
	similar := func(typ, q string) []string {
		t.Helper()
		es, err := s.Similar(ctx, u, typ, q, 10)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range es {
			out = append(out, e.Work.Title)
		}
		return out
	}
	for _, c := range []struct {
		typ, q string
		want   []string
	}{
		{"movie", "glass orchard", []string{"The Glass Orchard", "Glass Orchard: The Return"}},
		{"movie", "Glass Orchárd — Extended", []string{"The Glass Orchard", "Glass Orchard: The Return"}},
		{"movie", "gla", []string{"The Glass Orchard", "Glass Orchard: The Return"}},
		{"movie", "orchard", []string{"Orchards of the North", "The Glass Orchard", "Glass Orchard: The Return"}},
		{"movie", "ferri de nit", []string{"Night Ferry"}},
		{"", "glass orchard", []string{"The Glass Orchard", "Glass Orchard", "Glass Orchard: The Return"}},
		{"movie", "die", []string{"Die Hard"}},
		{"movie", "the gla", []string{"The Glass Orchard", "Glass Orchard: The Return"}},
		{"game", "VII", []string{"Final Fantasy VII"}},
		{"game", "xiv", []string{"Final Fantasy XIV"}},
		{"game", "final fantasy 7", []string{"Final Fantasy VII"}},
		{"game", "final fantasy 14", []string{"Final Fantasy XIV"}},
		{"movie", "rocky 3", []string{"Rocky III", "Rocky 3: Redux"}},
		{"movie", " ! ", []string{"!"}},
		{"movie", "rocky iii", []string{"Rocky III", "Rocky 3: Redux"}},
		{"movie", "gl", nil},
		{"movie", "Lantern", nil},
	} {
		if got := similar(c.typ, c.q); !slices.Equal(got, c.want) {
			t.Errorf("Similar(%q, %q) = %q, want %q", c.typ, c.q, got, c.want)
		}
	}
	if es, _ := s.Similar(ctx, user("other@example.com"), "movie", "glass orchard", 10); len(es) != 0 {
		t.Errorf("another user's library: %d matches", len(es))
	}
}
