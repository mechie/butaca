package store

import (
	"errors"
	"slices"
	"testing"
)

func TestSplitPass(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	other := user(t, s, "sam@example.com")
	show := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "The Tidewater Inn", Seasons: 3}))
	ss := must[Entry](t)(s.Entry(ctx, u, show)).Seasons
	whole := must[int64](t)(s.AddPass(ctx, u, show, PassInput{Status: "done", Started: "2021-01", Finished: "2021-03",
		Score: 8, Notes: "Over the winter.", Hours: 30, Progress: "all of it", IsRepeat: true, Companions: []string{"Sam"}}))
	row := must[Row](t)(s.Row(ctx, u, show))
	if !row.WholeShow || row.SeasonProgress() {
		t.Errorf("before: whole %v, progress %v", row.WholeShow, row.SeasonProgress())
	}
	// Season 2 was watched before, so its split pass isn't a repeat "whose
	// earlier time isn't recorded".
	must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: ss[1].ID, Status: "done", Finished: "2019"}))

	if _, err := s.SplitPass(ctx, other, whole, []int64{ss[0].ID}); !errors.Is(err, ErrNotFound) {
		t.Errorf("someone else's pass: %v", err)
	}
	if _, err := s.SplitPass(ctx, u, whole, nil); !isInvalid(err, "season") {
		t.Errorf("no seasons: %v", err)
	}
	stranger := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Night Ferry", Seasons: 1}))
	foreign := must[Entry](t)(s.Entry(ctx, u, stranger)).Seasons[0].ID
	if _, err := s.SplitPass(ctx, u, whole, []int64{ss[0].ID, foreign}); !isInvalid(err, "season") {
		t.Errorf("another show's season: %v", err)
	}

	entry := must[int64](t)(s.SplitPass(ctx, u, whole, []int64{ss[1].ID, ss[0].ID, ss[1].ID}))
	if entry != show {
		t.Errorf("entry %d, want %d", entry, show)
	}
	if _, err := s.Pass(ctx, u, whole); !errors.Is(err, ErrNotFound) {
		t.Errorf("the whole-show pass is still live: %v", err)
	}
	trash := trashOf(t, s, ctx, u)
	if !slices.ContainsFunc(trash, func(it TrashItem) bool { return it.Kind == "pass" && it.ID == whole }) {
		t.Error("the whole-show pass isn't in the Trash")
	}
	var split []Pass
	for _, p := range must[[]Pass](t)(s.Passes(ctx, u, show)) {
		if p.Finished == "2021-03" {
			split = append(split, p)
		}
	}
	if len(split) != 2 {
		t.Fatalf("split into %d passes, want 2", len(split))
	}
	if split[0].SeasonID != ss[1].ID {
		t.Errorf("season %d's pass lists first, want season 2's: added out of season order", split[0].SeasonIndex)
	}
	for _, p := range split {
		if p.Status != "done" || p.Started != "2021-01" || p.Score != 8 || p.Notes != "Over the winter." || p.Hours != 15 || p.Progress != "" {
			t.Errorf("season %d pass: %+v", p.SeasonIndex, p)
		}
		if len(p.Companions) != 1 || p.Companions[0].Name != "Sam" {
			t.Errorf("season %d companions: %+v", p.SeasonIndex, p.Companions)
		}
		if want := p.SeasonID == ss[0].ID; p.IsRepeat != want {
			t.Errorf("season %d repeat %v, want %v", p.SeasonIndex, p.IsRepeat, want)
		}
	}
	row = must[Row](t)(s.Row(ctx, u, show))
	if row.WholeShow || row.SeasonsDone != 2 || !row.SeasonProgress() {
		t.Errorf("after: whole %v, done %d", row.WholeShow, row.SeasonsDone)
	}

	// A season's pass isn't split again.
	if _, err := s.SplitPass(ctx, u, split[0].ID, []int64{ss[2].ID}); !isInvalid(err, "season") {
		t.Errorf("splitting a season's pass: %v", err)
	}
	// Restoring the whole-show pass from the Trash brings it back.
	check(t, s.Restore(ctx, u, "pass", whole))
	if _, err := s.Pass(ctx, u, whole); err != nil {
		t.Errorf("restored: %v", err)
	}
}

func TestSplitPassRepeatByWhenItStarted(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	show := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "The Tidewater Inn", Seasons: 2}))
	ss := must[Entry](t)(s.Entry(ctx, u, show)).Seasons
	whole := must[int64](t)(s.AddPass(ctx, u, show, PassInput{Status: "done", Started: "2021-01", Finished: "2021-05", IsRepeat: true}))
	// Season 1 was started between the whole show's start and its finish:
	// it comes after the split pass, which has no earlier time recorded.
	must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: ss[0].ID, Status: "done", Started: "2021-03", Finished: "2021-04"}))
	must[int64](t)(s.SplitPass(ctx, u, whole, []int64{ss[0].ID}))
	for _, p := range must[[]Pass](t)(s.Passes(ctx, u, show)) {
		if p.Started == "2021-01" && !p.IsRepeat {
			t.Errorf("split pass lost its mark: %+v", p)
		}
	}
}

func TestSplitPassRepeatWithoutAStart(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	show := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "The Tidewater Inn", Seasons: 2}))
	ss := must[Entry](t)(s.Entry(ctx, u, show)).Seasons
	whole := must[int64](t)(s.AddPass(ctx, u, show, PassInput{Status: "done", Finished: "2021-05", IsRepeat: true}))
	must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: ss[0].ID, Status: "done", Finished: "2021-03"}))
	must[int64](t)(s.SplitPass(ctx, u, whole, []int64{ss[0].ID}))
	for _, p := range must[[]Pass](t)(s.Passes(ctx, u, show)) {
		if p.Finished == "2021-05" && p.IsRepeat {
			t.Errorf("split pass kept a mark although the season was logged before: %+v", p)
		}
	}
}
