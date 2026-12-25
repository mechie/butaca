package store

import (
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
)

func TestNewInSeries(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "a@example.com")
	other := user(t, s, "b@example.com")
	today := fuzzy.DayOf(time.Now())
	a := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "book", Title: "The Long Orbit", Source: "hardcover",
		ExternalIDs: map[string]any{"hardcover": 501, "hardcover_series": 77}}, false))
	must[int64](t)(s.AddPass(ctx, u, a.EntryID, PassInput{Status: "done", Finished: "2024-03"}))

	series := &provider.Series{Name: "Orbit Cycle", Members: []provider.SeriesMember{
		member("510", "0.5", "A Short Way Round", "2018-06-01"), // before the last one read
		member("501", "1", "The Long Orbit", "2019-09-10"),
		member("511", "1.5", "Between Stations", "2025-01-10"), // out since
		member("502", "2", "Wide Orbit", "2023-03-02"),         // out before it was read
		member("503", "3", "Last Orbit", ""),                   // announced
		member("504", "4", "Untitled Orbit #4", ""),            // announced, later
	}}
	res := must[SeriesApplied](t)(shared(s).ApplySeries(ctx, "hardcover", "77", series))
	works := map[string]int64{}
	for _, l := range seriesLinks(t, s, res.CollectionID) {
		works[l.Number] = l.Work
	}
	news := func(user int64) []SeriesNews {
		return must[[]SeriesNews](t)(s.NewInSeries(ctx, user, today))
	}
	ns := news(u)
	if len(ns) != 1 || ns[0].Name != "Orbit Cycle" || len(ns[0].Out) != 1 || ns[0].Out[0].WorkID != works["1.5"] ||
		ns[0].Out[0].Number != "1.5" || ns[0].Coming == nil || ns[0].Coming.WorkID != works["3"] {
		t.Fatalf("news %+v", ns)
	}
	// Its covers show to whoever can see the series, not to others.
	must[string](t)(shared(s).SetCover(ctx, works["1.5"], "between.jpg"))
	if !must[bool](t)(s.CoverVisible(ctx, u, "between.jpg")) || must[bool](t)(s.CoverVisible(ctx, other, "between.jpg")) {
		t.Error("cover visibility of a series entry")
	}
	if ns := news(u); ns[0].Out[0].Cover != "between.jpg" {
		t.Errorf("news cover %q", ns[0].Out[0].Cover)
	}
	if _, items := must2c(t)(s.Collection(ctx, u, res.CollectionID)); items[2].CoverPath != "between.jpg" {
		t.Errorf("collection item cover %+v", items[2])
	}
	if w := must[Waiting](t)(s.Waiting(ctx, u, today, time.UTC)); w.Inbox != 1 {
		t.Errorf("waiting %+v", w)
	}
	if ns := news(other); len(ns) != 0 {
		t.Errorf("another user's news %+v", ns)
	}
	if err := s.SkipSeriesNews(ctx, other, res.CollectionID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user skips: %v", err)
	}
	if _, err := s.TrackSeriesEntry(ctx, other, works["1.5"], true); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user tracks: %v", err)
	}

	// Skipped: nothing until something newer comes.
	check(t, s.SkipSeriesNews(ctx, u, res.CollectionID))
	if ns := news(u); len(ns) != 0 {
		t.Errorf("after skipping %+v", ns)
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE series_follows SET news_seen_at = '2026-01-01T00:00:00Z'`)
	check(t, err)
	_, err = s.DB.ExecContext(ctx, `UPDATE works SET created_at = '2025-06-01T00:00:00Z' WHERE id IN (?, ?)`, works["3"], works["4"])
	check(t, err)
	series.Members = append(series.Members, member("505", "3.5", "A Late Story", ""))
	res = must[SeriesApplied](t)(shared(s).ApplySeries(ctx, "hardcover", "77", series))
	if ns := news(u); len(ns) != 1 || len(ns[0].Out) != 0 || ns[0].Coming == nil || ns[0].Coming.Title != "A Late Story" {
		t.Errorf("a new announcement after skipping %+v", ns)
	}

	// Stopped following, then following again.
	check(t, s.FollowSeries(ctx, u, res.CollectionID, false))
	if ns := news(u); len(ns) != 0 {
		t.Errorf("not following %+v", ns)
	}
	check(t, s.FollowSeries(ctx, u, res.CollectionID, true))
	if ns := news(u); len(ns) != 1 {
		t.Errorf("following again %+v", ns)
	}

	// Backlogged: the next ones count from it.
	late := news(u)[0].Coming.WorkID
	e := must[int64](t)(s.TrackSeriesEntry(ctx, u, late, true))
	if again := must[int64](t)(s.TrackSeriesEntry(ctx, u, late, false)); again != e {
		t.Errorf("tracked twice: %d, %d", e, again)
	}
	if got := must[Entry](t)(s.Entry(ctx, u, e)); !got.InBacklog {
		t.Errorf("not on the backlog: %+v", got)
	}
	if ns := news(u); len(ns) != 0 {
		t.Errorf("after backlogging the last one %+v", ns)
	}
	if _, err := s.TrackSeriesEntry(ctx, u, a.WorkID+1000, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("a work in no series: %v", err)
	}
}

// A shared collection's works the user hasn't added are theirs to add
// from it; another user's own collection, or one they can't see, isn't.
func TestCollectionAbsent(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "a@example.com")
	other := user(t, s, "b@example.com")
	a := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "book", Title: "The Long Orbit", Source: "hardcover",
		ExternalIDs: map[string]any{"hardcover": 501, "hardcover_series": 77}}, false))
	res := must[SeriesApplied](t)(shared(s).ApplySeries(ctx, "hardcover", "77", &provider.Series{Name: "Orbit Cycle", Members: []provider.SeriesMember{
		member("501", "1", "The Long Orbit", "2019-09-10"), member("511", "1.5", "Between Stations", "2025-01-10")}}))
	absent := must[[]AbsentWork](t)(s.CollectionAbsent(ctx, u, res.CollectionID))
	if len(absent) != 1 || absent[0].Work.Title != "Between Stations" || absent[0].Work.ExternalIDs["hardcover"] == nil {
		t.Fatalf("absent %+v", absent)
	}
	if got := must[[]AbsentWork](t)(s.CollectionAbsent(ctx, other, res.CollectionID)); len(got) != 0 {
		t.Errorf("another user sees %+v", got)
	}
	if _, err := s.TrackCollectionWork(ctx, other, res.CollectionID, absent[0].Work.ID, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user adds: %v", err)
	}
	own := must[int64](t)(s.CollectionByName(ctx, u, "Orbit books", "series"))
	check(t, s.CollectEntry(ctx, u, a.EntryID, "Orbit books", "series"))
	if _, err := s.TrackCollectionWork(ctx, u, own, absent[0].Work.ID, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("added through a collection without it: %v", err)
	}
	e := must[int64](t)(s.TrackCollectionWork(ctx, u, res.CollectionID, absent[0].Work.ID, true))
	if again := must[int64](t)(s.TrackCollectionWork(ctx, u, res.CollectionID, absent[0].Work.ID, false)); again != e {
		t.Errorf("added twice: %d, %d", e, again)
	}
	if got := must[[]AbsentWork](t)(s.CollectionAbsent(ctx, u, res.CollectionID)); len(got) != 0 {
		t.Errorf("still absent %+v", got)
	}
}

// An entry dated only to a year or a month is still to come until that's
// over: its day isn't known.
func TestNewInSeriesPartialDates(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "a@example.com")
	a := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "book", Title: "The Long Orbit", Source: "hardcover",
		ExternalIDs: map[string]any{"hardcover": 501, "hardcover_series": 77}}, false))
	must[int64](t)(s.AddPass(ctx, u, a.EntryID, PassInput{Status: "done", Finished: "2024-03"}))
	for _, c := range []struct {
		release, today fuzzy.Date
		out            bool
	}{
		{"2032", "2031-12-31", false}, {"2032", "2032-01-01", false}, {"2032", "2032-12-31", false}, {"2032", "2033-01-01", true},
		{"2032-05", "2032-05-31", false}, {"2032-05", "2032-06-01", true},
		{"2032-05-10", "2032-05-09", false}, {"2032-05-10", "2032-05-10", true},
	} {
		must[SeriesApplied](t)(shared(s).ApplySeries(ctx, "hardcover", "77", &provider.Series{Name: "Orbit Cycle", Members: []provider.SeriesMember{
			member("501", "1", "The Long Orbit", "2019-09-10"), member("502", "2", "Wide Orbit", c.release)}}))
		ns := must[[]SeriesNews](t)(s.NewInSeries(ctx, u, c.today))
		if len(ns) != 1 || len(ns[0].Out) == 1 != c.out || (ns[0].Coming == nil) != c.out {
			t.Errorf("%s on %s: %+v, want out %v", c.release, c.today, ns, c.out)
		}
	}
}

func TestNewInSeriesSkipDates(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "a@example.com")
	today := fuzzy.DayOf(time.Now())
	a := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "book", Title: "The Long Orbit", Source: "hardcover",
		ExternalIDs: map[string]any{"hardcover": 501, "hardcover_series": 77}}, false))
	must[int64](t)(s.AddPass(ctx, u, a.EntryID, PassInput{Status: "done", Finished: "2024-03"}))
	res := must[SeriesApplied](t)(shared(s).ApplySeries(ctx, "hardcover", "77", &provider.Series{Name: "Orbit Cycle", Members: []provider.SeriesMember{
		member("501", "1", "The Long Orbit", "2019-09-10"),
		member("511", "1.5", "Between Stations", "2025-01-10"),
		member("502", "2", "Wide Orbit", "2023-03-02"), // out before it was read
		member("503", "3", "Last Orbit", ""),
	}}))
	check(t, s.SkipSeriesNews(ctx, u, res.CollectionID))
	out := func(seen string) []string {
		t.Helper()
		_, err := s.DB.ExecContext(ctx, `UPDATE series_follows SET news_seen_at = ?`, seen)
		check(t, err)
		var titles []string
		for _, n := range must[[]SeriesNews](t)(s.NewInSeries(ctx, u, today)) {
			for _, e := range n.Out {
				titles = append(titles, e.Title)
			}
		}
		return titles
	}
	// Skipped before it was finished: finishing is what counts.
	if got := out("2020-01-01T00:00:00Z"); !slices.Equal(got, []string{"Between Stations"}) {
		t.Errorf("skipped before finishing: %q", got)
	}
	// Skipped after the latest came out, stamped as a bare date.
	if got := out("2025-06-01"); len(got) != 0 {
		t.Errorf("skipped on a date after: %q", got)
	}
}

func TestWaitingCountsSeriesWithEntriesOut(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "a@example.com")
	today := fuzzy.DayOf(time.Now())
	for i, c := range []struct{ id, next, release string }{{"77", "Between Stations", "2025-01-10"}, {"78", "Untitled", ""}} {
		a := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "book", Title: "First " + c.id, Source: "hardcover",
			ExternalIDs: map[string]any{"hardcover": 500 + i, "hardcover_series": c.id}}, false))
		must[int64](t)(s.AddPass(ctx, u, a.EntryID, PassInput{Status: "done", Finished: "2024-03"}))
		must[SeriesApplied](t)(shared(s).ApplySeries(ctx, "hardcover", c.id, &provider.Series{Name: "Series " + c.id, Members: []provider.SeriesMember{
			member(strconv.Itoa(500+i), "1", "First "+c.id, "2019-09-10"),
			member(strconv.Itoa(600+i), "2", c.next, fuzzy.Date(c.release)),
		}}))
	}
	if ns := must[[]SeriesNews](t)(s.NewInSeries(ctx, u, today)); len(ns) != 2 {
		t.Fatalf("news %+v", ns)
	}
	if w := must[Waiting](t)(s.Waiting(ctx, u, today, time.UTC)); w.Inbox != 1 {
		t.Errorf("inbox count %d, want 1 (an announced entry doesn't count)", w.Inbox)
	}
}

func TestSortNews(t *testing.T) {
	t.Parallel()
	news := func(dates ...fuzzy.Date) []SeriesNews {
		var out []SeriesNews
		for i, d := range dates {
			out = append(out, SeriesNews{CollectionID: int64(i + 1), Coming: &SeriesEntry{Release: d}})
		}
		return out
	}
	ids := func(ns []SeriesNews) []int64 {
		var out []int64
		for _, n := range ns {
			out = append(out, n.CollectionID)
		}
		return out
	}
	date := func(n SeriesNews) fuzzy.Date { return n.Coming.Release }

	ns := news("2020", "2022-05", "2021")
	sortNews(ns, date, true)
	if got := ids(ns); !slices.Equal(got, []int64{2, 3, 1}) {
		t.Errorf("latest first: %v", got)
	}
	ns = news("", "2030", "2028-02", "", "2028")
	sortNews(ns, date, false)
	if got := ids(ns); !slices.Equal(got, []int64{5, 3, 2, 1, 4}) {
		t.Errorf("soonest first, undated last: %v", got)
	}
}
