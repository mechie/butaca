package store

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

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
	check(t, s.SetPassStatus(ctx, u, harbor.ID, "paused", ""))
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
	entries, rows, _, err := s.RollbackAntennaPod(ctx, u)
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
		"https://Feeds.Example.com.:443/a%2fb": "feeds.example.com/a%2Fb",
		"http://example.com:80/feed?x=%c3%a9":  "example.com/feed?x=%C3%A9",
		"https://u:p@example.com/feed":         "example.com/feed",
		"https://example.com:8443/feed":        "example.com:8443/feed",
		"https://example.com:80/feed":          "example.com:80/feed",
		"http://example.com:443/feed":          "example.com:443/feed",
		"https://Example.com.:8443/feed":       "example.com:8443/feed",
		"https://example.com:/feed":            "example.com/feed",
		"https://[2001:DB8::1]:443/feed":       "[2001:db8::1]/feed",
		"https://[2001:db8::1]:8443/feed":      "[2001:db8::1]:8443/feed",
		"https://:443/feed":                    "",
		"http://./feed":                        "",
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

// A backup can hold thousands of feeds (every one ever previewed):
// imported twice, the second run finds each one and adds nothing.
func TestImportAntennaPodMany(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	var feeds []antennapod.Feed
	for i := range 500 {
		f := antennapod.Feed{URL: fmt.Sprintf("https://feeds.example.com/%d.rss", i), Title: fmt.Sprintf("Show %d", i), Episodes: 10, Played: 3}
		for y := range 5 {
			f.Listens = append(f.Listens, time.Date(2020+y, 3, 1, 0, 0, 0, 0, time.UTC))
		}
		feeds = append(feeds, f)
	}
	plan := antennapod.Assemble(feeds, time.UTC)
	first := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	again := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	if first.NewEntries != 500 || first.NewYears != 2500 || again.NewEntries+again.NewPasses+again.NewYears != 0 ||
		again.Podcasts[0].Found != "imported" {
		t.Errorf("first %d entries, %d years; again %+v", first.NewEntries, first.NewYears, again.Podcasts[0])
	}
}

// An earlier import's activity rows are found by the podcast's own ref,
// not by its start: a feed URL with a "#" in it began another's, and
// that other podcast went onto the first one's entry.
func TestImportAntennaPodFragment(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	byHand := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "podcast", Title: "Harbor Talk"}))
	must[int64](t)(s.AddPass(ctx, u, byHand, PassInput{Status: "paused", Started: "2023"}))
	first := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Harbor Talk", "https://feeds.example.com/a?p#b", "paused", false, "2024-01-01", "", 2024)}}
	if rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, first, false)); rep.Podcasts[0].Found != "title" {
		t.Fatalf("first %+v", rep.Podcasts[0])
	}
	other := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Other Show", "https://feeds.example.com/a?p", "paused", false, "2024-01-01", "", 2024)}}
	if rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, other, false)); rep.Podcasts[0].Found != "new" {
		t.Errorf("other %+v", rep.Podcasts[0])
	}
}

// A podcast found by its title is found however its accents are
// written: one feed writes "é" as an "e" and a mark.
func TestImportAntennaPodComposedTitle(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "podcast", Title: "Café Talk"}))
	plan := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("CAFE\u0301 talk", "https://feeds.example.com/cafe.rss", "paused", false, "2024-01-01", "", 2024)}}
	if rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false)); rep.Podcasts[0].Found != "title" || rep.NewEntries != 0 {
		t.Errorf("%+v", rep)
	}
}

// The command line imports for a login: a dry run leaves no user behind
// for a login not seen yet, and an import keeps the name a user chose.
func TestImportAntennaPodLogin(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	plan := antennapod.Assemble([]antennapod.Feed{{URL: "https://feeds.example.com/a.rss", Title: "Harbor Talk", Episodes: 2, Played: 1,
		Listens: []time.Time{time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)}}}, time.UTC)
	sh := shared(s)
	rep := must[AntennaPodReport](t)(sh.ImportAntennaPodLogin(ctx, "robin@example.com", plan, true))
	if rep.NewEntries != 1 {
		t.Errorf("dry run: %+v", rep)
	}
	var users, works int
	if err := s.DB.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM works)`).Scan(&users, &works); err != nil ||
		users != 0 || works != 0 {
		t.Fatalf("after a dry run: %d users, %d works, %v", users, works, err)
	}

	u := must[User](t)(sh.EnsureUser(ctx, "alex@example.com", "Alex Doe"))
	if rep = must[AntennaPodReport](t)(sh.ImportAntennaPodLogin(ctx, "alex@example.com", plan, true)); rep.NewEntries != 1 {
		t.Errorf("dry run for a known login: %+v", rep)
	}
	rep = must[AntennaPodReport](t)(sh.ImportAntennaPodLogin(ctx, "alex@example.com", plan, false))
	var kept string
	if err := s.DB.QueryRowContext(ctx, `SELECT display_name FROM users WHERE id = ?`, u.ID).Scan(&kept); err != nil ||
		kept != "Alex Doe" || rep.NewEntries != 1 {
		t.Errorf("import: %+v; name %q %v", rep, kept, err)
	}
	rep = must[AntennaPodReport](t)(sh.ImportAntennaPodLogin(ctx, "sam@example.com", plan, false))
	var name string
	if err := s.DB.QueryRowContext(ctx, `SELECT display_name FROM users WHERE auth_subject = 'sam@example.com'`).Scan(&name); err != nil ||
		name != "sam" || rep.NewEntries != 1 {
		t.Errorf("new login: %q %v %+v", name, err, rep)
	}
}

// EntryFeedURL finds the feed an import made an entry from, for its user
// alone.
func TestEntryFeedURL(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u, other := user(t, s, "feeds@example.com"), user(t, s, "other-feeds@example.com")
	const feed = "https://feeds.example.com/harbor"
	first := time.Date(2025, 3, 4, 5, 0, 0, 0, time.UTC)
	plan := antennapod.Assemble([]antennapod.Feed{{URL: feed, Title: "Harbor Talk", Episodes: 2, Played: 1,
		Listens: []time.Time{first}, Newest: first}}, time.UTC)
	must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	var id int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT id FROM library_entries WHERE user_id = ?`, u).Scan(&id))
	if got, err := s.EntryFeedURL(ctx, u, id); got != feed || err != nil {
		t.Errorf("the podcast's feed: %q, %v", got, err)
	}
	if got, err := s.EntryFeedURL(ctx, other, id); got != "" || !errors.Is(err, ErrNotFound) {
		t.Errorf("another user's podcast: %q, %v", got, err)
	}
	book := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Harbor Tales"}))
	if got, err := s.EntryFeedURL(ctx, u, book); got != "" || err != nil {
		t.Errorf("a book's feed: %q, %v", got, err)
	}
}

// A feed with no title, or only an email address, is named for its
// host, and another private feed on that host gets the same name: they
// are two podcasts all the same.
func TestImportAntennaPodHostTitles(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	listens := []time.Time{time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)}
	plan := antennapod.Assemble([]antennapod.Feed{
		{URL: "https://private.example.com/rss/1?auth=a", Title: "alex@example.com", Listens: listens},
		{URL: "https://private.example.com/rss/2?auth=b", Title: "", Listens: listens},
	}, time.UTC)
	if !plan.Podcasts[0].TitleFromHost || !plan.Podcasts[1].TitleFromHost {
		t.Fatalf("%+v", plan.Podcasts)
	}
	// One the user added by hand is named like the host too.
	must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "podcast", Title: "private.example.com"}))
	// One import, then another: the first one's entry is named for the
	// host by then.
	first := antennapod.Plan{Podcasts: plan.Podcasts[:1]}
	if rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, first, false)); rep.NewEntries != 1 {
		t.Fatalf("first %+v", rep)
	}
	rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	if rep.NewEntries != 1 || rep.Podcasts[0].Found != "imported" || rep.Podcasts[1].Found != "new" {
		t.Errorf("%+v", rep)
	}
	// A title made up from the host is a poor one to search by: the
	// match goes to review.
	var sure int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM works WHERE created_by = ? AND metadata ->> '$.antennapod' IS NOT NULL
		AND coalesce(metadata ->> '$.antennapod.uncertain', 0) = 0`, u).Scan(&sure))
	if sure != 0 {
		t.Errorf("%d host-named works sure of their title", sure)
	}
}

// Two feeds whose titles differ only in their own addresses, taken out,
// are two podcasts, and none is one titled by hand like what's left. An
// email taken out leaves the title it had been added to.
func TestImportAntennaPodAddressTitles(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	for _, title := range []string{"Private podcast", "Harbor Talk"} {
		must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "podcast", Title: title}))
	}
	listens := []time.Time{time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)}
	plan := antennapod.Assemble([]antennapod.Feed{
		{URL: "https://feeds.example.com/show-a", Title: "Private podcast https://feeds.example.com/show-a", Listens: listens},
		{URL: "https://feeds.example.com/show-b", Title: "Private podcast feeds.example.com/show-b", Listens: listens},
		{URL: "https://feeds.example.com/show-d", Title: "Private podcast (feed for alex@example.com: https://feeds.example.com/show-d)", Listens: listens},
		{URL: "https://feeds.example.com/talk", Title: "Harbor Talk (private feed for alex@example.com)", Listens: listens},
	}, time.UTC)
	rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	var found []string
	for _, p := range rep.Podcasts {
		found = append(found, p.Title+": "+p.Found+", "+p.Pass)
	}
	slices.Sort(found)
	want := []string{"Harbor Talk: title, new", "Private podcast: new, new", "Private podcast: new, new", "Private podcast: new, new"}
	if !slices.Equal(found, want) || rep.NewEntries != 3 {
		t.Errorf("%q, want %q; %+v", found, want, rep)
	}

	// Nor does a feed with just those words for its title find one of
	// them, in the same import or a later one.
	bob := user(t, s, "bob@example.com")
	plain := antennapod.Assemble([]antennapod.Feed{{URL: "https://feeds.example.org/c", Title: "Private podcast", Listens: listens}}, time.UTC).Podcasts
	same := antennapod.Plan{Podcasts: append(slices.Clone(plan.Podcasts[1:2]), plain...)}
	if rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, bob, same, false)); rep.NewEntries != 2 || rep.NewPasses != 2 {
		t.Errorf("a plain title in the same import: %+v", rep)
	}
	cleo := user(t, s, "cleo@example.com")
	for _, p := range [][]antennapod.Podcast{plan.Podcasts[1:2], plain} {
		if rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, cleo, antennapod.Plan{Podcasts: p}, false)); rep.NewEntries != 1 || rep.NewPasses != 1 {
			t.Errorf("a plain title in a later import: %+v", rep)
		}
	}

	// Once the user has given it a title, it's found by that.
	dana := user(t, s, "dana@example.com")
	must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, dana, antennapod.Plan{Podcasts: plan.Podcasts[1:2]}, false))
	var id int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT id FROM library_entries WHERE user_id = ?`, dana).Scan(&id))
	moved := antennapod.Assemble([]antennapod.Feed{{URL: "https://feeds.example.org/d", Title: "Night Ferry", Listens: listens}}, time.UTC)
	must[*QueuedMatch](t)(s.UpdateEntry(ctx, dana, id, EntryEdit{Title: "Night Ferry"}))
	if rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, dana, moved, false)); rep.NewEntries != 0 || rep.Podcasts[0].Found != "title" {
		t.Errorf("a renamed podcast: %+v", rep)
	}
}

// A feed found by its URL under another spelling of it (http, "www.")
// adds no second row for a year the earlier import already counted.
func TestImportAntennaPodMovedFeed(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	first := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Harbor Talk", "http://www.feeds.example.com/a.rss", "paused", false, "2024-01-01", "", 2024)}}
	must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, first, false))
	moved := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Harbor Talk", "https://feeds.example.com/a.rss", "paused", false, "2024-01-01", "", 2024, 2025)}}
	rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, moved, false))
	if r := rep.Podcasts[0]; r.Found != "imported" || r.Pass != "same" || !slices.Equal(r.NewYears, []int{2025}) || rep.NewEntries != 0 {
		t.Errorf("%+v", rep)
	}
}

// A rollback keeps an entry the import made once the user has logged a
// pass of their own on it: only the import's rows go.
func TestRollbackAntennaPodKeepsOwn(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	plan := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Harbor Talk", "https://feeds.example.com/a.rss", "paused", false, "2024-01-01", "", 2024),
		podcast("Night Signals", "https://feeds.example.com/b.rss", "paused", false, "2024-01-01", "", 2024)}}
	must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	rows := must[[]Row](t)(s.Library(ctx, u, Filter{Sort: "title"}))
	if len(rows) != 2 {
		t.Fatalf("%v", rowTitles(rows))
	}
	harbor := rows[0].EntryID
	must[int64](t)(s.AddPass(ctx, u, harbor, PassInput{Status: "done", Started: "2026"}))
	entries, n, kept, err := s.RollbackAntennaPod(ctx, u)
	check(t, err)
	if entries != 1 || n != 2 || kept != 1 { // Night Signals; Harbor Talk's imported pass and year
		t.Errorf("rolled back %d entries, %d rows; kept %d", entries, n, kept)
	}
	if got := rowTitles(must[[]Row](t)(s.Library(ctx, u, Filter{}))); !slices.Equal(got, []string{"Harbor Talk"}) {
		t.Errorf("after rollback %v", got)
	}
	if ps := must[[]Pass](t)(s.Passes(ctx, u, harbor)); len(ps) != 1 || ps[0].Started != "2026" {
		t.Errorf("passes after rollback %+v", ps)
	}
}

// A feed found by its title, then imported under another spelling of
// its URL and a new title, is found by its earlier import's ref: no
// second entry, its year not counted twice.
func TestImportAntennaPodRespelledRenamed(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	plan := func(url, title string, years ...int) antennapod.Plan {
		return antennapod.Plan{Podcasts: []antennapod.Podcast{podcast(title, url, "paused", false, "2024-01-01", "", years...)}}
	}
	must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "podcast", Title: "Harbor Talk"}))
	if rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan("https://feeds.example.com/a.rss", "Harbor Talk", 2024), false)); rep.Podcasts[0].Found != "title" {
		t.Fatalf("first %+v", rep)
	}
	later := plan("http://www.feeds.example.com/a.rss", "Harbor Talk: Season Two", 2024, 2025)
	for _, want := range []int{1, 0} {
		rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, later, false))
		if r := rep.Podcasts[0]; rep.NewEntries != 0 || r.Found != "imported" || rep.NewYears != want {
			t.Errorf("want %d new years: %+v", want, rep)
		}
	}
}

// A feed told apart from another only by its fragment is another
// podcast to the earlier import's refs, however its URL is spelled.
func TestImportAntennaPodRespelledFragment(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "podcast", Title: "Harbor Talk"}))
	first := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Harbor Talk", "https://feeds.example.com/a#one", "paused", false, "2024-01-01", "", 2024)}}
	must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, first, false))
	for _, c := range []struct{ url, found string }{{"http://www.feeds.example.com/a#one", "imported"}, {"http://www.feeds.example.com/a#two", "new"},
		{"http://www.feeds.example.com/b#one", "new"}, {"https://feeds.example.com/a", "new"}} {
		p := antennapod.Plan{Podcasts: []antennapod.Podcast{podcast("Other Show", c.url, "paused", false, "2024-01-01", "", 2024)}}
		if rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, p, true)); rep.Podcasts[0].Found != c.found {
			t.Errorf("%s: %+v", c.url, rep.Podcasts[0])
		}
	}
}

// Feeds with no host to their URL (a local file), even with one
// fragment, aren't one feed to the refs: each is its own podcast.
func TestImportAntennaPodHostlessFeeds(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "podcast", Title: "Harbor Talk"}))
	first := antennapod.Plan{Podcasts: []antennapod.Podcast{podcast("Harbor Talk", "file:///feeds/a.xml#one", "paused", false, "2024-01-01", "", 2024)}}
	must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, first, false))
	other := antennapod.Plan{Podcasts: []antennapod.Podcast{podcast("Other Show", "file:///feeds/b.xml#one", "paused", false, "2024-01-01", "", 2024)}}
	if rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, other, true)); rep.Podcasts[0].Found != "new" {
		t.Errorf("%+v", rep.Podcasts[0])
	}
}

// Two spellings of one feed in one backup: the second is found by the
// first's entry and takes its pass as it is, with dates of its own left
// out, this run and the next.
func TestImportAntennaPodTwoSpellingsOneBackup(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	plan := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Harbor Talk", "http://feeds.example.com/a", "paused", false, "2022-01-01", "", 2022),
		podcast("Harbor Talk", "https://feeds.example.com/a", "done", false, "2023-01-01", "2024-06-01", 2024)}}
	rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	if r := rep.Podcasts[1]; rep.NewEntries != 1 || rep.Filled != 0 || r.Pass != "same" {
		t.Errorf("%+v", rep)
	}
	// Nor on the next run, with the pass marked done meanwhile.
	var pass int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT id FROM passes`).Scan(&pass))
	check(t, s.UpdatePass(ctx, u, pass, PassInput{Status: "done", Started: "2022-01-01"}))
	rep = must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	var finished string
	check(t, s.DB.QueryRowContext(ctx, `SELECT coalesce(finished, '') FROM passes WHERE id = ?`, pass).Scan(&finished))
	if r := rep.Podcasts[1]; rep.Filled != 0 || r.Pass != "same" || finished != "" {
		t.Errorf("again: %+v, finished %q", rep, finished)
	}
}

// Two spellings of one feed in one backup, under two titles, one found by
// title on an entry without a feed URL: the other spelling is found by
// the first's ref, as it would be on a later run, not made a second entry.
func TestImportAntennaPodTwoSpellingsByTitle(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "podcast", Title: "Harbor Talk"}))
	plan := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Harbor Talk", "http://feeds.example.com/a", "paused", false, "2022-01-01", "", 2022),
		podcast("Harbor Talk Extra", "https://feeds.example.com/a", "paused", false, "2022-01-01", "", 2022)}}
	for _, want := range []int{1, 0} {
		rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
		var live int
		check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM library_entries WHERE deleted_at IS NULL`).Scan(&live))
		if rep.NewEntries != 0 || rep.NewYears != want || live != 1 {
			t.Errorf("want %d new years: %+v, %d entries live", want, rep, live)
		}
	}
}

// A podcast new to the library on a provider work is found, for the
// rest of the run, by the provider's title as the next run finds it, not
// by the backup's: another feed of the backup's title, adding nothing
// there, isn't put on it only to be made a second entry next time.
func TestImportAntennaPodCatalogTitle(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	_, err := s.DB.ExecContext(ctx, `INSERT INTO works (type, title, external_ids) VALUES ('podcast', 'Harbor Talk (Official)',
		'{"podcastindex": 5001, "feed_url": "https://feeds.example.com/a.rss"}')`)
	check(t, err)
	plan := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Harbor Talk", "https://feeds.example.com/a.rss", "paused", false, "2024-01-01", "", 2024),
		podcast("Harbor Talk", "https://feeds.example.com/b.rss", "paused", false, "2024-01-01", "", 2024)}}
	first := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	again := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	if first.NewEntries != 2 || again.NewEntries+again.NewPasses+again.NewYears != 0 {
		t.Errorf("first %+v; again %+v", first, again)
	}
}

// A podcast new to the library on a provider work is found, for the rest
// of the run, by the work's original title too, as the next run finds
// it.
func TestImportAntennaPodCatalogOriginalTitle(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	_, err := s.DB.ExecContext(ctx, `INSERT INTO works (type, title, original_title, external_ids) VALUES ('podcast', 'Harbor Talk (Official)',
		'Harbor Talk', '{"podcastindex": 5001, "feed_url": "https://feeds.example.com/a.rss"}')`)
	check(t, err)
	plan := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Harbor Talk", "https://feeds.example.com/a.rss", "paused", false, "2024-01-01", "", 2024),
		podcast("Harbor Talk", "https://feeds.example.com/b.rss", "paused", false, "2024-01-01", "", 2024)}}
	first := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	again := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	if first.NewEntries != 1 || again.NewEntries+again.NewPasses+again.NewYears != 0 {
		t.Errorf("first %+v; again %+v", first, again)
	}
}

// Two provider works with one feed URL: the import takes the older.
func TestImportAntennaPodCatalogFirst(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	_, err := s.DB.ExecContext(ctx, `INSERT INTO works (type, title, external_ids) VALUES
		('podcast', 'Harbor Talk', '{"podcastindex": 5001, "feed_url": "https://feeds.example.com/a.rss"}'),
		('podcast', 'Harbor Talk (Mirror)', '{"podcastindex": 5002, "feed_url": "http://www.feeds.example.com/a.rss"}')`)
	check(t, err)
	plan := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Harbor Talk", "https://feeds.example.com/a.rss", "paused", false, "2024-01-01", "", 2024)}}
	must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	if got := rowTitles(must[[]Row](t)(s.Library(ctx, u, Filter{}))); !slices.Equal(got, []string{"Harbor Talk"}) {
		t.Errorf("library %v", got)
	}
}

// Another feed's pass on the entry found by title isn't this feed's: the
// entry keeps it as a pass of its own.
func TestImportAntennaPodOtherFeedsPass(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	plan := antennapod.Plan{Podcasts: []antennapod.Podcast{
		podcast("Harbor Talk", "https://feeds.example.com/a.rss", "paused", false, "2024-01-01", "", 2024),
		podcast("Harbor Talk", "https://feeds.example.com/b.rss", "paused", false, "2024-01-01", "", 2025)}}
	rep := must[AntennaPodReport](t)(s.ImportAntennaPod(ctx, u, plan, false))
	if r := rep.Podcasts[1]; r.Found != "title" || r.Pass != "kept" || rep.NewEntries != 1 {
		t.Errorf("%+v", rep)
	}
}
