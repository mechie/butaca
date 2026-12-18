package store

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
)

func member(id, number, title string, rel fuzzy.Date) provider.SeriesMember {
	return provider.SeriesMember{Number: number, Candidate: provider.Candidate{Source: "hardcover", ID: id, Type: "book", Title: title, ReleaseDate: rel}}
}

type seriesLink struct {
	Work     int64
	Position int
	Number   string
	Release  string
}

func seriesLinks(t *testing.T, s *Store, collectionID int64) []seriesLink {
	t.Helper()
	return must[[]seriesLink](t)(queryList(t.Context(), s.DB, func(r scanner) (seriesLink, error) {
		var l seriesLink
		return l, r.Scan(&l.Work, &l.Position, &l.Number, &l.Release)
	}, `SELECT cw.work_id, cw.position, coalesce(cw.number, ''), coalesce(w.release_date, '') FROM collection_works cw
		JOIN works w ON w.id = cw.work_id WHERE cw.collection_id = ? ORDER BY cw.position`, collectionID))
}

func TestApplySeries(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "a@example.com")
	other := user(t, s, "b@example.com")
	a := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "book", Title: "The Long Orbit", ReleaseDate: "2019-09-10",
		Source: "hardcover", ExternalIDs: map[string]any{"hardcover": 501, "hardcover_series": 77}, Metadata: json.RawMessage(`{}`)}, false))

	now := time.Now()
	today := fuzzy.DayOf(now)
	due := func(open, all time.Time) []string {
		return must[[]string](t)(shared(s).SeriesToSync(ctx, "hardcover", open, all, today))
	}
	if got := due(now.Add(-time.Hour), now.Add(-time.Hour)); !slices.Equal(got, []string{"77"}) {
		t.Errorf("before the first read: %v", got)
	}
	if got := must[string](t)(shared(s).UnsyncedSeries(ctx, a.WorkID, "hardcover")); got != "77" {
		t.Errorf("unsynced: %q", got)
	}

	sr := &provider.Series{Name: "Orbit Cycle", Slug: "orbit-cycle", Members: []provider.SeriesMember{
		member("510", "0.5", "A Short Way Round", "2018-06-01"),
		member("501", "1", "The Long Orbit", "2019-09-10"),
		member("502", "2", "Wide Orbit", "2021-03-02"),
		member("503", "3", "Last Orbit", ""),
	}}
	res := must[SeriesApplied](t)(shared(s).ApplySeries(ctx, "hardcover", "77", sr))
	links := seriesLinks(t, s, res.CollectionID)
	if len(links) != 4 || links[1].Work != a.WorkID || links[0].Number != "0.5" || links[3].Position != 4 {
		t.Fatalf("links %+v", links)
	}
	if want := []int64{links[0].Work, links[2].Work, links[3].Work}; !slices.Equal(res.Unfetched, want) {
		t.Errorf("unfetched %v, want %v", res.Unfetched, want)
	}
	c, items := must2c(t)(s.Collection(ctx, u, res.CollectionID))
	if !c.Shared || c.Name != "Orbit Cycle" || c.Kind != "series" || len(items) != 4 || items[1].EntryID != a.EntryID ||
		c.Source != "hardcover" || c.SourceID != "77" || c.Slug != "orbit-cycle" || items[0].SeriesNumber != "0.5" {
		t.Errorf("collection %+v %+v", c, items)
	}
	if _, _, err := s.Collection(ctx, other, res.CollectionID); err != ErrNotFound {
		t.Errorf("another user without its works: %v", err)
	}
	if got := must[string](t)(shared(s).UnsyncedSeries(ctx, a.WorkID, "hardcover")); got != "" {
		t.Errorf("unsynced after the read: %q", got)
	}
	// Added from a search before its fetch: the add's snapshot fills it.
	b := must[Added](t)(s.AddFromCatalog(ctx, other, CatalogWork{Type: "book", Title: "Wide Orbit", Source: "hardcover",
		ExternalIDs: map[string]any{"hardcover": 502}, Metadata: json.RawMessage(`{"books":[]}`)}, false))
	var meta string
	check(t, s.DB.QueryRowContext(ctx, `SELECT coalesce(metadata, '') FROM works WHERE id = ?`, b.WorkID).Scan(&meta))
	if b.Created || b.WorkID != links[2].Work || meta != `{"books":[]}` {
		t.Errorf("stub added: %+v, snapshot %q", b, meta)
	}
	// Open (an undated entry): due after openCutoff, not before.
	if got := due(now.Add(time.Hour), now.Add(-time.Hour)); !slices.Equal(got, []string{"77"}) {
		t.Errorf("open, past its cutoff: %v", got)
	}
	if got := due(now.Add(-time.Hour), now.Add(-time.Hour)); len(got) != 0 {
		t.Errorf("just read: %v", got)
	}

	// The novella leaves the series, the last book gets its date.
	sr.Members = []provider.SeriesMember{sr.Members[1], sr.Members[2], member("503", "3", "Last Orbit", "2020-01-05")}
	res2 := must[SeriesApplied](t)(shared(s).ApplySeries(ctx, "hardcover", "77", sr))
	links2 := seriesLinks(t, s, res2.CollectionID)
	if res2.CollectionID != res.CollectionID || len(links2) != 3 || links2[0].Work != a.WorkID || links2[0].Position != 1 ||
		links2[2].Release != "2020-01-05" || links2[2].Work != links[3].Work {
		t.Errorf("second read %+v", links2)
	}
	// Closed now: due only after allCutoff.
	if got := due(now.Add(time.Hour), now.Add(-time.Hour)); len(got) != 0 {
		t.Errorf("closed, before allCutoff: %v", got)
	}
	if got := due(now.Add(time.Hour), now.Add(time.Hour)); !slices.Equal(got, []string{"77"}) {
		t.Errorf("closed, past allCutoff: %v", got)
	}
}

func TestApplySeriesRefusesUnnamedOrUnkeyed(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	ok := &provider.Series{Name: "Orbit Cycle", Members: []provider.SeriesMember{member("501", "1", "The Long Orbit", "2019-09-10")}}
	named := func(name string) *provider.Series { c := *ok; c.Name = name; return &c }
	for name, c := range map[string]struct {
		source, id string
		sr         *provider.Series
	}{
		"no such source": {"anilist", "77", ok},
		"no ID":          {"hardcover", "", ok},
		"no name":        {"hardcover", "77", named("")},
		"a blank name":   {"hardcover", "77", named(" \t")},
	} {
		if _, err := shared(s).ApplySeries(ctx, c.source, c.id, c.sr); err == nil {
			t.Errorf("%s: applied", name)
		}
	}
	if _, err := shared(s).ApplySeries(ctx, "hardcover", "77", ok); err != nil {
		t.Fatal(err)
	}
}

func TestIdValue(t *testing.T) {
	t.Parallel()
	if got := idValue("501"); got != int64(501) {
		t.Errorf("a number: %#v", got)
	}
	if got := idValue("the-long-orbit"); got != "the-long-orbit" {
		t.Errorf("a slug: %#v", got)
	}
}

// A member sent without a title is left out, not the series.
func TestApplySeriesSkipsUntitledMember(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	sr := &provider.Series{Name: "Orbit Cycle", Members: []provider.SeriesMember{
		member("501", "1", "The Long Orbit", "2019-09-10"),
		member("502", "2", "  ", "2021-03-02"),
		member("503", "3", "Last Orbit", ""),
	}}
	res := must[SeriesApplied](t)(shared(s).ApplySeries(t.Context(), "hardcover", "77", sr))
	links := seriesLinks(t, s, res.CollectionID)
	if len(links) != 2 || links[0].Number != "1" || links[1].Number != "3" || links[1].Position != 2 {
		t.Errorf("%+v", links)
	}
}
