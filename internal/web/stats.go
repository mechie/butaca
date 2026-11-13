package web

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"

	"github.com/mechie/butaca/internal/store"
)

// Thresholds below which a score stat says there aren't enough scores
// yet instead of showing numbers that would mislead.
const (
	minSpreadScores    = 10 // scored items for the score spread
	minRecommendScored = 3  // scored picks for a recommender's average
	statsListLimit     = 10 // rows in a top-N list
	stalledLimit       = 20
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

// companionType reads the companions filter ("with"); "" is every type.
func companionType(q url.Values) string {
	if t := q.Get("with"); inList(t, store.WorkTypes) {
		return t
	}
	return ""
}

func (s *server) stats(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	with := companionType(r.URL.Query())
	vol, err := s.store.Volume(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	companions, err := s.store.Companions(ctx, u, with, 0, statsListLimit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	recs, err := s.store.Recommenders(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	repeatYears, repeatAll, err := s.store.RepeatShares(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	repeated, err := s.store.MostRepeated(ctx, u, 0, statsListLimit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	games, err := s.store.BoardGames(ctx, u, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	coverage, err := s.store.ScoreCoverage(ctx, u, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	spread, scored, err := s.store.ScoreSpread(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	backlog, err := s.store.BacklogCounts(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	stalledBefore := s.today(r).Year() - store.StalledYears
	stalled, err := s.store.Stalled(ctx, u, stalledBefore)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	recMax, recAverages := 0, false
	for _, rec := range recs {
		recMax = max(recMax, rec.Recommended)
		recAverages = recAverages || rec.Scored >= minRecommendScored
	}
	lifeMax := 0
	for _, t := range vol.Lifetime {
		lifeMax = max(lifeMax, t.Count)
	}
	backlogMax := 0
	for _, t := range backlog {
		backlogMax = max(backlogMax, t.Count)
	}
	playMax := 0
	for _, y := range games.Years {
		playMax = max(playMax, y.Plays)
	}
	gamesTop := games.Games
	if len(gamesTop) > statsListLimit {
		gamesTop = gamesTop[:statsListLimit]
	}
	stalledAll := len(stalled)
	if len(stalled) > stalledLimit {
		stalled = stalled[:stalledLimit]
	}
	var firstYear, lastYear int
	if n := len(vol.Years); n > 0 {
		firstYear, lastYear = vol.Years[n-1].Year, vol.Years[0].Year
	}

	s.render(w, r, http.StatusOK, "stats", "stats", "stats.title", map[string]any{
		"Volume": vol, "YearBars": yearBars(vol.Years), "VolumeTypes": presentTypes(vol.Years), "LifetimeMax": lifeMax,
		"FirstYear": firstYear, "LastYear": lastYear,
		"Companions": companions, "With": with,
		"Recommenders": recs, "RecommendMax": recMax, "RecommendAverages": recAverages, "MinRecommendScored": minRecommendScored,
		"RepeatYears": repeatYears, "RepeatAll": repeatAll, "Repeated": repeated,
		"Games": games, "GamesTop": gamesTop, "PlayMax": playMax,
		"Coverage": coverage, "Spread": spreadColumns(spread), "Scored": scored, "MinSpread": minSpreadScores,
		"Backlog": backlog, "BacklogMax": backlogMax,
		"Stalled": stalled, "StalledAll": stalledAll, "StalledBefore": stalledBefore,
	})
}

// typeChange is a type's count in a year and the year before.
type typeChange struct {
	Type   string
	N      int
	Before int
	Shows  int
}

// Delta is the change from the year before.
func (c typeChange) Delta() int { return c.N - c.Before }

// topItems is a type's best of a year: its ranking's top, else its best
// scored items.
type topItems struct {
	Type   string
	Ranked bool
	Rows   []store.Row
}

const topPerType = 3

// yearTop picks up to topPerType items per type from a year's rows
// (sorted by type, best score first), using the year's ranking where the
// type has one.
func yearTop(rows []store.Row, ranks map[int64]int) []topItems {
	var out []topItems
	for _, g := range groupByType(rows) {
		t := topItems{Type: g.Type}
		var ranked []store.Row
		for _, r := range g.Rows {
			if _, ok := ranks[r.EntryID]; ok {
				ranked = append(ranked, r)
			}
		}
		if len(ranked) > 0 {
			sortByRank([]group{{Rows: ranked}}, ranks)
			t.Ranked, t.Rows = true, ranked
		} else {
			for _, r := range g.Rows {
				if r.Score != 0 {
					t.Rows = append(t.Rows, r)
				}
			}
		}
		if len(t.Rows) > topPerType {
			t.Rows = t.Rows[:topPerType]
		}
		if len(t.Rows) > 0 {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b topItems) int {
		return cmp.Compare(slices.Index(store.WorkTypes, a.Type), slices.Index(store.WorkTypes, b.Type))
	})
	return out
}

func (s *server) statsYear(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	year, ok := pathYear(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	with := companionType(r.URL.Query())
	vol, err := s.store.Volume(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	this, before := vol.Year(year), vol.Year(year-1)
	var changes []typeChange
	for _, t := range store.WorkTypes {
		c := typeChange{Type: t, N: this.Count(t), Before: before.Count(t)}
		for _, tc := range this.Types {
			if tc.Type == t {
				c.Shows = tc.Shows
			}
		}
		if c.N != 0 || c.Before != 0 {
			changes = append(changes, c)
		}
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
	companions, err := s.store.Companions(ctx, u, with, year, statsListLimit)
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
	repeated, err := s.store.MostRepeated(ctx, u, year, statsListLimit)
	if err != nil {
		s.fail(w, r, err)
		return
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
	var finished, scored int
	for _, c := range coverage {
		finished += c.Finished
		scored += c.Scored
	}
	gamesTop := games.Games
	if len(gamesTop) > statsListLimit {
		gamesTop = gamesTop[:statsListLimit]
	}
	years := []int{}
	for _, y := range vol.Years {
		years = append(years, y.Year)
	}
	if !inInts(year, years) {
		years = append(years, year)
	}
	s.render(w, r, http.StatusOK, "stats_year", "stats", "", map[string]any{
		"Year": year, "Years": years, "SoFar": year == s.today(r).Year(), "Total": this.Total, "TotalBefore": before.Total,
		"TotalDelta": this.Total - before.Total, "PrevYear": year - 1,
		"Changes": changes, "Top": yearTop(rows, ranks),
		"Companions": companions, "With": with, "NewPeople": newPeople,
		"Share": share, "Repeated": repeated,
		"Games": games, "GamesTop": gamesTop,
		"Finished": finished, "Scored": scored,
	})
}
