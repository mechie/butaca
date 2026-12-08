package store

import (
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
)

func TestRepeatMarkOnlyWithoutEarlierPass(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := must[User](t)(shared(s).EnsureUser(ctx, "alex@example.com", "Alex")).ID
	other := must[User](t)(shared(s).EnsureUser(ctx, "sam@example.com", "Sam")).ID
	movie := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	isRepeat := func(id int64) bool { return must[Pass](t)(s.Pass(ctx, u, id)).IsRepeat }

	if _, ok, err := s.PreviousPass(ctx, u, movie, 0, 0, ""); err != nil || ok {
		t.Fatalf("no passes yet: ok %v, err %v", ok, err)
	}
	// The first recorded pass keeps its mark: an earlier time that isn't logged.
	first := must[int64](t)(s.AddPass(ctx, u, movie, PassInput{Status: "done", Started: "2024-03", Finished: "2024-03", IsRepeat: true}))
	if !isRepeat(first) {
		t.Error("first pass lost its mark")
	}
	// A later pass doesn't need one: the earlier pass is recorded.
	second := must[int64](t)(s.AddPass(ctx, u, movie, PassInput{Status: "done", Started: "2026-07-19", Finished: "2026-07-19", IsRepeat: true}))
	if isRepeat(second) {
		t.Error("second pass kept a redundant mark")
	}
	prev, ok, err := s.PreviousPass(ctx, u, movie, 0, 0, "")
	if err != nil || !ok || prev.ID != second || prev.Date != fuzzy.Date("2026-07-19") {
		t.Errorf("before a new pass: %+v %v %v", prev, ok, err)
	}
	if prev, ok, _ := s.PreviousPass(ctx, u, movie, 0, second, "2026-07-19"); !ok || prev.ID != first {
		t.Errorf("before the second: %+v %v", prev, ok)
	}
	if _, ok, _ := s.PreviousPass(ctx, u, movie, 0, first, "2024-03"); ok {
		t.Error("the first pass has a previous one")
	}
	// Editing the first pass keeps its mark; one backdated before it may
	// be marked, and then the old first one's mark is the redundant one.
	check(t, s.UpdatePass(ctx, u, first, PassInput{Status: "done", Started: "2024-03", Finished: "2024-03", Score: 7, IsRepeat: true}))
	if !isRepeat(first) {
		t.Error("editing the first pass dropped its mark")
	}
	older := must[int64](t)(s.AddPass(ctx, u, movie, PassInput{Status: "done", Finished: "2019", IsRepeat: true}))
	if !isRepeat(older) {
		t.Error("a backdated first pass lost its mark")
	}
	check(t, s.UpdatePass(ctx, u, first, PassInput{Status: "done", Started: "2024-03", Finished: "2024-03", IsRepeat: true}))
	if isRepeat(first) {
		t.Error("the no-longer-first pass kept its mark")
	}

	// Shows: each season is its own sequence.
	show := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Night Ferry", Seasons: 2}))
	e := must[Entry](t)(s.Entry(ctx, u, show))
	s1, s2 := e.Seasons[0].ID, e.Seasons[1].ID
	must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: s1, Status: "done", Finished: "2025"}))
	if _, ok, _ := s.PreviousPass(ctx, u, show, s2, 0, ""); ok {
		t.Error("season 2 has a previous pass from season 1")
	}
	if p := must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: s2, Status: "done", Finished: "2026", IsRepeat: true})); !isRepeat(p) {
		t.Error("season 2's first pass lost its mark")
	}
	// A whole-show pass came before every season's later passes, but a
	// season's pass doesn't make the next whole-show one a repeat.
	whole := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Salt Lines", Seasons: 2}))
	ws := must[Entry](t)(s.Entry(ctx, u, whole)).Seasons
	before := must[int64](t)(s.AddPass(ctx, u, whole, PassInput{Status: "done", Finished: "2021"}))
	if prev, ok, _ := s.PreviousPass(ctx, u, whole, ws[1].ID, 0, ""); !ok || prev.ID != before {
		t.Errorf("before season 2 after watching the whole show: %+v %v", prev, ok)
	}
	if p := must[int64](t)(s.AddPass(ctx, u, whole, PassInput{SeasonID: ws[0].ID, Status: "done", Finished: "2025", IsRepeat: true})); isRepeat(p) {
		t.Error("a season pass after a whole-show pass kept a redundant mark")
	}
	if _, ok, _ := s.PreviousPass(ctx, u, whole, ws[0].ID, before, "2021"); ok {
		t.Error("the whole-show pass has a previous one from a later season pass")
	}

	// Other users' entries don't exist.
	if _, _, err := s.PreviousPass(ctx, other, movie, 0, 0, ""); err != ErrNotFound {
		t.Errorf("other user: %v", err)
	}
}

func TestStoredRepeatMarkAfterEarlierPassReadsUnmarked(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := must[User](t)(shared(s).EnsureUser(ctx, "alex@example.com", "Alex")).ID
	show := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Night Ferry", Seasons: 1}))
	s1 := must[Entry](t)(s.Entry(ctx, u, show)).Seasons[0].ID
	first := must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: s1, Status: "done", Finished: "2021", IsRepeat: true}))
	later := must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: s1, Status: "done", Finished: "2025"}))
	// As an import may have stored it.
	if _, err := s.DB.ExecContext(ctx, `UPDATE passes SET is_repeat = 1 WHERE id = ?`, later); err != nil {
		t.Fatal(err)
	}

	marked := map[int64]bool{}
	for _, p := range must[[]Pass](t)(s.Passes(ctx, u, show)) {
		marked[p.ID] = p.IsRepeat
	}
	if !marked[first] || marked[later] {
		t.Errorf("passes marked %v, want only %d", marked, first)
	}
	if must[Pass](t)(s.Pass(ctx, u, later)).IsRepeat {
		t.Error("the later pass reads as marked")
	}
	if !must[RateCard](t)(s.RateCard(ctx, u, "p", first)).IsRepeat {
		t.Error("the first pass's rate card lost its mark")
	}
	if must[RateCard](t)(s.RateCard(ctx, u, "p", later)).IsRepeat {
		t.Error("the later pass's rate card reads as marked")
	}
}

func TestStatusFilterShowDoneBySeasons(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := must[User](t)(shared(s).EnsureUser(ctx, "alex@example.com", "Alex")).ID
	show := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Night Ferry", Seasons: 2}))
	ss := must[Entry](t)(s.Entry(ctx, u, show)).Seasons
	must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: ss[0].ID, Status: "done", Finished: "2024"}))
	must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: ss[1].ID, Status: "done", Finished: "2025"}))
	// A rewatch given up on: its latest pass is dropped, but every season
	// is done, so the show is.
	must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: ss[0].ID, Status: "dropped", Started: "2026", Finished: "2026"}))
	for st, want := range map[string]int{"done": 1, "dropped": 0, "in_progress": 0} {
		if got := len(must[[]Row](t)(s.Library(ctx, u, Filter{Statuses: []string{st}}))); got != want {
			t.Errorf("%s: %d rows, want %d", st, got, want)
		}
	}
}
