package web

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/mechie/butaca/internal/store"
)

// Thresholds below which a score stat says there aren't enough scores
// yet instead of showing numbers that would mislead, and how much of a
// list a section shows.
const (
	minSpreadScores    = 10 // scored items for the score spread
	minRecommendScored = 3  // scored picks for a recommender's average
	statsListLimit     = 5  // people and games in a year's review
	stalledShown       = 4  // stalled passes before "All N"
	topPerType         = 1  // covers in a type's best of the year
)

// segment is one type's part of a year's stacked bar, in the bar's
// 0–100 viewBox units.
type segment struct {
	Type string
	N    int
	X, W float64
}

type yearBar struct {
	store.YearVolume
	Segments []segment
	W        float64 // the whole bar, relative to the busiest year
}

// yearBars lays out one stacked bar per year, scaled to the busiest one.
func yearBars(years []store.YearVolume) []yearBar {
	most := 0
	for _, y := range years {
		most = max(most, y.Total)
	}
	var out []yearBar
	for _, y := range years {
		b := yearBar{YearVolume: y}
		x := 0.0
		for _, t := range y.Types {
			w := 100 * float64(t.Count) / float64(most)
			b.Segments = append(b.Segments, segment{Type: t.Type, N: t.Count, X: x, W: w})
			x += w
		}
		b.W = x
		out = append(out, b)
	}
	return out
}

// column is one score's column in the spread chart: a 300×120 viewBox
// with 10 columns of 24 on a baseline at y = 100.
type column struct {
	Score, N int
	X, Y, H  float64
}

func spreadColumns(counts [10]int) []column {
	most := 0
	for _, n := range counts {
		most = max(most, n)
	}
	var out []column
	for i, n := range counts {
		c := column{Score: i + 1, N: n, X: 3 + float64(i)*30}
		if most > 0 && n > 0 {
			c.H = max(1, 80*float64(n)/float64(most))
		}
		c.Y = 100 - c.H
		out = append(out, c)
	}
	return out
}

// presentTypes lists the types that appear in any year, in order.
func presentTypes(years []store.YearVolume) []string {
	seen := map[string]bool{}
	for _, y := range years {
		for _, t := range y.Types {
			seen[t.Type] = true
		}
	}
	var out []string
	for _, t := range store.WorkTypes {
		if seen[t] {
			out = append(out, t)
		}
	}
	return out
}

// statsSwitch is the switch at the top of Stats: a year (Year, 0 on All
// time), with the years to pick from, newest first.
type statsSwitch struct {
	Year  int
	Shown int // the year on the switch: Year, or this year on All time
	Years []int
}

func newStatsSwitch(vol store.Volume, year, today int) statsSwitch {
	sw := statsSwitch{Year: year, Shown: cmp.Or(year, today)}
	for _, y := range vol.Years {
		sw.Years = append(sw.Years, y.Year)
	}
	for _, y := range []int{today, sw.Shown} {
		if !slices.Contains(sw.Years, y) {
			sw.Years = append(sw.Years, y)
		}
	}
	slices.SortFunc(sw.Years, func(a, b int) int { return cmp.Compare(b, a) })
	return sw
}

// statsAllData is Stats over all time. Today is the current year.
type statsAllData struct {
	Switch              statsSwitch
	Today               int
	Volume              store.Volume
	YearBars            []yearBar
	VolumeTypes         []string
	FirstYear, LastYear int
	Recommenders        []store.Recommender
	RecommendMax        int
	RecommendAverages   bool
	MinRecommendScored  int
	Stalled             []store.StalledPass
	StalledAll          int
}

// statsAll is Stats over all time: totals, each year by type, how
// recommendations went, and what has stalled.
func (s *server) statsAll(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	vol, err := s.store.Volume(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	recs, err := s.store.Recommenders(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	today := s.today(r).Year()
	stalled, err := s.store.Stalled(ctx, u, today-store.StalledYears)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	recMax, recAverages := 0, false
	for _, rec := range recs {
		recMax = max(recMax, rec.Recommended)
		recAverages = recAverages || rec.Scored >= minRecommendScored
	}
	stalledAll := len(stalled)
	if r.URL.Query().Get("stalled") != "all" && len(stalled) > stalledShown {
		stalled = stalled[:stalledShown]
	}
	var firstYear, lastYear int
	if n := len(vol.Years); n > 0 {
		firstYear, lastYear = vol.Years[n-1].Year, vol.Years[0].Year
	}

	s.render(w, r, http.StatusOK, "stats_all", "stats", "stats.title", statsAllData{
		Switch: newStatsSwitch(vol, 0, today), Today: today,
		Volume: vol, YearBars: yearBars(vol.Years), VolumeTypes: presentTypes(vol.Years),
		FirstYear: firstYear, LastYear: lastYear,
		Recommenders: recs, RecommendMax: recMax, RecommendAverages: recAverages, MinRecommendScored: minRecommendScored,
		Stalled: stalled, StalledAll: stalledAll,
	})
}

// topItems is a type's best of a year: its ranking's top, else its best
// scored items; no rows when it has neither.
type topItems struct {
	Type   string
	Ranked bool
	Rows   []store.Row
}

// yearTop picks up to topPerType items for each of types from a year's
// rows (sorted by type, best score first), using the year's ranking
// where the type has one.
func yearTop(rows []store.Row, ranks map[int64]int, types []string) []topItems {
	groups := groupRows(rows, true, nil, 0)
	var out []topItems
	for _, typ := range types {
		t := topItems{Type: typ}
		i := slices.IndexFunc(groups, func(g rowGroup) bool { return g.Type == typ })
		if i < 0 {
			out = append(out, t)
			continue
		}
		var ranked []store.Row
		for _, r := range groups[i].Rows {
			if _, ok := ranks[r.EntryID]; ok {
				ranked = append(ranked, r)
			}
		}
		if len(ranked) > 0 {
			sortByRank([]rowGroup{{Rows: ranked}}, ranks)
			t.Ranked, t.Rows = true, ranked
		} else {
			for _, r := range groups[i].Rows {
				if r.Score != 0 {
					t.Rows = append(t.Rows, r)
				}
			}
		}
		if len(t.Rows) > topPerType {
			t.Rows = t.Rows[:topPerType]
		}
		out = append(out, t)
	}
	return out
}

// statsYearData is a year in review: how much, of what (ByType), the
// best of each type (Top, with Ranks for the ranked), with whom, how
// often again (Share), board games, and the spread of scores.
type statsYearData struct {
	Switch                      statsSwitch
	Year                        int
	SoFar                       bool // the year isn't over
	Total, TotalDelta, DeltaAbs int
	ChangeYear                  int // the year TotalDelta is from; 0 for none
	ByType                      []store.TypeCount
	MaxType                     int
	Top                         []topItems
	HasTop                      bool
	Ranks                       map[int64]int
	Companions                  []store.Companion
	NewPeople                   []store.PersonRef
	Share                       store.RepeatShare
	Games                       store.BoardGames
	GamesTop                    []store.GamePlays
	Won, Decided                int
	Finished, Scored            int
	Spread                      []column
	SpreadN, MinSpread          int
}

// statsYear is a year in review: /stats is this year's.
func (s *server) statsYear(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	today := s.today(r).Year()
	year := today
	if r.PathValue("year") != "" {
		y, ok := pathYear(r)
		if !ok {
			s.notFound(w, r)
			return
		}
		year = y
	}
	vol, err := s.store.Volume(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	this, before := vol.Year(year), vol.Year(year-1)
	byType := slices.Clone(this.Types)
	slices.SortStableFunc(byType, func(a, b store.TypeCount) int { return cmp.Compare(b.Count, a.Count) })
	types := make([]string, len(byType))
	for i, t := range byType {
		types[i] = t.Type
	}
	rows, err := s.store.Year(ctx, u, year)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ranks, err := s.store.YearRanks(ctx, u, year)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	companions, err := s.store.Companions(ctx, u, "", year, statsListLimit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	newPeople, err := s.store.NewPeople(ctx, u, year)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	repeatYears, _, err := s.store.RepeatShares(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	share := store.RepeatShare{Year: year}
	for _, y := range repeatYears {
		if y.Year == year {
			share = y
		}
	}
	games, err := s.store.BoardGames(ctx, u, year)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	coverage, err := s.store.ScoreCoverage(ctx, u, year)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	spread, spreadN, err := s.store.ScoreSpread(ctx, u, year)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var finished, scored int
	for _, c := range coverage {
		finished += c.Finished
		scored += c.Scored
	}
	gamesTop := games.Games
	if len(gamesTop) > statsListLimit {
		gamesTop = gamesTop[:statsListLimit]
	}
	maxType := 0
	if len(byType) > 0 {
		maxType = byType[0].Count
	}
	top := yearTop(rows, ranks, types)
	hasTop := slices.ContainsFunc(top, func(t topItems) bool { return len(t.Rows) > 0 })
	delta, changeYear := this.Total-before.Total, 0
	if before.Total > 0 {
		changeYear = year - 1
	}
	s.render(w, r, http.StatusOK, "stats_year", "stats", "stats.title", statsYearData{
		Switch: newStatsSwitch(vol, year, today), Year: year, SoFar: year == today,
		Total: this.Total, TotalDelta: delta, DeltaAbs: max(delta, -delta), ChangeYear: changeYear,
		ByType: byType, MaxType: maxType, Top: top, HasTop: hasTop, Ranks: ranks,
		Companions: companions.People, NewPeople: newPeople,
		Share: share,
		Games: games, GamesTop: gamesTop,
		Won: games.Competitive.Wins + games.Coop.Wins, Decided: games.Competitive.Decided + games.Coop.Decided,
		Finished: finished, Scored: scored,
		Spread: spreadColumns(spread), SpreadN: spreadN, MinSpread: minSpreadScores,
	})
}
