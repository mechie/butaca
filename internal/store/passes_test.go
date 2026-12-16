package store

import (
	"fmt"
	"math"
	"slices"
	"strings"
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

func TestPassLimits(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))

	for _, c := range []struct {
		score int
		ok    bool
	}{{-1, false}, {0, true}, {10, true}, {11, false}} {
		_, err := s.AddPass(ctx, u, e, PassInput{Status: "done", Score: c.score})
		if (err == nil) != c.ok || (err != nil && !isInvalid(err, "score")) {
			t.Errorf("score %d: %v", c.score, err)
		}
	}

	for _, c := range []struct {
		hours float64
		ok    bool
	}{{-0.5, false}, {0, true}, {MaxHours - 1, true}, {MaxHours, false}, {math.NaN(), false}, {math.Inf(1), false}} {
		if got := ValidHours(c.hours); got != c.ok {
			t.Errorf("ValidHours(%v) = %v", c.hours, got)
		}
	}

	crowd := make([]string, MaxPeople)
	for i := range crowd {
		crowd[i] = fmt.Sprintf("Guest %d", i)
	}
	if _, err := s.AddPass(ctx, u, e, PassInput{Status: "done", Companions: crowd}); err != nil {
		t.Errorf("%d companions: %v", MaxPeople, err)
	}

	custom := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Notes"}))
	if _, err := s.UpdateEntry(ctx, u, custom, EntryEdit{Title: "Notes", Notes: strings.Repeat("é", MaxNotes)}); err != nil {
		t.Errorf("%d characters of notes: %v", MaxNotes, err)
	}
	if _, err := s.UpdateEntry(ctx, u, custom, EntryEdit{Title: "Notes", Notes: strings.Repeat("é", MaxNotes+1)}); !isInvalid(err, "notes") {
		t.Errorf("%d characters of notes: %v", MaxNotes+1, err)
	}
}

func TestPassKey(t *testing.T) {
	t.Parallel()
	if got := (&PassInput{Started: "2020-01", Finished: "2021"}).Key(); got != "2020-01" {
		t.Errorf("a pass with both: %q", got)
	}
	if got := (&PassInput{Finished: "2021"}).Key(); got != "2021" {
		t.Errorf("a pass without a start: %q", got)
	}
}

func TestPassCompanionsReplaced(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	id := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Companions: []string{"Sam", "Robin", "Kit"}}))
	names := func() []string {
		var out []string
		for _, c := range must[Pass](t)(s.Pass(ctx, u, id)).Companions {
			out = append(out, c.Name)
		}
		slices.Sort(out)
		return out
	}
	if got := names(); !slices.Equal(got, []string{"Kit", "Robin", "Sam"}) {
		t.Fatalf("companions %v", got)
	}
	check(t, s.UpdatePass(ctx, u, id, PassInput{Status: "done", Companions: []string{"Kit", "Alex", "Jo"}}))
	if got := names(); !slices.Equal(got, []string{"Alex", "Jo", "Kit"}) {
		t.Errorf("companions after the edit %v", got)
	}
}

func TestPassValidation(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Lantern Drift"}))
	if _, err := s.AddPass(ctx, u, e, PassInput{Status: "done", Completion: "most of it"}); !isInvalid(err, "completion") {
		t.Errorf("completion: %v", err)
	}
	if _, err := s.AddPass(ctx, u, e, PassInput{Status: "done", Hours: -1}); !isInvalid(err, "hours") {
		t.Errorf("hours: %v", err)
	}
	// Ongoing only makes sense while in progress.
	p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Ongoing: true, Finished: "2026"}))
	if got := must[Pass](t)(s.Pass(ctx, u, p)); got.Ongoing {
		t.Errorf("a finished pass kept ongoing: %+v", got)
	}
	q := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "in_progress", Ongoing: true, Started: "2026"}))
	if got := must[Pass](t)(s.Pass(ctx, u, q)); !got.Ongoing {
		t.Errorf("an in-progress pass lost ongoing: %+v", got)
	}
}
