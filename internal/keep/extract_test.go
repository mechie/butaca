package keep

import (
	"os"
	"strings"
	"testing"
)

func exampleLines(t *testing.T) []Line {
	t.Helper()
	f, err := os.Open("testdata/export.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	notes, err := ReadNotes(f)
	if err != nil {
		t.Fatal(err)
	}
	return Parse(notes).Lines
}

func exampleExtraction(t *testing.T) []Extracted {
	t.Helper()
	f, err := os.Open("testdata/export.extracted.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	recs, err := ReadExtracted(f)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func TestCheckExample(t *testing.T) {
	if probs := Check(exampleLines(t), exampleExtraction(t)); len(probs) > 0 {
		t.Errorf("the example extraction has problems:\n%s", strings.Join(probs, "\n"))
	}
}

func TestReadExtractedRefusesUnknownFields(t *testing.T) {
	_, err := ReadExtracted(strings.NewReader(`{"ref":"x","items":[{"key":"movie:a","type":"movie","title":"A","statu":"done"}]}`))
	if err == nil || !strings.Contains(err.Error(), "statu") {
		t.Errorf("got %v", err)
	}
}

func TestCheckProblems(t *testing.T) {
	lines := exampleLines(t)
	for _, c := range []struct {
		name string
		edit func(recs []Extracted) []Extracted
		want string
	}{
		{"missing record", func(r []Extracted) []Extracted { return r[1:] }, "no record"},
		{"unknown ref", func(r []Extracted) []Extracted {
			return append(r, Extracted{Ref: "keep:watch:2024:000000000000:1", Skip: "summary"})
		}, "no such line"},
		{"second record", func(r []Extracted) []Extracted { return append(r, r[0]) }, "second record"},
		{"neither", func(r []Extracted) []Extracted { r[0].Items = nil; return r }, "either items or a skip"},
		{"both", func(r []Extracted) []Extracted { r[0].Skip = "summary"; return r }, "either items or a skip"},
		{"type", func(r []Extracted) []Extracted { r[0].Items[0].Type = "anime"; return r }, `type "anime"`},
		{"key type", func(r []Extracted) []Extracted { r[0].Items[0].Key = "movie:paper-moons"; return r }, "doesn't start with its type"},
		{"key slug", func(r []Extracted) []Extracted { r[0].Items[0].Key = "show:Paper Moons"; return r }, "lowercase-slug"},
		{"status", func(r []Extracted) []Extracted { r[0].Items[0].Status = "paused"; return r }, `status "paused"`},
		{"ongoing", func(r []Extracted) []Extracted { r[0].Items[0].Ongoing = true; return r }, "ongoing but"},
		{"season", func(r []Extracted) []Extracted { r[2].Items[0].Season = 1; return r }, "season 1 on a movie"},
		{"rec", func(r []Extracted) []Extracted { r[5].Items[0].Recommenders[0].Text = "a podcast"; return r }, "a person or a text"},
		{"play date", func(r []Extracted) []Extracted { r[8].Items[0].Plays[0].Date = "2024-01-10"; return r }, "isn't in the log's year"},
		{"play month", func(r []Extracted) []Extracted { r[8].Items[0].Plays[0].Date = "2025-01"; return r }, "use a day or the year"},
		{"won on coop", func(r []Extracted) []Extracted { r[8].Items[0].Plays[0].Outcome = "coop_win"; return r }, "won is for competitive"},
		{"plays on a book", func(r []Extracted) []Extracted {
			r[6].Items[0].Plays = []Play{{Date: "2025", Outcome: "coop_win"}}
			return r
		}, "plays on a book"},
		{"series index alone", func(r []Extracted) []Extracted { r[6].Items[0].SeriesIndex = 2; return r }, "series_index without a series"},
		{"link", func(r []Extracted) []Extracted { r[6].Items[0].Links = []string{"example.com/x"}; return r }, "isn't a URL"},
		{"outcome", func(r []Extracted) []Extracted { r[8].Items[0].Plays[0].Outcome = "draw"; return r }, `outcome "draw"`},
		{"season title alone", func(r []Extracted) []Extracted { r[2].Items[0].SeasonTitle = "Part 2"; return r }, "season_title without a season"},
		{"anime book", func(r []Extracted) []Extracted { r[6].Items[0].Anime = true; return r }, "anime on a book"},
		{"status on plays", func(r []Extracted) []Extracted { r[8].Items[0].Status = "done"; return r }, "has no status"},
	} {
		t.Run(c.name, func(t *testing.T) {
			probs := Check(lines, c.edit(exampleExtraction(t)))
			if !strings.Contains(strings.Join(probs, "\n"), c.want) {
				t.Errorf("want a problem with %q, got %q", c.want, probs)
			}
		})
	}
}
