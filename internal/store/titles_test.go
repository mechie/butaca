package store

import (
	"database/sql"
	"slices"
	"testing"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/provider"
)

func workTitles(t *testing.T, s *Store, workID int64) sql.NullString {
	t.Helper()
	var v sql.NullString
	check(t, s.DB.QueryRowContext(t.Context(), `SELECT titles FROM works WHERE id = ?`, workID).Scan(&v))
	return v
}

func TestCatalogFrom(t *testing.T) {
	t.Parallel()
	w := &provider.Work{
		Candidate:   provider.Candidate{Title: "Paper Moons", OriginalTitle: "Lunas de Papel", ReleaseDate: "2022-04-01"},
		ExternalIDs: map[string]any{"tmdb": 201}, Raw: []byte(`{"id":201}`),
		Seasons: []provider.Season{{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 3001}}},
		Titles:  map[string]string{"ca": "Llunes de Paper"},
	}
	cw := CatalogFrom("show", "tmdb", w)
	if cw.Type != "show" || cw.Source != "tmdb" || cw.Title != "Paper Moons" || cw.OriginalTitle != "Lunas de Papel" ||
		cw.ReleaseDate != "2022-04-01" || string(cw.Metadata) != `{"id":201}` || cw.Titles["ca"] != "Llunes de Paper" ||
		len(cw.Seasons) != 1 || cw.Seasons[0].Title != "Season 1" || cw.Seasons[0].ExternalIDs["tmdb"] != 3001 {
		t.Errorf("catalog work %+v", cw)
	}
}

// TestLocalizedTitles: a work's Catalan title is what a Catalan viewer
// sees, sorts and finds by; an English one sees the canonical title, and
// finds the work by either.
func TestLocalizedTitles(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	alex := user(t, s, "alex@example.com")
	en := t.Context()
	ca := i18n.WithLang(en, "ca")

	nb := must[Added](t)(s.AddFromCatalog(en, alex, CatalogWork{
		Type: "movie", Title: "Northbound", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 101},
		Metadata: []byte(`{"id":101}`), Titles: map[string]string{"ca": "Rumb al Nord"},
	}, false))
	// The same title in Catalan isn't kept.
	pm := must[Added](t)(s.AddFromCatalog(en, alex, CatalogWork{
		Type: "show", Title: "Paper Moons", OriginalTitle: "Lunas de Papel", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
		Metadata: []byte(`{"id":201}`), Titles: map[string]string{"ca": "Paper Moons"},
	}, false))
	// A custom work has none.
	must[int64](t)(s.AddEntry(en, alex, NewEntry{Type: "movie", Title: "Salt and Static"}))
	if v := workTitles(t, s, nb.WorkID); v.String != `{"ca":"Rumb al Nord"}` {
		t.Errorf("Northbound titles %v", v)
	}
	if v := workTitles(t, s, pm.WorkID); v.String != `{}` {
		t.Errorf("Paper Moons titles %v", v)
	}

	byTitle := Filter{Sort: "title"}
	if got := rowTitles(must[[]Row](t)(s.Library(en, alex, byTitle))); !slices.Equal(got, []string{"Northbound", "Paper Moons", "Salt and Static"}) {
		t.Errorf("English library %v", got)
	}
	if got := rowTitles(must[[]Row](t)(s.Library(ca, alex, byTitle))); !slices.Equal(got, []string{"Paper Moons", "Rumb al Nord", "Salt and Static"}) {
		t.Errorf("Catalan library %v", got)
	}
	// Search matches any title, whatever the language.
	for _, ctx := range []struct {
		name string
		lang string
	}{{"en", "en"}, {"ca", "ca"}} {
		c := i18n.WithLang(en, ctx.lang)
		for q, want := range map[string]int{"rumb": 1, "northbound": 1, "lunas": 1, "a": 3} {
			if rows := must[[]Row](t)(s.Library(c, alex, Filter{Query: q})); len(rows) != want {
				t.Errorf("%s: %q found %v", ctx.name, q, rowTitles(rows))
			}
		}
	}
	if r := must[Row](t)(s.Row(ca, alex, nb.EntryID)); r.Title != "Rumb al Nord" {
		t.Errorf("Catalan row %q", r.Title)
	}
	if r := must[Row](t)(s.Row(en, alex, nb.EntryID)); r.Title != "Northbound" {
		t.Errorf("English row %q", r.Title)
	}

	// The item page: the Catalan heading, the canonical title under it;
	// no duplicates.
	e := must[Entry](t)(s.Entry(ca, alex, nb.EntryID))
	if e.Work.Title != "Northbound" || e.Work.Shown() != "Rumb al Nord" || !slices.Equal(e.Work.OtherTitles(), []string{"Northbound"}) {
		t.Errorf("Catalan entry %q / %q / %v", e.Work.Title, e.Work.Shown(), e.Work.OtherTitles())
	}
	e = must[Entry](t)(s.Entry(en, alex, nb.EntryID))
	if e.Work.Shown() != "Northbound" || len(e.Work.OtherTitles()) != 0 {
		t.Errorf("English entry %q / %v", e.Work.Shown(), e.Work.OtherTitles())
	}
	e = must[Entry](t)(s.Entry(ca, alex, pm.EntryID))
	if e.Work.Shown() != "Paper Moons" || !slices.Equal(e.Work.OtherTitles(), []string{"Lunas de Papel"}) {
		t.Errorf("show entry %q / %v", e.Work.Shown(), e.Work.OtherTitles())
	}
	w := Work{Title: "Northbound", OriginalTitle: "Rumb al Nord", LocalTitle: "Rumb al Nord"}
	if !slices.Equal(w.OtherTitles(), []string{"Northbound"}) {
		t.Errorf("original equal to the local title: %v", w.OtherTitles())
	}

	// Another user adding the same work fills titles it never had.
	check2 := func(id int64, want string) {
		t.Helper()
		if v := workTitles(t, s, id); v.String != want {
			t.Errorf("work %d titles %v, want %s", id, v, want)
		}
	}
	_, err := s.DB.ExecContext(en, `UPDATE works SET titles = NULL WHERE id = ?`, pm.WorkID)
	check(t, err)
	robin := user(t, s, "robin@example.com")
	must[Added](t)(s.AddFromCatalog(en, robin, CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201}, // fetch failed: no titles
	}, false))
	if v := workTitles(t, s, pm.WorkID); v.Valid {
		t.Errorf("titles without a fetch: %v", v)
	}
	must[Added](t)(s.AddFromCatalog(en, user(t, s, "sam@example.com"), CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
		Titles: map[string]string{"ca": "Llunes de Paper"},
	}, false))
	check2(pm.WorkID, `{"ca":"Llunes de Paper"}`)
	// ...but doesn't overwrite them: that's the refresh's job.
	must[Added](t)(s.AddFromCatalog(en, user(t, s, "kim@example.com"), CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
		Titles: map[string]string{"ca": "Altres Llunes"},
	}, false))
	check2(pm.WorkID, `{"ca":"Llunes de Paper"}`)

	// A refresh sets them when it has them, and leaves them otherwise.
	check(t, shared(s).RefreshWork(en, pm.WorkID, CatalogWork{Title: "Paper Moons", ExternalIDs: map[string]any{"tmdb": 201},
		Titles: map[string]string{"ca": "Les Llunes de Paper"}}))
	check2(pm.WorkID, `{"ca":"Les Llunes de Paper"}`)
	check(t, shared(s).RefreshWork(en, pm.WorkID, CatalogWork{Title: "Paper Moons", ExternalIDs: map[string]any{"tmdb": 201}}))
	check2(pm.WorkID, `{"ca":"Les Llunes de Paper"}`)

	// Not logged: change_log rows are kept forever, TMDB data isn't.
	var logged int
	check(t, s.DB.QueryRowContext(en, `SELECT count(*) FROM change_log WHERE table_name = 'works'
		AND (coalesce(before, '') LIKE '%titles%' OR coalesce(after, '') LIKE '%titles%' OR coalesce(after, '') LIKE '%Llunes%')`).Scan(&logged))
	if logged != 0 {
		t.Errorf("%d change_log rows carry titles", logged)
	}

	// Collections and the Trash show it too.
	col := must[int64](t)(s.CollectionByName(en, alex, "Trains", "custom"))
	check(t, s.AddToCollection(en, alex, col, nb.EntryID, 1))
	if _, items := must2c(t)(s.Collection(ca, alex, col)); len(items) != 1 || items[0].Title != "Rumb al Nord" {
		t.Errorf("Catalan collection %+v", items)
	}
	check(t, s.TrashEntry(en, alex, nb.EntryID))
	if tr := must[[]TrashItem](t)(s.Trash(ca, alex)); len(tr) != 1 || tr[0].Label != "Rumb al Nord" {
		t.Errorf("Catalan trash %+v", tr)
	}
	if tr := must[[]TrashItem](t)(s.Trash(en, alex)); len(tr) != 1 || tr[0].Label != "Northbound" {
		t.Errorf("English trash %+v", tr)
	}
	check(t, s.Restore(ca, alex, "entry", nb.EntryID))

	// Dropped with the snapshot.
	check(t, shared(s).DropProviderData(en, nb.WorkID))
	if v := workTitles(t, s, nb.WorkID); v.Valid {
		t.Errorf("titles after the drop: %v", v)
	}
	if r := must[Row](t)(s.Row(ca, alex, nb.EntryID)); r.Title != "Northbound" {
		t.Errorf("Catalan row after the drop %q", r.Title)
	}
}

func TestAcceptMatchTitles(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	ms := importedMatches(t, s, alex)

	// In place.
	nb := ms["Northbound"]
	must[AcceptResult](t)(s.AcceptMatch(ctx, alex, nb.ID, CatalogWork{
		Type: "movie", Title: "Northbound", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 101},
		Metadata: []byte(`{"id":101}`), Titles: map[string]string{"ca": "Rumb al Nord"},
	}, "auto", 1))
	if v := workTitles(t, s, nb.WorkID); v.String != `{"ca":"Rumb al Nord"}` {
		t.Errorf("converted work's titles %v", v)
	}
	if e := must[Entry](t)(s.Entry(i18n.WithLang(ctx, "ca"), alex, nb.EntryID)); e.Work.Shown() != "Rumb al Nord" {
		t.Errorf("Catalan title %q", e.Work.Shown())
	}

	// Merged into a work another user added before titles were fetched.
	robin := user(t, s, "robin@example.com")
	existing := must[Added](t)(s.AddFromCatalog(ctx, robin, CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
	}, false))
	pm := ms["Paper Moons"]
	res := must[AcceptResult](t)(s.AcceptMatch(ctx, alex, pm.ID, CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
		Titles: map[string]string{"ca": "Llunes de Paper"},
	}, "user", 1))
	if !res.Merged || res.WorkID != existing.WorkID {
		t.Fatalf("not merged: %+v", res)
	}
	if v := workTitles(t, s, existing.WorkID); v.String != `{"ca":"Llunes de Paper"}` {
		t.Errorf("merged work's titles %v", v)
	}
}

// TestShownTitleSQL: the localized expression only for a supported,
// non-default language.
func TestShownTitleSQL(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for lang, want := range map[string]string{
		"":                           "w.title",
		"en":                         "w.title",
		"xx":                         "w.title",
		"ca":                         "coalesce(w.titles ->> '$.ca', w.title)",
		"ca'); DROP TABLE works; --": "w.title",
	} {
		if got := shownTitle(i18n.WithLang(ctx, lang), "w"); got != want {
			t.Errorf("%q: %s, want %s", lang, got, want)
		}
	}
}
