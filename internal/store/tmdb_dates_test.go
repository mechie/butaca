package store

import (
	"encoding/json"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
)

// What a TMDB film is dated to as TMDB and Wikidata answer in turn.
func TestUndatedRelease(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newStore(t)
	u := user(t, s, "alex@example.com")
	film := func(date string) CatalogWork {
		return CatalogWork{Type: "movie", Title: "Northbound", Source: "tmdb", ReleaseDate: provider.DateOrYear(date),
			ExternalIDs: map[string]any{"tmdb": 101}, Metadata: json.RawMessage(`{"release_date":"` + date + `"}`)}
	}
	a := must[Added](t)(s.AddFromCatalog(ctx, u, film("1968-01-01"), false))
	sh := shared(s)
	refresh := func(date string) func() error {
		return func() error { return sh.RefreshWork(ctx, a.WorkID, film(date)) }
	}
	series := func(date string) func() error {
		return func() error {
			m := member("101", "", "Northbound", provider.DateOrYear(date))
			m.Type = "movie"
			_, err := sh.ApplySeries(ctx, "tmdb", "901", &provider.Series{Name: "Bounds", Members: []provider.SeriesMember{m}})
			return err
		}
	}
	undated := UndatedWork{ID: a.WorkID, Type: "movie", TMDB: "101", Year: "1968"}
	found := func(date fuzzy.Date) func() error {
		return func() error { return sh.SetUndatedRelease(ctx, undated, date) }
	}
	for _, step := range []struct {
		name    string
		do      func() error
		want    string
		undated bool
	}{
		{"added", func() error { return nil }, "1968", true},
		{"found", found("1968-06-18"), "1968-06-18", false},
		{"refreshed, TMDB the same", refresh("1968-01-01"), "1968-06-18", false},
		{"in its series, TMDB the same", series("1968-01-01"), "1968-06-18", false},
		{"no longer found", found("1968"), "1968-06-18", false},
		{"TMDB learns its day", refresh("1968-05-02"), "1968-05-02", false},
		{"found too late", found("1968-06-18"), "1968-05-02", false},
		{"its series has another day", series("1968-05-03"), "1968-05-03", false},
		{"TMDB changes its year", refresh("1969-01-01"), "1969", true},
		{"found for the old year", found("1968-06-18"), "1969", true},
		{"its series knows the day first", series("1970-03-04"), "1970-03-04", false},
		{"found for TMDB's older year", func() error {
			return sh.SetUndatedRelease(ctx, UndatedWork{ID: a.WorkID, Type: "movie", TMDB: "101", Year: "1969"}, "1969-08-02")
		}, "1970-03-04", false},
	} {
		check(t, step.do())
		var got string
		check(t, s.DB.QueryRowContext(ctx, `SELECT release_date FROM works WHERE id = ?`, a.WorkID).Scan(&got))
		if got != step.want {
			t.Errorf("%s: dated %s, want %s", step.name, got, step.want)
		}
		if ws := must[[]UndatedWork](t)(sh.UndatedTMDBWorks(ctx)); (len(ws) == 1) != step.undated {
			t.Errorf("%s: undated %+v, want %v", step.name, ws, step.undated)
		}
	}
}

// Another source that comes to know less of a date is believed.
func TestOnlyTMDBDaysSettle(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		source, stored, sent string
		want                 bool
	}{
		{"tmdb", "1968-06-18", "1968", true},
		{"tmdb", "1968-01-01", "1968", true},
		{"tmdb", "1968", "1968", false},
		{"tmdb", "1968-06-18", "1969", false},
		{"tmdb", "1968-06-18", "1968-06", false},
		{"tmdb", "1968-06-18", "", false},
		{"igdb", "1968-12-31", "1968", false},
	} {
		if got := daySettled(c.source, c.stored, fuzzy.Date(c.sent)); got != c.want {
			t.Errorf("daySettled(%q, %q, %q) = %v", c.source, c.stored, c.sent, got)
		}
	}
}
