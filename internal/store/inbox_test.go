package store

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

func TestNewSeasons(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "sam@example.com")
	const today = fuzzy.Date("2026-11-28")

	seasons := func(dates ...fuzzy.Date) []CatalogSeason {
		var out []CatalogSeason
		for i, d := range dates {
			out = append(out, CatalogSeason{Number: i + 1, Title: "Season " + strconv.Itoa(i+1), ReleaseDate: d, ExternalIDs: map[string]any{"tmdb": i + 1}})
		}
		return out
	}
	show := func(id int, title string, dates ...fuzzy.Date) CatalogWork {
		return CatalogWork{Type: "show", Title: title, Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id}, Seasons: seasons(dates...)}
	}
	add := func(w CatalogWork) (entry, work int64, ss []Work) {
		a := must[Added](t)(s.AddFromCatalog(ctx, u, w, false))
		return a.EntryID, a.WorkID, must[Entry](t)(s.Entry(ctx, u, a.EntryID)).Seasons
	}
	watch := func(entry, season int64, status string, finished fuzzy.Date) {
		must[int64](t)(s.AddPass(ctx, u, entry, PassInput{SeasonID: season, Status: status, Finished: finished}))
	}

	// Finished both seasons in 2019; a third aired since, a fourth is announced.
	harbour := show(1, "Harbour Lights", "2017-03", "2019-02")
	he, hw, hs := add(harbour)
	watch(he, hs[0].ID, "done", "2018")
	watch(he, hs[1].ID, "done", "2019-06")
	harbour.Seasons = seasons("2017-03", "2019-02", "2021-02-14", "2099-01")
	check(t, shared(s).RefreshWork(ctx, hw, harbour))
	// Stopped after season 1 when season 2 was already out: their choice.
	oe, _, os := add(show(2, "Old Pier", "2014", "2015"))
	watch(oe, os[0].ID, "done", "2016")
	// On the backlog, or with a pass on a later season: not news.
	be, _, bs := add(show(3, "Backlogged", "2018", "2022"))
	watch(be, bs[0].ID, "done", "2019")
	check(t, s.SetBacklog(ctx, u, be, true))
	ie, _, is := add(show(4, "In Progress", "2018", "2022"))
	watch(ie, is[0].ID, "done", "2019")
	watch(ie, is[1].ID, "in_progress", "")
	// Dropped: not news either.
	de, _, ds := add(show(5, "Dropped", "2018", "2022"))
	watch(de, ds[0].ID, "dropped", "2019")
	// Only announced, no date yet.
	ae, _, as := add(show(6, "Announced", "2018", ""))
	watch(ae, as[0].ID, "done", "2019")
	// A custom show's season added by hand isn't news.
	ce := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Home Video", Seasons: 2}))
	watch(ce, must[Entry](t)(s.Entry(ctx, u, ce)).Seasons[0].ID, "done", "2019")

	got := must[[]NewSeasons](t)(s.NewSeasons(ctx, u, today))
	var titles []string
	for _, n := range got {
		titles = append(titles, n.Title)
	}
	if !slices.Equal(titles, []string{"Harbour Lights", "Announced"}) {
		t.Fatalf("shows %v", titles)
	}
	h := got[0]
	if len(h.Out) != 1 || h.Out[0].Number != 3 || h.Out[0].Release != "2021-02-14" || len(h.Coming) != 1 || h.Coming[0].Number != 4 {
		t.Errorf("Harbour Lights: out %+v, coming %+v", h.Out, h.Coming)
	}
	if a := got[1]; len(a.Out) != 0 || len(a.Coming) != 1 || a.Coming[0].Number != 2 {
		t.Errorf("Announced: out %+v, coming %+v", a.Out, a.Coming)
	}
	if w := must[Waiting](t)(s.Waiting(ctx, u, today, time.UTC)); w.Inbox != 1 {
		t.Errorf("inbox count %d, want 1 (announced seasons don't count)", w.Inbox)
	}
	if n := must[[]NewSeasons](t)(s.NewSeasons(ctx, other, today)); len(n) != 0 {
		t.Errorf("another user's news: %v", n)
	}
	if err := s.SkipNews(ctx, other, he); err == nil {
		t.Error("another user skipped alex's news")
	}

	// Skipping hides what's out and what's announced; a season announced
	// later, or one out after the skip, is news again.
	check(t, s.SkipNews(ctx, u, he))
	if n := must[[]NewSeasons](t)(s.NewSeasons(ctx, u, today)); len(n) != 1 || n[0].EntryID == he {
		t.Errorf("after skipping: %v", n)
	}
	if n := must[[]NewSeasons](t)(s.NewSeasons(ctx, u, "2099-02")); len(n) != 2 || n[0].EntryID != he || n[0].Out[0].Number != 4 {
		t.Errorf("once season 4 is out: %+v", n)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE library_entries SET news_seen_at = '2020-01-01T00:00:00Z' WHERE id = ?`, he); err != nil {
		t.Fatal(err)
	}
	if n := must[[]NewSeasons](t)(s.NewSeasons(ctx, u, today)); len(n) != 2 || len(n[0].Out) != 1 || len(n[0].Coming) != 1 {
		t.Errorf("skipped before season 3 aired: %+v", n)
	}

	// Starting the new season takes the show out.
	hs = must[Entry](t)(s.Entry(ctx, u, he)).Seasons
	watch(he, hs[2].ID, "in_progress", "")
	if n := must[[]NewSeasons](t)(s.NewSeasons(ctx, u, today)); len(n) != 1 || n[0].EntryID == he {
		t.Errorf("after starting season 3: %v", n)
	}
}

func TestNewSeasonsOrder(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	const today = fuzzy.Date("2026-11-28")

	// Entries are added in the order the query returns them, so the
	// expected order below can't come from it.
	var ids []int64
	for i, c := range []struct {
		title, second string
	}{
		{"Coming Late", "2098-01"},
		{"Out Early", "2020-05-01"},
		{"Coming Soon", "2097-01"},
		{"Out Late", "2022-05-01"},
		{"Out Mid", "2021-05-01"},
	} {
		w := CatalogWork{Type: "show", Title: c.title, Source: "tmdb", ExternalIDs: map[string]any{"tmdb": i + 1}, Seasons: []CatalogSeason{
			{Number: 1, Title: "One", ReleaseDate: "2015", ExternalIDs: map[string]any{"tmdb": 10 + i}},
		}}
		a := must[Added](t)(s.AddFromCatalog(ctx, u, w, false))
		must[int64](t)(s.AddPass(ctx, u, a.EntryID, PassInput{SeasonID: must[Entry](t)(s.Entry(ctx, u, a.EntryID)).Seasons[0].ID, Status: "done", Finished: "2016"}))
		w.Seasons = append(w.Seasons, CatalogSeason{Number: 2, Title: "Two", ReleaseDate: fuzzy.Date(c.second), ExternalIDs: map[string]any{"tmdb": 20 + i}})
		check(t, shared(s).RefreshWork(ctx, a.WorkID, w))
		ids = append(ids, a.EntryID)
	}

	var got []string
	for _, n := range must[[]NewSeasons](t)(s.NewSeasons(ctx, u, today)) {
		got = append(got, n.Title)
	}
	if want := []string{"Out Late", "Out Mid", "Out Early", "Coming Soon", "Coming Late"}; !slices.Equal(got, want) {
		t.Errorf("order %q, want %q", got, want)
	}
	if w := must[Waiting](t)(s.Waiting(ctx, u, today, time.UTC)); w.Inbox != 3 {
		t.Errorf("inbox count %d, want the 3 shows with a season out", w.Inbox)
	}

	// A skip stamped as a bare date counts like a full timestamp.
	check(t, exec(s, `UPDATE library_entries SET news_seen_at = '2023-01-01' WHERE id = `+strconv.FormatInt(ids[3], 10)))
	got = nil
	for _, n := range must[[]NewSeasons](t)(s.NewSeasons(ctx, u, today)) {
		got = append(got, n.Title)
	}
	if want := []string{"Out Mid", "Out Early", "Coming Soon", "Coming Late"}; !slices.Equal(got, want) {
		t.Errorf("after skipping Out Late on a date: %q, want %q", got, want)
	}
}

func TestNewSeasonsSkippedBeforeFinishing(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	w := CatalogWork{Type: "show", Title: "Old Pier", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 2}, Seasons: []CatalogSeason{
		{Number: 1, Title: "One", ReleaseDate: "2014", ExternalIDs: map[string]any{"tmdb": 21}},
		{Number: 2, Title: "Two", ReleaseDate: "2015", ExternalIDs: map[string]any{"tmdb": 22}},
	}}
	a := must[Added](t)(s.AddFromCatalog(ctx, u, w, false))
	must[int64](t)(s.AddPass(ctx, u, a.EntryID, PassInput{SeasonID: a.Seasons[0], Status: "done", Finished: "2016"}))
	check(t, s.SkipNews(ctx, u, a.EntryID))
	for _, seen := range []string{"2010-01-01T00:00:00Z", "2010-01-01"} {
		check(t, exec(s, `UPDATE library_entries SET news_seen_at = '`+seen+`'`))
		if n := must[[]NewSeasons](t)(s.NewSeasons(ctx, u, "2026-11-28")); len(n) != 0 {
			t.Errorf("skipped at %s, before finishing: season 2 had come out before that: %+v", seen, n)
		}
	}
}
