package titles

import (
	"slices"
	"testing"
)

func TestFold(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"The Long Orbit":            "long orbit",
		"Salt & Static":             "salt and static",
		"Nöel's Café: Part II":      "noels cafe part 2",
		"L'Hivern":                  "hivern",
		"L’Ombra del Vent":          "ombra del vent",
		"L'":                        "l",
		"  A  ":                     "a",
		"Els Dies Grisos (Edició)":  "dies grisos edicio",
		"Lighthouse—Keeper's Diary": "lighthouse keepers diary",
		"Cel·la  Única!":            "cella unica",
		"Ōkami: Remastered":         "okami remastered",
		"Don't Starve":              "dont starve",
		"Les Misérables (2012)":     "miserables 2012",
		"Una Nit Llarga":            "nit llarga",
		"Der Lange Weg":             "der lange weg",
		"Die Hard":                  "die hard",
		"Final Fantasy XIV":         "final fantasy 14",
		"Ştiinţă și Ąźł":            "stiinta si azl",
		"Straße Ærø Œuvre":          "strasse aero oeuvre",
		"Chapter IV, Part VI":       "chapter 4 part 6",
		"I, V and X":                "i v and x",
	} {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPlain(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"The Long Orbit":        "the long orbit",
		"Final Fantasy VII":     "final fantasy vii",
		"L'Hivern & Cel·la!":    "lhivern and cella",
		"Les Misérables (2012)": "les miserables 2012",
	} {
		if got := Plain(in); got != want {
			t.Errorf("Plain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNames(t *testing.T) {
	t.Parallel()
	for in, want := range map[string][]string{
		"Ana Ruiz":                       {"ana ruiz"},
		"Kim and Lee Ortega":             {"kim", "lee ortega"},
		"Ruiz, Ana & Sam Núñez":          {"ruiz", "ana", "sam nunez"},
		"Ana Ruiz · Orbit books":         {"ana ruiz orbit books"},
		"":                               nil,
		"Alexandra Anderson, , Sam Park": {"alexandra anderson", "sam park"},
	} {
		if got := Names(in); !slices.Equal(got, want) {
			t.Errorf("Names(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMainAndSubtitle(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, main, sub string }{
		{"Northbound", "Northbound", ""},
		{"Northbound: The Return", "Northbound", "The Return"},
		{"Iron Garden - Book Two: Rust", "Iron Garden", "Book Two: Rust"},
		{"Iron Garden: Book Two - Rust", "Iron Garden", "Book Two - Rust"},
		{"Deep Field — Arc 2", "Deep Field", "Arc 2"},
		{": Leading", ": Leading", ""},
		{": Leading - Part", ": Leading", "Part"},
		{"Well-Known", "Well-Known", ""},
	} {
		if got := Main(c.in); got != c.main {
			t.Errorf("Main(%q) = %q, want %q", c.in, got, c.main)
		}
		if got := Subtitle(c.in); got != c.sub {
			t.Errorf("Subtitle(%q) = %q, want %q", c.in, got, c.sub)
		}
	}
}
