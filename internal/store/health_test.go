package store

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
)

func TestOddPasses(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u, other := user(t, s, "odd@example.com"), user(t, s, "other@example.com")
	add := func(userID int64, title string, released fuzzy.Date) int64 {
		t.Helper()
		return must[int64](t)(s.AddEntry(ctx, userID, NewEntry{Type: "book", Title: title, ReleaseDate: released}))
	}
	pass := func(userID, entryID int64, in PassInput) int64 {
		t.Helper()
		if in.Status == "" {
			in.Status = "done"
		}
		return must[int64](t)(s.AddPass(ctx, userID, entryID, in))
	}
	today := fuzzy.Date("2026-06-15")

	early := add(u, "Early Reader", "2020-05-01")
	byDay := pass(u, early, PassInput{Started: "2019-12-30", Finished: "2020-05-02"})
	pass(u, early, PassInput{Started: "2020-04-30"})                             // earlier the same year (a preview): fine
	pass(u, early, PassInput{Started: "2020"})                                   // same year, coarser: fine
	byMonth := pass(u, early, PassInput{Finished: "2019-11", Status: "dropped"}) // no start: its finish counts
	byYear := add(u, "Next Year", "2021")
	yearPass := pass(u, byYear, PassInput{Started: "2020-12"})
	future := add(u, "Ahead", "")
	tomorrow := pass(u, future, PassInput{Started: "2026-06-10", Finished: "2026-06-16"})
	pass(u, future, PassInput{Started: "2026-06-15"}) // today: fine
	pass(u, future, PassInput{Started: "2026-06"})    // this month: fine
	nextYear := pass(u, future, PassInput{Started: "2027"})
	undated := add(u, "Undated", "")
	pass(u, undated, PassInput{Status: "in_progress"})

	// A season's pass goes by the season's release.
	show := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Two Seasons", ReleaseDate: "2010", Seasons: 2}))
	var season1, season2 int64
	if err := s.DB.QueryRowContext(ctx, `SELECT min(s.id), max(s.id) FROM works s JOIN library_entries e ON e.work_id = s.parent_id
		WHERE e.id = ?`, show).Scan(&season1, &season2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE works SET release_date = '2012-03' WHERE id = ?`, season2); err != nil {
		t.Fatal(err)
	}
	seasonPass := pass(u, show, PassInput{SeasonID: season2, Started: "2011-01-01"})
	pass(u, show, PassInput{SeasonID: season1, Started: "2011-01-01"}) // season 1 has the show's date

	// Trashed passes and entries, and other users', don't count.
	trashed := pass(u, early, PassInput{Started: "2019"})
	if err := s.TrashPass(ctx, u, trashed); err != nil {
		t.Fatal(err)
	}
	gone := add(u, "Gone", "2020")
	pass(u, gone, PassInput{Started: "2019"})
	if err := s.TrashEntry(ctx, u, gone); err != nil {
		t.Fatal(err)
	}
	pass(other, add(other, "Theirs", "2020"), PassInput{Started: "2019"})

	got, n, err := s.OddPasses(ctx, u, today, false, Window{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if n != (HealthCount{Open: 6}) {
		t.Errorf("count %+v, want 6", n)
	}
	var ids []int64
	wrong := map[int64][2]bool{}
	for _, p := range got {
		ids = append(ids, p.PassID)
		wrong[p.PassID] = [2]bool{p.StartedAhead || p.StartedEarly, p.FinishedAhead || p.FinishedEarly}
	}
	// By title (Ahead, Early Reader, Next Year, Two Seasons), then pass.
	want := []int64{tomorrow, nextYear, byDay, byMonth, yearPass, seasonPass}
	if !slices.Equal(ids, want) {
		t.Errorf("passes %v, want %v", ids, want)
	}
	started, finished := [2]bool{true, false}, [2]bool{false, true}
	if want := map[int64][2]bool{tomorrow: finished, nextYear: started, byDay: started, byMonth: finished, yearPass: started, seasonPass: started}; !maps.Equal(wrong, want) {
		t.Errorf("wrong dates (started, finished) by pass %v, want %v", wrong, want)
	}
	for _, p := range got {
		switch p.PassID {
		case tomorrow:
			if p.Release != "" || p.EntryID != future || p.Title != "Ahead" || p.Type != "book" || p.Finished != "2026-06-16" {
				t.Errorf("future pass %+v", p)
			}
		case byDay:
			if p.Release != "2020-05-01" || p.Started != "2019-12-30" || p.Finished != "2020-05-02" || p.Season != 0 {
				t.Errorf("pass before release %+v", p)
			}
		case seasonPass:
			if p.Season != 2 || p.Release != "2012-03" || p.EntryID != show {
				t.Errorf("season pass %+v", p)
			}
		}
	}

	// A window: the count stays whole.
	page, n, err := s.OddPasses(ctx, u, today, false, Window{Offset: 2, Limit: 2})
	if err != nil || n.Open != 6 || len(page) != 2 || page[0].PassID != byDay || page[1].PassID != byMonth {
		t.Errorf("window: %v, %d, %v", page, n, err)
	}
	// An import waiting in the review queue is left to it, until it's decided.
	waiting := add(u, "Waiting", "2020")
	pass(u, waiting, PassInput{Started: "2019"})
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO matches (user_id, work_id) SELECT user_id, work_id FROM library_entries WHERE id = ?`, waiting); err != nil {
		t.Fatal(err)
	}
	if _, n, err := s.OddPasses(ctx, u, today, false, Window{Limit: 10}); err != nil || n.Open != 6 {
		t.Errorf("with a pending match: %+v, %v", n, err)
	}
	check(t, exec(s, `UPDATE matches SET status = 'review'`))
	if _, n, err := s.OddPasses(ctx, u, today, false, Window{Limit: 10}); err != nil || n.Open != 6 {
		t.Errorf("with a match in review: %+v, %v", n, err)
	}
	check(t, exec(s, `UPDATE matches SET status = 'kept_custom'`))
	if _, n, err := s.OddPasses(ctx, u, today, false, Window{Limit: 10}); err != nil || n.Open != 7 {
		t.Errorf("once decided: %+v, %v", n, err)
	}
	// Both dates of a pass can be wrong: still to come, before the
	// release, or one of each.
	both := pass(other, add(other, "Both", "2020"), PassInput{Started: "2018", Finished: "2019-02"})
	ahead := pass(other, add(other, "Both Ahead", "2020"), PassInput{Started: "2026-06-16", Finished: "2026-07"})
	mixed := pass(other, add(other, "Mixed", "2020"), PassInput{Started: "2019", Finished: "2027"})
	odd, _, err := s.OddPasses(ctx, other, today, false, Window{Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []OddPass{
		{PassID: both, StartedEarly: true, FinishedEarly: true},
		{PassID: ahead, StartedAhead: true, FinishedAhead: true},
		{PassID: mixed, StartedEarly: true, FinishedAhead: true},
	} {
		p := odd[i]
		if got := (OddPass{PassID: p.PassID, StartedAhead: p.StartedAhead, FinishedAhead: p.FinishedAhead,
			StartedEarly: p.StartedEarly, FinishedEarly: p.FinishedEarly}); got != want {
			t.Errorf("wrong dates of %+v, want %+v", p, want)
		}
	}
	// None: no list.
	none, n, err := s.OddPasses(ctx, user(t, s, "none@example.com"), today, false, Window{Limit: 10})
	if err != nil || n != (HealthCount{}) || none != nil {
		t.Errorf("a user with none: %v, %d, %v", none, n, err)
	}
	theirs, n, err := s.OddPasses(ctx, other, today, false, Window{Limit: 10})
	if err != nil || n.Open != 4 || len(theirs) != 4 || theirs[3].Title != "Theirs" {
		t.Errorf("another user: %v, %d, %v", theirs, n, err)
	}
}

func TestLikelySamePeople(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u, other := user(t, s, "people@example.com"), user(t, s, "other@example.com")
	person := func(userID int64, name string, aliases ...string) int64 {
		t.Helper()
		id := must[int64](t)(s.AddPerson(ctx, userID, name))
		if len(aliases) > 0 {
			if err := s.UpdatePerson(ctx, userID, id, name, "", aliases); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	zoe := person(u, "Zoë")
	zoe2 := person(u, "zoe")
	morgan := person(u, "Morgan", "Mo")
	mo := person(u, "Mo")
	// Named alike and an alias of each other: one pair.
	jo := person(u, "Jo-Ann", "jo ann")
	jo2 := person(u, "Jo Ann")
	person(u, "Alex")
	person(u, "Alexa") // close isn't alike
	person(other, "Zoe")
	person(other, "Morgan")

	// zoe2 has a pass with them: merging keeps them.
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Together"}))
	must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Companions: []string{"zoe"}}))

	// Kai recommended two titles, Kaï was there for one: Kai is kept.
	kai2 := person(u, "Kaï")
	kai := person(u, "Kai")
	for _, title := range []string{"First Tip", "Second Tip"} {
		e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: title}))
		check(t, s.AddRecommendation(ctx, u, e, "Kai", "", "", ""))
	}
	must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Companions: []string{"Kaï"}}))

	got, _, err := s.LikelySamePeople(ctx, u, false, Window{})
	if err != nil {
		t.Fatal(err)
	}
	type pair struct {
		into, from     int64
		alias, aliasOf string
	}
	var have []pair
	for _, p := range got {
		have = append(have, pair{p.Into.ID, p.From.ID, p.Alias, p.AliasOf})
	}
	// By Into's name: Jo Ann (the lower ID on a tie), Kai, Morgan, zoe.
	want := []pair{{jo, jo2, "", ""}, {kai, kai2, "", ""}, {morgan, mo, "Mo", "Morgan"}, {zoe2, zoe, "", ""}}
	if !slices.Equal(have, want) {
		t.Errorf("pairs %+v, want %+v", have, want)
	}
	if len(got) == 4 && (got[3].Into.Name != "zoe" || got[3].Into.Together != 1 || got[1].Into.Recommended != 2) {
		t.Errorf("pairs %+v", got)
	}

	theirs, _, err := s.LikelySamePeople(ctx, other, false, Window{})
	if err != nil || len(theirs) != 0 {
		t.Errorf("another user: %v, %v", theirs, err)
	}
}

func TestLikelySameEntries(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u, other := user(t, s, "twice@example.com"), user(t, s, "other@example.com")
	custom := func(userID int64, typ, title, original string, released fuzzy.Date) int64 {
		t.Helper()
		return must[int64](t)(s.AddEntry(ctx, userID, NewEntry{Type: typ, Title: title, OriginalTitle: original, ReleaseDate: released}))
	}
	catalog := func(userID int64, title string, id int, released fuzzy.Date) int64 {
		t.Helper()
		return must[Added](t)(s.AddFromCatalog(ctx, userID, CatalogWork{Type: "movie", Title: title, ReleaseDate: released,
			Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id}}, false)).EntryID
	}
	ferry := catalog(u, "Night Ferry", 1, "2019-04-02")
	ferryHand := custom(u, "movie", "night ferry!", "", "")            // no year: still alike
	ferry2001 := custom(u, "movie", "Night Ferry", "", "2001")         // another year, but alike the one without
	custom(u, "book", "Night Ferry", "", "2019")                       // another type
	orchard := custom(u, "movie", "Glass Orchard", "", "2015")         // the article folds away
	orchard2 := custom(u, "movie", "El hort", "The Glass Orchard", "") // by its original title
	waiting := custom(u, "movie", "Glass Orchard", "", "")             // waiting in the review queue
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO matches (user_id, work_id) SELECT user_id, work_id FROM library_entries WHERE id = ?`, waiting); err != nil {
		t.Fatal(err)
	}
	// Accents fold however they're written.
	amelie := custom(u, "movie", "Am\u00e9lie", "", "")
	amelie2 := custom(u, "movie", "Ame\u0301lie", "", "")
	// Alike by title and by original title: one pair.
	crossing := custom(u, "book", "La travessia", "The Crossing", "")
	crossing2 := custom(u, "book", "La travessia", "The Crossing", "")
	gone := custom(u, "movie", "Night Ferry", "", "2019")
	if err := s.TrashEntry(ctx, u, gone); err != nil {
		t.Fatal(err)
	}
	catalog(other, "Night Ferry", 1, "2019-04-02")
	custom(other, "movie", "Night Ferry", "", "")

	got, _, err := s.LikelySameEntries(ctx, u, false, Window{})
	if err != nil {
		t.Fatal(err)
	}
	var have [][2]int64
	for _, p := range got {
		have = append(have, [2]int64{p.A.ID, p.B.ID})
	}
	// By title, articles aside: Amélie, Glass Orchard, Night Ferry (custom first), (La) travessia.
	want := [][2]int64{{amelie, amelie2}, {orchard, orchard2}, {ferryHand, ferry}, {ferryHand, ferry2001}, {crossing, crossing2}}
	if !slices.Equal(have, want) {
		t.Errorf("pairs %v, want %v", have, want)
	}
	if len(got) == 5 && (!got[2].A.Work.IsCustom || got[2].B.Work.IsCustom || got[2].B.Work.ExternalIDs["tmdb"] == nil) {
		t.Errorf("ferry pair %+v", got[2])
	}

	// Once the queue has decided, it's the page's again.
	if _, err := s.DB.ExecContext(ctx, `UPDATE matches SET status = 'kept_custom'`); err != nil {
		t.Fatal(err)
	}
	got, _, err = s.LikelySameEntries(ctx, u, false, Window{})
	if err != nil || len(got) != 7 {
		t.Errorf("after the queue: %d pairs, %v", len(got), err)
	}
	theirs, _, err := s.LikelySameEntries(ctx, other, false, Window{})
	if err != nil || len(theirs) != 1 {
		t.Errorf("another user: %v, %v", theirs, err)
	}
}

func TestCoverlessEntries(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u, other := user(t, s, "covers@example.com"), user(t, s, "other@example.com")
	sh := shared(s)
	custom := func(userID int64, typ, title string) int64 {
		t.Helper()
		return must[int64](t)(s.AddEntry(ctx, userID, NewEntry{Type: typ, Title: title}))
	}
	workOf := func(entryID int64) int64 {
		t.Helper()
		return must[Entry](t)(s.Entry(ctx, u, entryID)).Work.ID
	}
	// A provider work's cover comes with it, or with its refresh.
	must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "movie", Title: "Bare Provider", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 1}}, false))
	custom(u, "book", "A Book by Hand")
	another := custom(u, "game", "Another by Hand")
	custom(u, "live_event", "A Concert") // events rarely have one
	custom(u, "other", "Something Else")
	withCover := custom(u, "book", "With a Cover")
	if _, err := sh.SetCover(ctx, workOf(withCover), "w.jpg"); err != nil {
		t.Fatal(err)
	}
	waiting := custom(u, "book", "Waiting") // the review queue has it
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO matches (user_id, work_id, status) SELECT user_id, work_id, 'review' FROM library_entries WHERE id = ?`, waiting); err != nil {
		t.Fatal(err)
	}
	gone := custom(u, "book", "Gone")
	if err := s.TrashEntry(ctx, u, gone); err != nil {
		t.Fatal(err)
	}
	custom(other, "book", "Theirs")

	titlesOf := func(es []Entry) []string {
		var out []string
		for _, e := range es {
			out = append(out, e.Work.Title)
		}
		return out
	}
	list, n, err := s.CoverlessEntries(ctx, u, false, Window{Limit: 10})
	if err != nil || n.Open != 2 || !slices.Equal(titlesOf(list), []string{"A Book by Hand", "Another by Hand"}) {
		t.Errorf("coverless: %v, %d, %v", titlesOf(list), n, err)
	}
	list, n, err = s.CoverlessEntries(ctx, u, false, Window{Offset: 1, Limit: 1})
	if err != nil || n.Open != 2 || len(list) != 1 || list[0].ID != another {
		t.Errorf("coverless window: %v, %d, %v", titlesOf(list), n, err)
	}

	// Once the queue has decided, a custom work is the page's again.
	if _, err := s.DB.ExecContext(ctx, `UPDATE matches SET status = 'kept_custom'`); err != nil {
		t.Fatal(err)
	}
	if _, n, err := s.CoverlessEntries(ctx, u, false, Window{Limit: 10}); err != nil || n.Open != 3 {
		t.Errorf("after the queue: %d, %v", n, err)
	}
	list, n, err = s.CoverlessEntries(ctx, other, false, Window{Limit: 10})
	if err != nil || n.Open != 1 || list[0].Work.Title != "Theirs" {
		t.Errorf("another user's coverless: %v, %d, %v", titlesOf(list), n, err)
	}
	none, n, err := s.CoverlessEntries(ctx, user(t, s, "none@example.com"), false, Window{Limit: 10})
	if err != nil || n != (HealthCount{}) || none != nil {
		t.Errorf("a user with none: %v, %d, %v", none, n, err)
	}
}

// A problem the user dismisses moves to the dismissed list, until what
// made it one changes or they show it again; dismissing one check's
// problem leaves the entry's others.
func TestHealthDismissals(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u, other := user(t, s, "dismiss@example.com"), user(t, s, "other@example.com")
	today := fuzzy.Date("2026-06-15")
	early := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Festival Cut", ReleaseDate: "2020"}))
	before := must[int64](t)(s.AddPass(ctx, u, early, PassInput{Status: "done", Started: "2019-09"}))
	again := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "festival cut"}))
	zoe := must[int64](t)(s.AddPerson(ctx, u, "Zoe"))
	zoe2 := must[int64](t)(s.AddPerson(ctx, u, "Zoë"))

	dates := func(dismissed bool) ([]int64, HealthCount) {
		t.Helper()
		list, n, err := s.OddPasses(ctx, u, today, dismissed, Window{Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for _, p := range list {
			ids = append(ids, p.PassID)
		}
		return ids, n
	}
	covers := func(dismissed bool) ([]int64, HealthCount) {
		t.Helper()
		list, n, err := s.CoverlessEntries(ctx, u, dismissed, Window{Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for _, e := range list {
			ids = append(ids, e.ID)
		}
		return ids, n
	}

	// A dismissed pass leaves the open list for the dismissed one; the
	// entry's cover is still a problem.
	about := must[[]string](t)(s.DismissHealth(ctx, u, today, HealthDates, before, 0))
	if !slices.Equal(about, []string{"Festival Cut"}) {
		t.Errorf("dismissed %v", about)
	}
	if ids, n := dates(false); ids != nil || n != (HealthCount{Dismissed: 1}) {
		t.Errorf("open dates %v, %+v", ids, n)
	}
	if ids, _ := dates(true); !slices.Equal(ids, []int64{before}) {
		t.Errorf("dismissed dates %v", ids)
	}
	if ids, n := covers(false); !slices.Equal(ids, []int64{early, again}) || n.Dismissed != 0 {
		t.Errorf("covers %v, %+v", ids, n)
	}
	// Again changes nothing: one live dismissal.
	must[[]string](t)(s.DismissHealth(ctx, u, today, HealthDates, before, 0))
	var live int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM health_dismissals WHERE deleted_at IS NULL`).Scan(&live); err != nil || live != 1 {
		t.Errorf("live dismissals %d, %v", live, err)
	}
	// Another year to blame: it's back.
	if err := s.UpdatePass(ctx, u, before, PassInput{Status: "done", Started: "2018"}); err != nil {
		t.Fatal(err)
	}
	if ids, n := dates(false); !slices.Equal(ids, []int64{before}) || n != (HealthCount{Open: 1}) {
		t.Errorf("dates after an edit %v, %+v", ids, n)
	}
	// Shown again by hand.
	must[[]string](t)(s.DismissHealth(ctx, u, today, HealthDates, before, 0))
	if about := must[[]string](t)(s.RestoreHealth(ctx, u, today, HealthDates, before, 0)); !slices.Equal(about, []string{"Festival Cut"}) {
		t.Errorf("shown again %v", about)
	}
	if ids, n := dates(false); !slices.Equal(ids, []int64{before}) || n != (HealthCount{Open: 1}) {
		t.Errorf("dates shown again %v, %+v", ids, n)
	}
	if _, err := s.RestoreHealth(ctx, u, today, HealthDates, before, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("shown again twice: %v", err)
	}

	// A cover.
	must[[]string](t)(s.DismissHealth(ctx, u, today, HealthCovers, again, 0))
	if ids, n := covers(false); !slices.Equal(ids, []int64{early}) || n != (HealthCount{Open: 1, Dismissed: 1}) {
		t.Errorf("covers %v, %+v", ids, n)
	}
	if ids, _ := covers(true); !slices.Equal(ids, []int64{again}) {
		t.Errorf("dismissed covers %v", ids)
	}

	// A pair, named in either order.
	twice := func(dismissed bool) HealthCount {
		t.Helper()
		list, n, err := s.LikelySameEntries(ctx, u, dismissed, Window{Limit: 10})
		if err != nil || len(list) != n.Of(dismissed) {
			t.Fatalf("twice %v, %+v, %v", list, n, err)
		}
		return n
	}
	if n := twice(false); n != (HealthCount{Open: 1}) {
		t.Errorf("twice %+v", n)
	}
	must[[]string](t)(s.DismissHealth(ctx, u, today, HealthTwice, again, early))
	if n := twice(true); n != (HealthCount{Dismissed: 1}) {
		t.Errorf("twice dismissed %+v", n)
	}
	// A year for the one without: no longer alike in the same way.
	if _, err := s.DB.ExecContext(ctx, `UPDATE works SET release_date = '2020' WHERE id = (SELECT work_id FROM library_entries WHERE id = ?)`, again); err != nil {
		t.Fatal(err)
	}
	if n := twice(false); n != (HealthCount{Open: 1}) {
		t.Errorf("twice after a year %+v", n)
	}
	must[[]string](t)(s.DismissHealth(ctx, u, today, HealthTwice, early, again))
	must[[]string](t)(s.RestoreHealth(ctx, u, today, HealthTwice, again, early))
	if n := twice(false); n != (HealthCount{Open: 1}) {
		t.Errorf("twice shown again %+v", n)
	}

	about = must[[]string](t)(s.DismissHealth(ctx, u, today, HealthPeople, zoe2, zoe))
	if !slices.Equal(about, []string{"Zoe", "Zoë"}) {
		t.Errorf("people dismissed %v", about)
	}
	if list, n, err := s.LikelySamePeople(ctx, u, true, Window{}); err != nil || len(list) != 1 || n != (HealthCount{Dismissed: 1}) {
		t.Errorf("people dismissed %v, %+v, %v", list, n, err)
	}
	// Alike through an alias: when the alias that links them changes,
	// though their names don't, they're listed again.
	sam, sammy := must[int64](t)(s.AddPerson(ctx, u, "Sam")), must[int64](t)(s.AddPerson(ctx, u, "Sammy"))
	check(t, s.UpdatePerson(ctx, u, sam, "Sam", "", []string{"Sammy"}))
	must[[]string](t)(s.DismissHealth(ctx, u, today, HealthPeople, sam, sammy))
	people := func() HealthCount {
		t.Helper()
		_, n, err := s.LikelySamePeople(ctx, u, false, Window{})
		check(t, err)
		return n
	}
	if n := people(); n != (HealthCount{Dismissed: 2}) {
		t.Errorf("alias pair dismissed %+v", n)
	}
	check(t, s.UpdatePerson(ctx, u, sam, "Sam", "", nil))
	check(t, s.UpdatePerson(ctx, u, sammy, "Sammy", "", []string{"Sam"}))
	if n := people(); n != (HealthCount{Open: 1, Dismissed: 1}) {
		t.Errorf("alias moved %+v", n)
	}

	// No problem there, the wrong shape or another user's: not found.
	for name, call := range map[string]func() error{
		"no problem": func() error {
			_, err := s.DismissHealth(ctx, u, today, HealthDates, must[int64](t)(s.AddPass(ctx, u, early, PassInput{Status: "done", Started: "2021"})), 0)
			return err
		},
		"one of two":       func() error { _, err := s.DismissHealth(ctx, u, today, HealthTwice, early, 0); return err },
		"two of one":       func() error { _, err := s.DismissHealth(ctx, u, today, HealthCovers, early, again); return err },
		"no check":         func() error { _, err := s.DismissHealth(ctx, u, today, "expired", early, 0); return err },
		"another user's":   func() error { _, err := s.DismissHealth(ctx, other, today, HealthCovers, early, 0); return err },
		"another's pair":   func() error { _, err := s.DismissHealth(ctx, other, today, HealthPeople, zoe, zoe2); return err },
		"restore theirs":   func() error { _, err := s.RestoreHealth(ctx, other, today, HealthCovers, again, 0); return err },
		"restore shape":    func() error { _, err := s.RestoreHealth(ctx, u, today, HealthCovers, again, early); return err },
		"restore no check": func() error { _, err := s.RestoreHealth(ctx, u, today, "expired", again, 0); return err },
	} {
		if err := call(); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
