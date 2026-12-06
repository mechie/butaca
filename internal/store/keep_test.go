package store

import (
	"database/sql"
	"maps"
	"os"
	"slices"
	"testing"

	"github.com/mechie/butaca/internal/keep"
)

func examplePlan(t *testing.T) keep.Plan {
	t.Helper()
	f, err := os.Open("../keep/testdata/export.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	notes, err := keep.ReadNotes(f)
	if err != nil {
		t.Fatal(err)
	}
	lines := keep.Parse(notes).Lines
	g, err := os.Open("../keep/testdata/export.extracted.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	recs, err := keep.ReadExtracted(g)
	if err != nil {
		t.Fatal(err)
	}
	if probs := keep.Check(lines, recs); len(probs) > 0 {
		t.Fatal(probs)
	}
	return keep.Assemble(lines, recs)
}

func TestImportKeep(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	plan := examplePlan(t)
	for i := range plan.Works {
		if plan.Works[i].Type == "book" {
			plan.Works[i].Series = "Orbit books"
		}
	}
	aliases := map[string][]string{"crew": {"Sam", "Jordan"}}

	// A dry run writes nothing.
	dry := must[KeepReport](t)(s.ImportKeep(ctx, u, plan, aliases, true))
	if dry.NewWorks != 6 || dry.NewPasses != 5 {
		t.Errorf("dry run %+v", dry)
	}
	if got := must[[]Row](t)(s.Library(ctx, u, Filter{})); len(got) != 0 {
		t.Fatalf("dry run wrote %d entries", len(got))
	}

	rep := must[KeepReport](t)(s.ImportKeep(ctx, u, plan, aliases, false))
	if rep.NewWorks != 6 || rep.NewPasses != 5 || rep.NewActivity != 5 || rep.NewPlays != 2 || rep.NewRecs != 1 ||
		rep.Lines != 10 || rep.SkippedLines != 2 || rep.NewPeople != 2 {
		t.Errorf("report %+v", rep)
	}
	if got := titles(must[[]Row](t)(s.Library(ctx, u, Filter{Sort: "title"}))); !slices.Equal(got,
		[]string{"Harbor Lights", "Iron Garden", "Northbound", "Paper Moons", "Salt and Static", "The Long Orbit"}) {
		t.Errorf("library %v", got)
	}
	// Northbound: done in 2024 with Sam; Iron Garden still going, ongoing.
	if got := titles(must[[]Row](t)(s.Library(ctx, u, Filter{YearFrom: 2024, YearTo: 2024, Sort: "title"}))); !slices.Equal(got,
		[]string{"Iron Garden", "Northbound", "Paper Moons"}) {
		t.Errorf("2024 %v", got)
	}
	inProgress := must[[]Row](t)(s.InProgress(ctx, u, ""))
	if len(inProgress) != 2 || !slices.ContainsFunc(inProgress, func(r Row) bool { return r.Title == "Iron Garden" && r.Ongoing }) {
		t.Errorf("in progress %+v", inProgress)
	}
	// The "crew" alias names both people; the win was recorded.
	people := must[[]PersonSummary](t)(s.People(ctx, u))
	if len(people) != 2 {
		t.Errorf("people %+v", people)
	}
	stats := must[map[int64]PlayStats](t)(s.YearPlays(ctx, u, 2025))
	for _, st := range stats {
		if st.Plays != 2 || st.Wins != 1 {
			t.Errorf("plays %+v", st)
		}
	}

	// Series become collections.
	if cs := must[[]Collection](t)(s.Collections(ctx, u)); len(cs) != 1 || cs[0].Name != "Orbit books" || cs[0].Total != 2 || cs[0].Done != 1 {
		t.Errorf("collections %+v", cs)
	}
	// Again: nothing new.
	again := must[KeepReport](t)(s.ImportKeep(ctx, u, plan, aliases, false))
	if again.NewWorks+again.NewPasses+again.NewActivity+again.NewPlays+again.NewRecs+again.NewPeople+again.Backlog != 0 {
		t.Errorf("second run added %+v", again)
	}
	// A plan without a work reports it as gone, and leaves it.
	smaller := plan
	smaller.Works = plan.Works[1:]
	if gone := must[KeepReport](t)(s.ImportKeep(ctx, u, smaller, nil, true)).Gone; !slices.Equal(gone, []string{plan.Works[0].Key}) {
		t.Errorf("gone %v", gone)
	}

	// Rollback trashes the imported entries; another user's are untouched.
	other := user(t, s, "robin@example.com")
	must[KeepReport](t)(s.ImportKeep(ctx, other, plan, nil, false))
	if n := must[int](t)(s.RollbackKeep(ctx, u)); n != 6 {
		t.Errorf("rolled back %d", n)
	}
	if got := must[[]Row](t)(s.Library(ctx, u, Filter{})); len(got) != 0 {
		t.Errorf("after rollback %d entries", len(got))
	}
	if got := must[[]Row](t)(s.Library(ctx, other, Filter{})); len(got) != 6 {
		t.Errorf("other user's library %d", len(got))
	}
	// After a rollback, importing again starts fresh.
	if rep := must[KeepReport](t)(s.ImportKeep(ctx, u, plan, aliases, false)); rep.NewWorks != 6 {
		t.Errorf("re-import %+v", rep)
	}
}

func TestImportKeepRepeatOnlyWithoutEarlierPass(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	// Lists mark the latest rewatch, and the plan isn't in date order.
	plan := keep.Plan{Works: []keep.PlanWork{{Key: "show:harbor lights", Type: "show", Title: "Harbor Lights", Seasons: 2,
		Passes: []keep.PlanPass{
			{Season: 1, Status: "done", Repeat: true, Finished: "2025", Ref: "keep:2025:a"},
			{Season: 1, Status: "done", Repeat: true, Finished: "2021", Ref: "keep:2021:a"},
			{Season: 1, Status: "done", Finished: "2022", Ref: "keep:2022:a"},
			{Season: 2, Status: "done", Repeat: true, Finished: "2025", Ref: "keep:2025:b"},
		}}}}
	must[KeepReport](t)(s.ImportKeep(ctx, u, plan, nil, false))
	got := map[string]bool{}
	rows := must[*sql.Rows](t)(s.DB.QueryContext(ctx, `SELECT source_ref, is_repeat FROM passes`))
	defer rows.Close()
	for rows.Next() {
		var ref string
		var repeat bool
		check(t, rows.Scan(&ref, &repeat))
		got[ref] = repeat
	}
	check(t, rows.Err())
	want := map[string]bool{"keep:2021:a#1": true, "keep:2022:a#1": false, "keep:2025:a#1": false, "keep:2025:b#2": true}
	if !maps.Equal(got, want) {
		t.Errorf("is_repeat %v, want %v", got, want)
	}
}

func TestReconcileKeep(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	plan := examplePlan(t)
	fates := func(rs []LineResult) map[string]int {
		out := map[string]int{}
		for _, r := range rs {
			out[r.Fate]++
		}
		return out
	}
	byRef := func(rs []LineResult, ref string) LineResult {
		for _, r := range rs {
			if r.Ref == ref {
				return r
			}
		}
		t.Fatalf("no result for %s", ref)
		return LineResult{}
	}
	const northbound = "keep:watch:2024:7294c22aa6b1:1"

	// Before the import, every line that describes something fails.
	before := must[[]LineResult](t)(s.ReconcileKeep(ctx, alex, plan))
	if got := fates(before); got[LineFailed] != 8 || got[LineSkipped] != 2 || len(before) != 10 {
		t.Errorf("before %v", got)
	}
	if r := byRef(before, northbound); len(r.Works) != 1 || !slices.Equal(r.Works[0].Missing, []string{"not in the library"}) {
		t.Errorf("before %+v", r)
	}

	// A dry run reports what the import would do; the real one the same.
	dry := must[KeepReport](t)(s.ImportKeep(ctx, alex, plan, nil, true))
	if got := fates(dry.Reconciled); got[LineImported] != 8 || got[LineSkipped] != 2 {
		t.Errorf("dry run %v", got)
	}
	rep := must[KeepReport](t)(s.ImportKeep(ctx, alex, plan, nil, false))
	if got := fates(rep.Reconciled); got[LineImported] != 8 || got[LineSkipped] != 2 {
		t.Errorf("import %v", got)
	}
	if r := byRef(rep.Reconciled, northbound); r.Works[0].Title != "Northbound" || !r.Works[0].Custom ||
		r.Works[0].Passes != 1 || r.Works[0].Activity != 1 || len(r.Works[0].Missing) != 0 {
		t.Errorf("northbound %+v", r)
	}
	if r := byRef(rep.Reconciled, "keep:watch:2024:7294c22aa6b1:2"); r.Fate != LineSkipped || r.Reason != "duplicate" {
		t.Errorf("duplicate line %+v", r)
	}

	// A pass in the Trash fails its line.
	_, err := s.DB.ExecContext(ctx, `UPDATE passes SET deleted_at = '2026-01-01T00:00:00Z' WHERE source_ref = ?`, northbound+"#0")
	check(t, err)
	if r := byRef(must[[]LineResult](t)(s.ReconcileKeep(ctx, alex, plan)), northbound); r.Fate != LineFailed ||
		!slices.Equal(r.Works[0].Missing, []string{"pass in the Trash"}) {
		t.Errorf("trashed pass %+v", r)
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE passes SET deleted_at = NULL WHERE source_ref = ?`, northbound+"#0")
	check(t, err)

	// Alex already had the provider work: accepting the match merges the
	// imported entry into it, and its line is merged.
	had := must[Added](t)(s.AddFromCatalog(ctx, alex, CatalogWork{Type: "movie", Title: "Northbound (2024)", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 101}}, false))
	var nb Match
	for _, q := range must[[]QueuedMatch](t)(s.QueueImportMatches(ctx, alex)) {
		if m := must[Match](t)(s.Match(ctx, alex, q.ID)); m.Title == "Northbound" {
			nb = m
		}
	}
	if res := must[AcceptResult](t)(s.AcceptMatch(ctx, alex, nb.ID, CatalogWork{Type: "movie", Title: "Northbound (2024)",
		Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 101}}, "user", 1)); !res.Merged || res.EntryID != had.EntryID {
		t.Fatalf("accept %+v", res)
	}
	after := must[[]LineResult](t)(s.ReconcileKeep(ctx, alex, plan))
	if r := byRef(after, northbound); r.Fate != LineMerged || r.Works[0].Title != "Northbound (2024)" || r.Works[0].Custom ||
		!r.Works[0].Merged || r.Works[0].Passes != 1 {
		t.Errorf("merged %+v", r)
	}
	// Importing again follows the merge instead of making the entry anew.
	again := must[KeepReport](t)(s.ImportKeep(ctx, alex, plan, nil, false))
	if again.NewWorks+again.NewPasses+again.NewActivity != 0 {
		t.Errorf("re-import after a merge added %+v", again)
	}
	if got := fates(again.Reconciled); got[LineImported] != 7 || got[LineMerged] != 1 {
		t.Errorf("after re-import %v", got)
	}

	// After a rollback, every line fails again.
	must[int](t)(s.RollbackKeep(ctx, alex))
	if got := fates(must[[]LineResult](t)(s.ReconcileKeep(ctx, alex, plan))); got[LineFailed] != 7 {
		t.Errorf("after rollback %v", got)
	}
}
