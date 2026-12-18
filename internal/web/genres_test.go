package web

import (
	"slices"
	"testing"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// Genres read alphabetically in Catalan with accents set aside:
// "Bèl·lic" before "Biografia", "Ciència" before "Ciència-ficció".
func TestGenreNames(t *testing.T) {
	t.Parallel()
	ca := i18n.For("ca")
	got := genreNames(ca, []string{"science_fiction", "biography", "comedy", "war", "science", "sports", "strategy"})
	want := []string{"war", "biography", "science", "science_fiction", "comedy", "sports", "strategy"}
	if !slices.Equal(got, want) {
		t.Errorf("Catalan order %q, want %q", got, want)
	}
	if got := genreNames(i18n.For("en"), []string{"war", "biography", "comedy"}); !slices.Equal(got, []string{"biography", "comedy", "war"}) {
		t.Errorf("English order %q", got)
	}
	// A genre this release doesn't know (an older or newer one's) has no
	// name to show.
	if got := genreLinks(i18n.For("en"), []string{"war", "a_new_one"}); !slices.Equal(got, []genreLink{{"war", "War"}}) {
		t.Errorf("with an unknown genre %q", got)
	}
}

// The library filter shows its most common genres first, a tie by name,
// then the rest by name; a genre picked that no entry has comes last.
func TestGenresByUse(t *testing.T) {
	t.Parallel()
	ca := i18n.For("ca")
	counts := []store.GenreCount{{Genre: "drama", Entries: 5}, {Genre: "music", Entries: 1}, {Genre: "war", Entries: 2}, {Genre: "comedy", Entries: 9}, {Genre: "fantasy", Entries: 1}, {Genre: "biography", Entries: 2}}
	for _, c := range []struct {
		top    int
		picked []string
		want   []string
	}{
		{2, nil, []string{"comedy", "drama", "war", "biography", "fantasy", "music"}},
		{3, nil, []string{"comedy", "drama", "war", "biography", "fantasy", "music"}},
		{4, nil, []string{"comedy", "drama", "war", "biography", "fantasy", "music"}},
		{5, nil, []string{"comedy", "drama", "war", "biography", "fantasy", "music"}},
		{3, []string{"western", "music", "nope"}, []string{"comedy", "drama", "war", "biography", "fantasy", "music", "western"}},
		{0, []string{"adventure"}, []string{"adventure", "war", "biography", "comedy", "drama", "fantasy", "music"}},
		{10, nil, []string{"comedy", "drama", "war", "biography", "fantasy", "music"}},
	} {
		if got := genresByUse(ca, counts, c.picked, c.top); !slices.Equal(got, c.want) {
			t.Errorf("top %d, picked %q: %q, want %q", c.top, c.picked, got, c.want)
		}
	}
	// By count before name: "Música" with more entries goes ahead.
	if got := genresByUse(ca, []store.GenreCount{{Genre: "biography", Entries: 1}, {Genre: "music", Entries: 3}, {Genre: "war", Entries: 2}}, nil, 3); !slices.Equal(got, []string{"music", "war", "biography"}) {
		t.Errorf("by count: %q", got)
	}
	// One this version doesn't know takes no place, picked or not.
	if got := genresByUse(ca, []store.GenreCount{{Genre: "a_new_one", Entries: 9}, {Genre: "war", Entries: 2}, {Genre: "music", Entries: 1}}, []string{"a_new_one"}, 1); !slices.Equal(got, []string{"war", "music"}) {
		t.Errorf("unknown genre: %q", got)
	}
	// The counts passed in are left as they were.
	if counts[0].Genre != "drama" {
		t.Errorf("counts reordered: %v", counts)
	}
}

// A picker shows the first few and the picked ones, and opens the rest.
func TestGenreChoice(t *testing.T) {
	t.Parallel()
	en := i18n.For("en")
	g := genreChoice(en, []string{"comedy", "drama", "war", "biography", "fantasy"}, []string{"fantasy", "drama"}, 2, "genre.more")
	var shown, picked []string
	for _, c := range g.Chips {
		if !c.Rest {
			shown = append(shown, c.ID)
		}
		if c.Picked {
			picked = append(picked, c.ID)
		}
	}
	if want := []string{"comedy", "drama", "fantasy"}; !slices.Equal(shown, want) {
		t.Errorf("shown %q, want %q", shown, want)
	}
	if want := []string{"drama", "fantasy"}; !slices.Equal(picked, want) {
		t.Errorf("picked %q, want %q", picked, want)
	}
	if g.Rest != 2 || g.Toggle != "genre.more" || g.Chips[2].Name != "War" {
		t.Errorf("rest %d, toggle %q, names %v", g.Rest, g.Toggle, g.Chips)
	}
	if all := genreChoice(en, []string{"comedy", "drama"}, nil, 0, "genre.label"); all.Rest != 2 {
		t.Errorf("peek 0 left %d to open", all.Rest)
	}
}

// Each genre picked is a filter of its own to remove; an unknown one isn't.
func TestLibraryGenreFilters(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	c.post("/add", form("type", "movie", "title", "Harbour Lights", "genre", "war", "genre", "drama"))
	page := c.get("/library?genre=war&genre=drama&genre=a_new_one")
	contains(t, "both genres", page, "Harbour Lights",
		`<a class="chip removable" href="/library?genre=drama&amp;genre=a_new_one" aria-label="Remove filter: War">`,
		`<a class="chip removable" href="/library?genre=war&amp;genre=a_new_one" aria-label="Remove filter: Drama">`)
	lacks(t, "unknown genre", page, "Remove filter: a_new_one", "[genre.a_new_one]")
}
