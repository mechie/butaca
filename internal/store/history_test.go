package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestDiff(t *testing.T) {
	t.Parallel()
	changed := func(fs []FieldChange) []string {
		var out []string
		for _, f := range fs {
			out = append(out, f.Field+":"+f.Before+">"+f.After)
		}
		return out
	}
	for _, c := range []struct {
		name          string
		before, after string
		want          []string
	}{
		{"update", `{"id":1,"status":"in_progress","score":null,"work_id":4,"created_at":"x","added_at":"y"}`,
			`{"id":1,"status":"done","score":8,"work_id":5,"created_at":"x2","added_at":"y2"}`,
			[]string{"score:>8", "status:in_progress>done"}},
		{"unchanged", `{"status":"done"}`, `{"status":"done"}`, nil},
		{"insert skips blanks", `null`, `{"id":1,"notes":null,"status":"done","title":"","pass_id":3}`, []string{"status:>done"}},
		{"update to blank is shown", `{"notes":"hi"}`, `{"notes":""}`, []string{"notes:hi>"}},
		{"delete", `{"id":1,"notes":"hi","entry_id":2}`, `null`, []string{"notes:hi>"}},
		{"row references", `{"merged_into":null,"created_by":1,"tag_id":2,"idx":1}`, `{"merged_into":3,"created_by":2,"tag_id":4,"idx":2}`, []string{"idx:1>2"}},
	} {
		if got := changed(diff(c.before, c.after)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestIsRowRef(t *testing.T) {
	t.Parallel()
	for col, want := range map[string]bool{
		"id": true, "work_id": true, "entry_id": true, "merged_into": true, "created_by": true,
		"identity": false, "valid": false, "id_x": false, "idx": false, "status": false, "merged": false, "created": false,
	} {
		if got := isRowRef(col); got != want {
			t.Errorf("isRowRef(%q) = %v", col, got)
		}
	}
}

func TestHistoryNamesMoves(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	show := func(id int, name string) CatalogWork {
		w := CatalogWork{Type: "show", Title: name, Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id}}
		for n := 1; n <= 2; n++ {
			w.Seasons = append(w.Seasons, CatalogSeason{Number: n, Title: name + " S" + string(rune('0'+n))})
		}
		return w
	}
	a := must[Added](t)(s.AddFromCatalog(ctx, u, show(400, "Paper Moons"), false))
	p := must[int64](t)(s.AddPass(ctx, u, a.EntryID, PassInput{Status: "in_progress"}))
	in := must[Pass](t)(s.Pass(ctx, u, p)).Input()

	moved := func(table string) []Change {
		var out []Change
		for _, c := range must[[]Change](t)(s.History(ctx, u, a.EntryID)) {
			if c.Table == table && c.Op == "update" {
				out = append(out, c)
			}
		}
		return out
	}
	fieldOf := func(c Change, field string) (FieldChange, bool) {
		for _, f := range c.Fields {
			if f.Field == field {
				return f, true
			}
		}
		return FieldChange{}, false
	}

	in.SeasonID = a.Seasons[0]
	check(t, s.UpdatePass(ctx, u, p, in))
	in.SeasonID = a.Seasons[1]
	check(t, s.UpdatePass(ctx, u, p, in))
	got := moved("passes")
	if len(got) != 2 {
		t.Fatalf("pass updates %+v", got)
	}
	if f, ok := fieldOf(got[0], "season_work_id"); !ok || f.Before != "Paper Moons S1" || f.After != "Paper Moons S2" || !got[0].Undoable {
		t.Errorf("season to season: %+v undoable %v", f, got[0].Undoable)
	}
	if f, ok := fieldOf(got[1], "season_work_id"); !ok || f.Before != "" || f.After != "Paper Moons S1" || !got[1].Undoable {
		t.Errorf("whole show to a season: %+v undoable %v", f, got[1].Undoable)
	}
	if _, ok := fieldOf(got[0], "id"); ok {
		t.Error("the row ID is shown as a field")
	}

	res := must[Rematched](t)(s.RematchEntry(ctx, u, a.EntryID, show(402, "Paper Stars")))
	if res.Merged {
		t.Fatalf("merged %+v", res)
	}
	entry := moved("library_entries")
	if len(entry) != 1 {
		t.Fatalf("entry updates %+v", entry)
	}
	if f, ok := fieldOf(entry[0], "work_id"); !ok || f.Before != "Paper Moons" || f.After != "Paper Stars" || entry[0].Undoable {
		t.Errorf("rematch: %+v undoable %v", f, entry[0].Undoable)
	}
	if got := moved("passes"); len(got) != 3 {
		t.Fatalf("pass updates after rematch %+v", got)
	} else if f, ok := fieldOf(got[0], "season_work_id"); !ok || f.Before != "Paper Moons S2" || f.After != "Paper Stars S2" || got[0].Undoable {
		t.Errorf("season onto another show's: %+v undoable %v", f, got[0].Undoable)
	}
}

// The history marks a change that a later one rewrote, whose Undo would
// be refused, and only those.
func TestHistorySuperseded(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Started: "2025-03", Score: 7}))
	check(t, s.UpdatePass(ctx, u, p, PassInput{Status: "done", Started: "2025-03", Score: 9}))
	check(t, s.UpdatePass(ctx, u, p, PassInput{Status: "done", Started: "2025-03", Score: 9, Notes: "again"}))
	check(t, s.UpdatePass(ctx, u, p, PassInput{Status: "done", Started: "2025-03", Score: 5, Notes: "again"}))
	check(t, s.AddTag(ctx, u, e, "cosy"))
	tag := must[[]Tag](t)(s.EntryTags(ctx, u, e))[0].ID
	check(t, s.RemoveTag(ctx, u, e, tag))
	check(t, s.AddTag(ctx, u, e, "cosy"))

	var got []string
	for _, c := range slices.Backward(must[[]Change](t)(s.History(ctx, u, e))) {
		if c.Undoable {
			got = append(got, fmt.Sprintf("%s %s %v", c.Table, c.Op, c.Superseded))
		}
	}
	want := []string{
		"passes insert false",     // the pass is still there
		"passes update true",      // its score changed again
		"passes update false",     // the notes didn't
		"passes update false",     // the newest
		"entry_tags insert false", // the tag is on again
		"entry_tags delete true",  // so it can't be put back
		"entry_tags insert false",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A recommendation put in the Trash, its recommender named again since:
// undoing the trash would list them twice, so the history page offers no
// Undo on it and an undo is refused.
func TestUndoRecommendationNamedAgain(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	entry := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Harbor Lights"}))
	check(t, s.AddRecommendation(ctx, u, entry, "Sam", "", "", ""))
	var rec int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT id FROM recommendations`).Scan(&rec))
	check(t, s.TrashRecommendation(ctx, u, rec))
	check(t, s.AddRecommendation(ctx, u, entry, "Sam", "", "", ""))
	// A pass trashed, its ID the recommendation's: only recommenders are named again.
	pass := must[int64](t)(s.AddPass(ctx, u, entry, PassInput{Status: "done", Started: "2025"}))
	check(t, s.TrashPass(ctx, u, pass))
	for _, c := range must[[]Change](t)(s.History(ctx, u, entry)) {
		if c.Table == "passes" && c.Op == "delete" && (pass != rec || c.Superseded) {
			t.Errorf("pass %d, recommendation %d: superseded %v", pass, rec, c.Superseded)
		}
		if c.Table != "recommendations" || c.Op != "delete" {
			continue
		}
		err := s.UndoChange(ctx, u, entry, c.ID)
		var verr *ValidationError
		if !c.Superseded || !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
			t.Errorf("superseded %v, undo %v", c.Superseded, err)
		}
	}
}
