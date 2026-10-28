package keep

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

// history builds lines and records for one work across years. Each step
// is "<year>:<status>[:<season>][:<thread>]".
func history(t *testing.T, kind string, steps ...string) ([]Line, []Extracted) {
	t.Helper()
	var lines []Line
	var recs []Extracted
	for i, s := range steps {
		var year, season int
		var status, thread string
		parts := splitColon(s)
		fmt.Sscan(parts[0], &year)
		status = parts[1]
		if len(parts) > 2 {
			fmt.Sscan(parts[2], &season)
		}
		if len(parts) > 3 {
			thread = parts[3]
		}
		ref := fmt.Sprintf("keep:%s:%d:%012d:1", kind, year, i)
		lines = append(lines, Line{Ref: ref, Kind: kind, Year: year, Index: i, Text: s})
		it := Item{Key: "show:paper-moons", Type: "show", Title: "Paper Moons", Status: status, Season: season, Thread: thread}
		recs = append(recs, Extracted{Ref: ref, Items: []Item{it}})
	}
	// The kind's latest list is 2026 in every case.
	lines = append(lines, Line{Ref: "keep:" + kind + ":2026:latest:1", Kind: kind, Year: 2026, Text: "something else"})
	recs = append(recs, Extracted{Ref: "keep:" + kind + ":2026:latest:1", Skip: "not media"})
	if probs := Check(lines, recs); len(probs) > 0 {
		t.Fatalf("bad test data: %v", probs)
	}
	return lines, recs
}

func splitColon(s string) []string {
	var out []string
	start := 0
	for i := range len(s) {
		if s[i] == ':' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// passes summarises a plan's passes as "<status> <started>-<finished> seen <years>".
func passes(p Plan) []string {
	var out []string
	for _, w := range p.Works {
		for _, ps := range w.Passes {
			var seen []int
			for _, s := range ps.Seen {
				seen = append(seen, s.Year)
			}
			s := fmt.Sprintf("%s %s-%s seen %v", ps.Status, ps.Started, ps.Finished, seen)
			if ps.Season > 0 {
				s = fmt.Sprintf("S%d %s", ps.Season, s)
			}
			if ps.Thread != "" {
				s += " " + ps.Thread
			}
			out = append(out, s)
		}
	}
	return out
}

func TestAssemblePasses(t *testing.T) {
	for _, c := range []struct {
		name  string
		steps []string
		want  []string
	}{
		{"checked once", []string{"2024:done"}, []string{"done -2024 seen [2024]"}},
		{"started then finished", []string{"2022:started", "2023:started", "2024:done"},
			[]string{"done 2022-2024 seen [2022 2023 2024]"}},
		{"listed, then finished", []string{"2021:listed", "2022:listed", "2023:done"}, []string{"done -2023 seen [2023]"}},
		// Each new list drops the tildes: plain the next year = untouched.
		{"started, then plain", []string{"2023:started", "2024:listed", "2025:listed"}, []string{"paused 2023- seen [2023]"}},
		{"started on the latest list", []string{"2025:started", "2026:started"}, []string{"in_progress 2025- seen [2025 2026]"}},
		{"resumed after a gap", []string{"2021:started", "2022:listed", "2023:started", "2024:done"},
			[]string{"done 2021-2024 seen [2021 2023 2024]"}},
		{"started, then gone from the lists", []string{"2021:started"}, []string{"paused 2021- seen [2021]"}},
		{"given up", []string{"2022:started", "2023:dropped"}, []string{"dropped 2022-2023 seen [2022 2023]"}},
		{"again after finishing", []string{"2020:done", "2023:started", "2024:done"},
			[]string{"done -2020 seen [2020]", "done 2023-2024 seen [2023 2024]"}},
		{"twice on one list", []string{"2024:listed", "2024:done"}, []string{"done -2024 seen [2024]"}},
		{"seasons apart", []string{"2023:done:1", "2024:started:2", "2026:listed:3"},
			[]string{"S1 done -2023 seen [2023]", "S2 paused 2024- seen [2024]"}},
		{"two threads", []string{"2025:started::solo", "2025:started::coop", "2026:started::coop"},
			[]string{"paused 2025- seen [2025] solo", "in_progress 2025- seen [2025 2026] coop"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			lines, recs := history(t, Watch, c.steps...)
			if got := passes(Assemble(lines, recs)); !slices.Equal(got, c.want) {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestAssembleBacklogAndDetails(t *testing.T) {
	lines, recs := history(t, Read, "2024:listed", "2025:listed")
	w := Assemble(lines, recs).Works[0]
	if !w.Backlog || w.BacklogOrder != [2]int{2025, 1} || len(w.Passes) != 0 {
		t.Errorf("backlog: %+v", w)
	}

	// Finished, then listed again a later year: a rewatch on the backlog.
	// Listed the same year it was finished, or while a pass is open: not.
	for steps, want := range map[[3]string]bool{
		{"2023:done", "2025:listed", "2026:listed"}:    true,
		{"2023:dropped", "2024:listed", "2024:listed"}: true,
		{"2024:listed", "2024:done", "2024:listed"}:    false,
		{"2023:started", "2024:listed", "2025:listed"}: false,
		{"2022:done", "2023:started", "2024:listed"}:   false,
	} {
		lines, recs := history(t, Watch, steps[:]...)
		if w := Assemble(lines, recs).Works[0]; w.Backlog != want {
			t.Errorf("%v: backlog %v", steps, w.Backlog)
		}
	}

	lines, recs = history(t, Watch, "2024:started", "2025:started", "2026:started")
	recs[0].Items[0].Companions = []string{"Sam"}
	recs[1].Items[0].Companions = []string{"Sam", "Jordan"}
	recs[1].Items[0].Notes = "slow start"
	recs[2].Items[0].Ongoing = true
	recs[2].Items[0].Notes = "slow start"
	recs[2].Items[0].Recommenders = []Rec{{Person: "Riley"}}
	recs[2].Items[0].Doubts = "which version?"
	w = Assemble(lines, recs).Works[0]
	p := w.Passes[0]
	if !slices.Equal(p.Companions, []string{"Sam", "Jordan"}) || p.Notes != "slow start" || !p.Ongoing || p.Status != "in_progress" {
		t.Errorf("pass: %+v", p)
	}
	if len(w.Recommenders) != 1 || len(w.Doubts) != 1 || w.Backlog || len(w.Refs) != 3 {
		t.Errorf("work: %+v", w)
	}

	// Ongoing but no longer started on the latest list: paused, not ongoing.
	lines, recs = history(t, Read, "2023:started", "2024:listed")
	recs[0].Items[0].Ongoing = true
	if p := Assemble(lines, recs).Works[0].Passes[0]; p.Status != "paused" || p.Ongoing {
		t.Errorf("paused ongoing: %+v", p)
	}
}

func TestAssembleExample(t *testing.T) {
	plan := Assemble(exampleLines(t), exampleExtraction(t))
	b, _ := json.MarshalIndent(plan, "", "  ")
	golden(t, "export.plan.json", append(b, '\n'))
	// Every line is accounted for.
	if len(plan.Lines) != len(exampleLines(t)) {
		t.Errorf("%d line fates", len(plan.Lines))
	}
}

func TestAssembleAnimeHints(t *testing.T) {
	lines, recs := history(t, Watch, "2023:done:1", "2024:done:2", "2025:started:3")
	recs[1].Items[0].Anime = true
	recs[1].Items[0].SeasonTitle = "The Second Arc"
	recs[2].Items[0].SeasonTitle = "Final Season"
	p := Assemble(lines, recs)
	if len(p.Works) != 1 {
		t.Fatalf("%d works", len(p.Works))
	}
	w := p.Works[0]
	if !w.Anime || w.SeasonTitles[2] != "The Second Arc" || w.SeasonTitles[3] != "Final Season" || len(w.SeasonTitles) != 2 {
		t.Errorf("anime %v, season titles %v", w.Anime, w.SeasonTitles)
	}
}
