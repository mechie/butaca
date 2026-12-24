package demo

import (
	"encoding/json"
	"testing"
	"time"
)

func TestIGDBGameDates(t *testing.T) {
	t.Parallel()
	for released, want := range map[string]struct {
		day    string
		format int
	}{"2024-05-17": {"2024-05-17", 0}, "2031": {"2031-12-31", 2}} {
		b, err := json.Marshal(igdbGame{ID: 1, Name: "Paper Comet", Released: released}.work().Metadata)
		if err != nil {
			t.Fatal(err)
		}
		var games []struct {
			First int64 `json:"first_release_date"`
			Dates []struct {
				Date   int64 `json:"date"`
				Format int   `json:"date_format"`
			} `json:"release_dates"`
		}
		if err := json.Unmarshal(b, &games); err != nil || len(games) != 1 || len(games[0].Dates) != 1 {
			t.Fatalf("%s: %s, %v", released, b, err)
		}
		g := games[0]
		if day := time.Unix(g.First, 0).UTC().Format(time.DateOnly); day != want.day || g.Dates[0].Date != g.First || g.Dates[0].Format != want.format {
			t.Errorf("%s: out %s, %+v", released, day, g.Dates[0])
		}
	}
}
