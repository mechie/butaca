package store

import (
	"maps"
	"slices"
	"testing"

	"github.com/mechie/butaca/internal/antennapod"
)

func podcast(title, feed, status string, ongoing bool, started, finished string, years ...int) antennapod.Podcast {
	return antennapod.Podcast{
		Feed:   antennapod.Feed{URL: feed, Title: title, Author: "Example Audio", Link: "https://example.com/" + title},
		Status: status, Ongoing: ongoing, Started: started, Finished: finished, Years: years,
	}
}

// podcastYears returns the user's podcasts in a year (question 12), with
// whether each is finished.
func podcastYears(t *testing.T, s *Store, userID int64, year int) map[string]bool {
	t.Helper()
	rows, err := s.DB.QueryContext(t.Context(), `SELECT l.title, l.status = 'done' FROM v_library l
		WHERE l.user_id = ? AND l.type = 'podcast'
			AND l.entry_id IN (SELECT entry_id FROM v_entry_years WHERE year = ?)`, userID, year)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var title string
		var done bool
		check(t, rows.Scan(&title, &done))
		out[title] = done
	}
	check(t, rows.Err())
	return out
}

func TestImportAntennaPod(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	other := user(t, s, "robin@example.com")

	// Already in the library: one by hand with a pass of its own, one on
	// the backlog (no passes), and a Podcast Index work another user
	// added, whose feed URL the backup shares.
	byHand := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "podcast", Title: "Night Signals"}))
	must[int64](t)(s.AddPass(ctx, u, byHand, PassInput{Status: "paused", Started: "2023"}))
	backlog := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "podcast", Title: "harbor  TALK", Backlog: true}))
	var catalog int64
	check(t, s.DB.QueryRowContext(ctx, `INSERT INTO works (type, title, external_ids) VALUES ('podcast', 'Small Hours',
		'{"podcastindex": 5001, "feed_url": "https://feeds.example.com/small-hours.rss"}') RETURNING id`).Scan(&catalog))
	check(t, s.DB.QueryRowContext(ctx, `INSERT INTO library_entries (user_id, work_id) VALUES (?, ?) RETURNING id`, other, catalog).Scan(new(int64)))

	plan := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Harbor Talk", "https://feeds.example.com/harbor.rss", "in_progress", true, "2025-01-01", "", 2025, 2026),
		podcast("The Lighthouse Case", "https://feeds.example.com/lighthouse.rss", "done", false, "2024-02-01", "2024-03-05", 2024),
		podcast("Night Signals", "https://feeds.example.com/night.rss", "paused", false, "2024-05-01", "", 2024),
		podcast("Small Hours", "http://www.feeds.example.com/small-hours.rss/", "paused", false, "2025-06-01", "", 2025),
		podcast("Members Hour", "https://members.example.com/rss?auth=abc123", "in_progress", true, "2026-09-10", "", 2026),
	}}

	// A dry run writes nothing.
	dry := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, true))
	if dry.NewEntries != 3 || dry.NewPasses != 4 || dry.NewYears != 6 {
		t.Errorf("dry run %+v", dry)
	}
	if got := rowTitles(must[[]Row](t)(s.Library(ctx, u, Filter{}))); len(got) != 2 {
		t.Fatalf("dry run wrote: %v", got)
	}

	rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	if rep.NewEntries != 3 || rep.NewPasses != 4 || rep.Filled != 0 || rep.NewYears != 6 {
		t.Errorf("report %+v", rep)
	}
	found := map[string]string{}
	for _, r := range rep.Podcasts {
		found[r.Title] = r.Found + "/" + r.Pass
	}
	if want := map[string]string{
		"Harbor Talk": "title/new", "The Lighthouse Case": "new/new", "Night Signals": "title/kept",
		"Small Hours": "catalog/new", "Members Hour": "new/new",
	}; !maps.Equal(found, want) {
		t.Errorf("found %v", found)
	}
	// The backlog entry got the pass and left the backlog.
	if e := must[Entry](t)(s.Entry(ctx, u, backlog)); e.InBacklog {
		t.Error("still on the backlog")
	}
	if ps := must[[]Pass](t)(s.Passes(ctx, u, backlog)); len(ps) != 1 || ps[0].Status != "in_progress" || !ps[0].Ongoing || ps[0].Started != "2025-01-01" {
		t.Errorf("backlog entry's passes %+v", ps)
	}
	// The hand-made entry kept its one pass and gained 2024.
	if ps := must[[]Pass](t)(s.Passes(ctx, u, byHand)); len(ps) != 1 || ps[0].Started != "2023" {
		t.Errorf("by-hand entry's passes %+v", ps)
	}
	// Question 12: podcasts in a year, and which were finished.
	if got := podcastYears(t, s, u, 2024); !maps.Equal(got, map[string]bool{"The Lighthouse Case": true, "Night Signals": false}) {
		t.Errorf("2024: %v", got)
	}
	if got := podcastYears(t, s, u, 2025); !maps.Equal(got, map[string]bool{"harbor  TALK": false, "Small Hours": false}) {
		t.Errorf("2025: %v", got)
	}
	// Custom works keep what matching needs.
	var lighthouse, creator string
	check(t, s.DB.QueryRowContext(ctx, `SELECT metadata ->> '$.antennapod.feed_url', metadata ->> '$.antennapod.creator'
		FROM works WHERE title = 'The Lighthouse Case'`).Scan(&lighthouse, &creator))
	if lighthouse != "https://feeds.example.com/lighthouse.rss" || creator != "Example Audio" {
		t.Errorf("hints %q %q", lighthouse, creator)
	}
	queued := must[[]QueuedMatch](t)(s.QueueImportMatches(ctx, u))
	if len(queued) != 2 {
		t.Errorf("queued %d matches, want the two custom works", len(queued))
	}

	// Meanwhile the user paused Harbor Talk, and The Lighthouse Case's
	// dates went empty.
	harbor := must[[]Pass](t)(s.Passes(ctx, u, backlog))[0]
	check(t, s.SetPassStatus(ctx, u, harbor.ID, "paused"))
	check(t, exec(s, `UPDATE passes SET started = NULL, finished = NULL WHERE source_ref = 'antennapod:https://feeds.example.com/lighthouse.rss'`))

	// A newer backup: Harbor Talk and Night Signals heard in 2027, Members
	// Hour finished, a new podcast. New years and the new podcast come
	// in; nothing stored changes; only the empty dates are filled.
	plan.Podcasts[0].Years = []int{2025, 2026, 2027}
	plan.Podcasts[0].Status, plan.Podcasts[0].Ongoing, plan.Podcasts[0].Finished = "done", false, "2027-02-01"
	plan.Podcasts[2].Years = []int{2024, 2027}
	plan.Podcasts[4].Status, plan.Podcasts[4].Ongoing, plan.Podcasts[4].Finished = "done", false, "2027-01-02"
	plan.Podcasts = append(plan.Podcasts, podcast("Fresh Feed", "https://feeds.example.com/fresh.rss", "in_progress", true, "2027-01-05", "", 2027))
	again := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	if again.NewEntries != 1 || again.NewPasses != 1 || again.Filled != 1 || again.NewYears != 3 {
		t.Errorf("again %+v", again)
	}
	for _, r := range again.Podcasts {
		if r.Found != "imported" && r.Title != "Fresh Feed" {
			t.Errorf("%s found by %s on a re-run", r.Title, r.Found)
		}
	}
	if ps := must[[]Pass](t)(s.Passes(ctx, u, backlog)); ps[0].Status != "paused" || ps[0].Finished != "" {
		t.Errorf("the user's change was overwritten: %+v", ps[0])
	}
	var lhDates, membersPass string
	check(t, s.DB.QueryRowContext(ctx, `SELECT
		(SELECT started || ' ' || finished FROM passes WHERE source_ref = 'antennapod:https://feeds.example.com/lighthouse.rss'),
		(SELECT status || ' ' || coalesce(finished, '-') FROM passes WHERE source_ref = 'antennapod:https://members.example.com/rss?auth=abc123')`).
		Scan(&lhDates, &membersPass))
	if lhDates != "2024-02-01 2024-03-05" || membersPass != "in_progress -" {
		t.Errorf("lighthouse %q, members %q", lhDates, membersPass)
	}
	if got := podcastYears(t, s, u, 2027); !maps.Equal(got, map[string]bool{"harbor  TALK": false, "Night Signals": false, "Fresh Feed": false}) {
		t.Errorf("2027: %v", got)
	}
	var passes, activity int
	check(t, s.DB.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM passes WHERE source_ref LIKE 'antennapod:%'),
		(SELECT count(*) FROM activity WHERE source_ref LIKE 'antennapod:%')`).Scan(&passes, &activity))
	if passes != 5 || activity != 9 {
		t.Errorf("%d passes, %d activity rows", passes, activity)
	}
	// Nothing touched the other user.
	if got := rowTitles(must[[]Row](t)(s.Library(ctx, other, Filter{}))); !slices.Equal(got, []string{"Small Hours"}) {
		t.Errorf("other user %v", got)
	}

	// Rollback: the new entries go to the Trash; the rows added to the
	// user's own entries are trashed; their own pass stays.
	entries, rows, err := s.RollbackAntennaPod(ctx, u)
	check(t, err)
	if entries != 4 || rows != 6 { // Harbor Talk's pass and 3 years, Night Signals' 2 years
		t.Errorf("rolled back %d entries, %d rows", entries, rows)
	}
	if got := rowTitles(must[[]Row](t)(s.Library(ctx, u, Filter{Sort: "title"}))); !slices.Equal(got, []string{"harbor  TALK", "Night Signals"}) {
		t.Errorf("after rollback %v", got)
	}
	if ps := must[[]Pass](t)(s.Passes(ctx, u, byHand)); len(ps) != 1 || ps[0].Started != "2023" {
		t.Errorf("by-hand entry's passes after rollback %+v", ps)
	}
	if got := podcastYears(t, s, u, 2027); len(got) != 0 {
		t.Errorf("2027 after rollback: %v", got)
	}
}

func exec(s *Store, q string) error {
	_, err := s.DB.Exec(q)
	return err
}

func TestLinks(t *testing.T) {
	for link, want := range map[string][]string{
		"https://example.com/a": {"https://example.com/a"},
		"http://example.com":    {"http://example.com"},
		"ftp://example.com/a":   nil,
		"https://":              nil,
		"example.com/a":         nil,
		"":                      nil,
		"http://exa mple.com/%": nil,
	} {
		if got := links(link); !slices.Equal(got, want) {
			t.Errorf("links(%q) = %v, want %v", link, got, want)
		}
	}
}

func TestNormFeedURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://WWW.Example.com/feed/":        "example.com/feed",
		"  http://example.com/feed?id=3 ":      "example.com/feed?id=3",
		"https://example.com/":                 "example.com",
		"https://example.com/a%20b/":           "example.com/a%20b",
		"https://www.www.example.com/feed.xml": "www.example.com/feed.xml",
		"not a url":                            "",
		"https://":                             "",
		"":                                     "",
		"http://[::1":                          "",
	} {
		if got := normFeedURL(in); got != want {
			t.Errorf("normFeedURL(%q) = %q, want %q", in, got, want)
		}
	}
	if SameFeed("", "") || SameFeed("https://a.example/x", "https://b.example/x") || !SameFeed("http://a.example/x/", "https://www.a.example/x") {
		t.Error("SameFeed")
	}
}

func TestImportAntennaPodFinds(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")

	addWork := func(title, original, externalIDs, metadata string) {
		t.Helper()
		var work int64
		check(t, s.DB.QueryRowContext(ctx, `INSERT INTO works (type, title, original_title, external_ids, metadata)
			VALUES ('podcast', ?, nullif(?, ''), ?, ?) RETURNING id`, title, original, externalIDs, metadata).Scan(&work))
		check(t, s.DB.QueryRowContext(ctx, `INSERT INTO library_entries (user_id, work_id) VALUES (?, ?) RETURNING id`, u, work).Scan(new(int64)))
	}
	addWork("Renamed Show", "", `{"feed_url": "https://feeds.example.com/renamed.rss"}`, `{}`)
	addWork("Hinted Show", "", `{}`, `{"antennapod": {"feed_url": "https://feeds.example.com/hinted.rss"}}`)
	addWork("Localised Show", "Original Name", `{}`, `{}`)
	addWork("Bare Show", "", `{}`, `{}`)

	rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Another Name", "https://www.feeds.example.com/renamed.rss/", "paused", false, "2025-01-01", ""),
		podcast("Other Name", "http://feeds.example.com/hinted.rss", "paused", false, "2025-01-01", ""),
		podcast("original  NAME", "https://feeds.example.com/localised.rss", "paused", false, "2025-01-01", ""),
		podcast("Unrelated", "", "paused", false, "2025-01-01", ""),
	}}, false))
	found := map[string]string{}
	for _, r := range rep.Podcasts {
		found[r.Title] = r.Found
	}
	if want := map[string]string{
		"Another Name": "feed URL", "Other Name": "feed URL", "original  NAME": "title", "Unrelated": "new",
	}; !maps.Equal(found, want) {
		t.Errorf("found %v, want %v", found, want)
	}
}
