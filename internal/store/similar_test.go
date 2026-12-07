package store

import (
	"slices"
	"testing"
)

func TestFoldTitle(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"The Lighthouse":        "lighthouse",
		"L'Ombra del Vent":      "ombra del vent",
		"Cel·la  Única!":        "cella unica",
		"Els Pastorets":         "pastorets",
		"A":                     "a",
		"Ōkami: Remastered":     "okami remastered",
		"Don't Starve":          "dont starve",
		"Les Misérables (2012)": "miserables 2012",
	} {
		if got := foldTitle(in); got != want {
			t.Errorf("foldTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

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
	titles := func(typ, q string) []string {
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
		{"movie", "gl", nil},
		{"movie", "Lantern", nil},
	} {
		if got := titles(c.typ, c.q); !slices.Equal(got, c.want) {
			t.Errorf("Similar(%q, %q) = %q, want %q", c.typ, c.q, got, c.want)
		}
	}
	if es, _ := s.Similar(ctx, user("other@example.com"), "movie", "glass orchard", 10); len(es) != 0 {
		t.Errorf("another user's library: %d matches", len(es))
	}
}
