package store

import (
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
	inProgress := must[[]Row](t)(s.InProgress(ctx, u))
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
