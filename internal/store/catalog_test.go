package store

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
)

func TestCatalogWorkIdentified(t *testing.T) {
	t.Parallel()
	ids := map[string]any{"tmdb": 7}
	for _, c := range []struct {
		name string
		w    CatalogWork
		ok   bool
	}{
		{"complete", CatalogWork{Title: "T", Source: "tmdb", ExternalIDs: ids}, true},
		{"no title", CatalogWork{Source: "tmdb", ExternalIDs: ids}, false},
		{"no source", CatalogWork{Title: "T", ExternalIDs: ids}, false},
		{"no ID at its source", CatalogWork{Title: "T", Source: "tmdb", ExternalIDs: map[string]any{"imdb": "tt1"}}, false},
		{"no IDs", CatalogWork{Title: "T", Source: "tmdb"}, false},
	} {
		if err := c.w.identified(); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestAddFromCatalogTwice(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, sam := user(t, s, "alex@example.com"), user(t, s, "sam@example.com")
	// A season's ID equal to the show's: only a season-keyed source reads
	// the picked season from it.
	w := CatalogWork{Type: "show", Title: "Harbour Lights", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 5}, Seasons: []CatalogSeason{
		{Number: 1, Title: "One", ExternalIDs: map[string]any{"tmdb": 5}},
		{Number: 2, Title: "Two", ExternalIDs: map[string]any{"tmdb": 6}},
	}}
	first := must[Added](t)(s.AddFromCatalog(ctx, alex, w, false))
	if !first.Created || first.Existed || first.Season != 0 || len(first.Seasons) != 2 {
		t.Errorf("first %+v", first)
	}
	again := must[Added](t)(s.AddFromCatalog(ctx, alex, w, false))
	if again.Created || !again.Existed || again.EntryID != first.EntryID {
		t.Errorf("same user again %+v", again)
	}
	other := must[Added](t)(s.AddFromCatalog(ctx, sam, w, false))
	if other.Created || other.Existed || other.WorkID != first.WorkID || other.EntryID == first.EntryID {
		t.Errorf("another user %+v", other)
	}
	for i, id := range other.Seasons {
		if id != first.Seasons[i] {
			t.Errorf("season %d is work %d the second time, %d the first", i+1, id, first.Seasons[i])
		}
	}
	var n int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM works WHERE parent_id = ?`, first.WorkID).Scan(&n))
	if n != 2 {
		t.Errorf("%d season works, want 2", n)
	}
}

// A season the source sends without a name is named by its number, on
// adding the show and on a refresh that brings it.
func TestUnnamedSeasons(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	w := CatalogWork{Type: "show", Title: "Harbour Lights", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 5}, Seasons: []CatalogSeason{
		{Number: 1, Title: "", ExternalIDs: map[string]any{"tmdb": 51}},
		{Number: 2, Title: "The Storm", ExternalIDs: map[string]any{"tmdb": 52}},
	}}
	a := must[Added](t)(s.AddFromCatalog(ctx, user(t, s, "alex@example.com"), w, false))
	w.Seasons = append(w.Seasons, CatalogSeason{Number: 3, ExternalIDs: map[string]any{"tmdb": 53}})
	check(t, shared(s).RefreshWork(ctx, a.WorkID, w))
	if titles := seasonTitles(t, s, a.WorkID); !slices.Equal(titles, []string{"Season 1", "The Storm", "Season 3"}) {
		t.Errorf("seasons %q", titles)
	}

	// An imported show accepted onto it: its own seasons take the names.
	sam := user(t, s, "sam@example.com")
	must[int64](t)(s.AddToMatch(ctx, sam, NewEntry{Type: "show", Title: "Harbour Lights", Seasons: 2}, ImportHints{Key: "show:harbour"}))
	q := must[[]QueuedMatch](t)(s.PendingMatches(ctx, sam))
	other := w
	other.ExternalIDs = map[string]any{"tmdb": 6}
	res := must[AcceptResult](t)(s.AcceptMatch(ctx, sam, q[0].ID, other, "user", 1))
	if titles := seasonTitles(t, s, res.WorkID); !slices.Equal(titles, []string{"Season 1", "The Storm", "Season 3"}) {
		t.Errorf("accepted seasons %q", titles)
	}
}

func seasonTitles(t *testing.T, s *Store, showID int64) []string {
	t.Helper()
	rows, err := s.DB.QueryContext(t.Context(), `SELECT title FROM works WHERE parent_id = ? AND deleted_at IS NULL ORDER BY sort_index`, showID)
	check(t, err)
	defer rows.Close()
	var titles []string
	for rows.Next() {
		var title string
		check(t, rows.Scan(&title))
		titles = append(titles, title)
	}
	check(t, rows.Err())
	return titles
}

// A provider's titles are trimmed on their way into the store: one of
// spaces alone is none.
func TestBlankTitles(t *testing.T) {
	t.Parallel()
	ids := map[string]any{"tmdb": 7}
	for name, c := range map[string]struct {
		got, want CatalogWork
	}{
		"work": {
			CatalogFrom("show", "tmdb", &provider.Work{
				Candidate:   provider.Candidate{Title: " Low Tide\t", OriginalTitle: "\u3000"},
				ExternalIDs: ids, Titles: map[string]string{"ca": " ", "es": " Marea baja "},
				Seasons: []provider.Season{{Number: 1, Title: " "}, {Number: 2, Title: " The Storm"}},
			}),
			CatalogWork{Type: "show", Title: "Low Tide", Source: "tmdb", ExternalIDs: ids,
				Titles:  map[string]string{"ca": "", "es": "Marea baja"},
				Seasons: []CatalogSeason{{Number: 1}, {Number: 2, Title: "The Storm"}}},
		},
		"series member": {
			memberWork("hardcover", provider.SeriesMember{Candidate: provider.Candidate{Type: "book", ID: "7", Title: " \t", OriginalTitle: " Umi "}}),
			CatalogWork{Type: "book", OriginalTitle: "Umi", Source: "hardcover", ExternalIDs: map[string]any{"hardcover": int64(7)}},
		},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, c.got, c.want)
		}
	}

	ac, err := AnimeChainFrom(&anilist.Chain{
		Seasons: []anilist.Entry{{ID: 1, English: " ", Romaji: " Umi"}, {ID: 2, English: " "}},
		Films:   []anilist.Entry{{ID: 3, English: " "}, {ID: 4, Romaji: "Umi: The Movie"}},
	})
	if err != nil || ac.Root.Title != "Umi" || ac.Seasons[1].Title != "Season 2" || len(ac.Films) != 1 || ac.Films[0].AniList != 4 {
		t.Errorf("chain %+v, %v", ac, err)
	}
	if _, err := AnimeChainFrom(&anilist.Chain{Seasons: []anilist.Entry{{ID: 1, English: " ", Native: "海"}}}); !errors.Is(err, ErrIncomplete) {
		t.Errorf("a chain whose root has no title: %v", err)
	}
}

func TestSeasonTitleDefault(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in   string
		want string
	}{
		{"Kaigan Arc", "Kaigan Arc"},
		{"", "Season 3"},
		{" ", "Season 3"},
		{" \t\n", "Season 3"},
		{" Final ", " Final "},
	} {
		if got := (CatalogSeason{Number: 3, Title: c.in}).title(); got != c.want {
			t.Errorf("title of %q = %q, want %q", c.in, got, c.want)
		}
	}
}
