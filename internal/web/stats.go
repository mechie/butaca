package web

import (
	"cmp"
	"math"
	"net/http"
	"slices"
	"time"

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
	closestShown       = 3  // games close to 100%
	rarestShown        = 5  // rarest achievements, all time
	rarestYearShown    = 3  // and in a year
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

// monthColumn is one month's column in the month chart: a 300×120
// viewBox with 12 columns of 20 on a baseline at y = 100, stacked by type
// from the baseline up.
type monthColumn struct {
	Month, Total int
	X, X2, Y     float64 // the column's left and right sides, and its top
	Segments     []monthSegment
}

type monthSegment struct {
	Type         string
	Count        int
	Y, H, Bottom float64
}

func monthColumns(m store.MonthCounts) []monthColumn {
	most := slices.Max(m.Totals[:])
	out := make([]monthColumn, 12)
	for i := range out {
		x := 2.5 + float64(i)*25
		c := monthColumn{Month: i + 1, Total: m.Totals[i], X: x, X2: x + 20, Y: 100}
		for _, t := range m.Types[i] {
			if most == 0 {
				break
			}
			h := 80 * float64(t.Count) / float64(most)
			c.Segments = append(c.Segments, monthSegment{Type: t.Type, Count: t.Count, Y: c.Y - h, H: h, Bottom: c.Y})
			c.Y -= h
		}
		out[i] = c
	}
	return out
}

// streakView is a year's longest run of weeks as the tile shows it.
type streakView struct {
	Weeks        int
	FromM, FromD int
	ToM, ToD     int
	Going        bool // it reaches this week or the last
}

// minStreak is the shortest run of weeks the tile shows.
const minStreak = 2

func newStreakView(st store.Streak, today time.Time) streakView {
	if st.Weeks < minStreak {
		return streakView{}
	}
	v := streakView{Weeks: st.Weeks}
	v.FromM, v.FromD = int(st.From.Month()), st.From.Day()
	v.ToM, v.ToD = int(st.To.Month()), st.To.Day()
	// Not a run of weeks still to come (dates logged ahead).
	since := weekOf(today).Sub(st.Last)
	v.Going = st.To.Year() == today.Year() && since >= 0 && since <= 7*24*time.Hour
	return v
}

// typeScore is a type's average score in a year beside its all-time
// one; Bar is the average in tenths, for a bar out of 100.
type typeScore struct {
	store.TypeAverage
	Bar int
}

func typeScores(avgs []store.TypeAverage) []typeScore {
	var out []typeScore
	for _, a := range avgs {
		if a.N >= minRecommendScored {
			out = append(out, typeScore{TypeAverage: a, Bar: int(math.Round(10 * a.Average))})
		}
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
// time), with the years to pick from, newest first: those with something
// logged, or hours on Steam.
type statsSwitch struct {
	Year  int
	Shown int // the year on the switch: Year, or this year on All time
	Years []int
}

func newStatsSwitch(vol store.Volume, onSteam map[int]int, year, today int) statsSwitch {
	sw := statsSwitch{Year: year, Shown: cmp.Or(year, today)}
	for _, y := range vol.Years {
		sw.Years = append(sw.Years, y.Year)
	}
	more := []int{today, sw.Shown}
	for y, minutes := range onSteam {
		if minutes >= hourShown {
			more = append(more, y)
		}
	}
	for _, y := range more {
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
	Watched             store.Watched
	Pages               store.Pages
	Unlocked            int // achievements
	Perfect             int // games taken to 100%
	Closest             []store.AlmostPerfect
	Rarest              []achievementRow
	Hours               hoursView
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

	watched, err := s.store.Watched(ctx, u, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pages, err := s.store.Pages(ctx, u, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	unlocks, err := s.store.UnlocksByGame(ctx, u, store.Period{})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	perfect, err := s.store.PerfectGames(ctx, u, s.today(r).Location())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	closest, err := s.store.ClosestToPerfect(ctx, u, closestShown)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rarest, err := s.store.RarestUnlocks(ctx, u, store.Period{}, rarestShown)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	played, err := s.store.Played(ctx, u, 0, s.today(r))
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
		Switch: newStatsSwitch(vol, played.OnSteam, 0, today), Today: today,
		Volume: vol, YearBars: yearBars(vol.Years), VolumeTypes: presentTypes(vol.Years),
		FirstYear: firstYear, LastYear: lastYear,
		Recommenders: recs, RecommendMax: recMax, RecommendAverages: recAverages, MinRecommendScored: minRecommendScored,
		Stalled: stalled, StalledAll: stalledAll,
		Watched: watched, Pages: pages,
		Unlocked: unlocked(unlocks), Perfect: len(perfect), Closest: closest, Rarest: s.gameAchievements(r, rarest),
		Hours: newHoursView(played, 0),
	})
}

// unlocked is how many achievements games add up to.
func unlocked(games []store.GameUnlocks) int {
	n := 0
	for _, g := range games {
		n += g.N
	}
	return n
}

// topItems is a type's best of a year: its ranking's top, else its best
// scored items; no rows when it has neither.
type topItems struct {
	Type   string
	Ranked bool
	Rows   []store.Row
}

// yearTop sorts a year's best (store.YearBest) into each of types.
func yearTop(rows []store.Row, ranks map[int64]int, types []string) []topItems {
	out := make([]topItems, len(types))
	for i, typ := range types {
		out[i].Type = typ
		for _, r := range rows {
			if r.Type == typ {
				out[i].Rows = append(out[i].Rows, r)
				_, ranked := ranks[r.EntryID]
				out[i].Ranked = out[i].Ranked || ranked
			}
		}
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
	Wrapped                     bool // offer Wrapped: a past year, or this one from December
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
	Watched                     store.Watched
	Months                      []monthColumn
	MonthCounts                 store.MonthCounts
	Busiest                     int // the busiest month; 0 with nothing dated
	Streak                      streakView
	TypeScores                  []typeScore
	Pages                       store.Pages
	Unlocked                    int // achievements
	Unlocks                     []store.GameUnlocks
	Perfect                     []store.PerfectGame // games taken to 100%
	Rarest                      []achievementRow
	Hours                       hoursView
	Played                      store.Played // what Hours shows, by game
	scores                      store.Scores // the spread and averages Spread and TypeScores show
	streak                      store.Streak // the run Streak shows, and the year's weeks up to today
}

// weekOf is the Monday of t's week, as a date.
func weekOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d-(int(t.Weekday())+6)%7, 0, 0, 0, 0, time.UTC)
}

// weeksSoFar cuts year's weeks at today's while the year is going, or
// at the longest run's last week when it's dated later.
func weeksSoFar(st store.Streak, year int, now time.Time) store.Streak {
	if year != now.Year() {
		return st
	}
	first := weekOf(time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC))
	n := int(weekOf(now).Sub(first).Hours())/(7*24) + 1
	if st.Weeks > 0 {
		n = max(n, int(weekOf(st.Last).Sub(first).Hours())/(7*24)+1)
	}
	st.Logged = st.Logged[:min(n, len(st.Logged))]
	return st
}

// statsYear is a year in review: /stats is this year's.
func (s *server) statsYear(w http.ResponseWriter, r *http.Request) {
	year := s.today(r).Year()
	if r.PathValue("year") != "" {
		y, ok := pathYear(r)
		if !ok {
			s.notFound(w, r)
			return
		}
		year = y
	}
	d, err := s.yearReview(r, year)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "stats_year", "stats", "stats.title", d)
}

// Logged is whether anything was logged for the year. Without, Steam may
// still know of hours played in it.
func (d statsYearData) Logged() bool { return d.Total > 0 || d.Games.Plays > 0 }

// offersWrapped is whether the year in review offers Wrapped: for a
// past year, and for this one from December 1.
func offersWrapped(year int, now time.Time) bool {
	return year < now.Year() || year == now.Year() && now.Month() == time.December
}

// yearReview gathers a year in review, for its page and for Wrapped.
func (s *server) yearReview(r *http.Request, year int) (statsYearData, error) {
	ctx, u := r.Context(), userID(r)
	now := s.today(r)
	today := now.Year()
	vol, err := s.store.Volume(ctx, u)
	if err != nil {
		return statsYearData{}, err
	}
	this, before := vol.Year(year), vol.Year(year-1)
	byType := slices.Clone(this.Types)
	slices.SortStableFunc(byType, func(a, b store.TypeCount) int { return cmp.Compare(b.Count, a.Count) })
	types := make([]string, len(byType))
	for i, t := range byType {
		types[i] = t.Type
	}
	rows, err := s.store.YearBest(ctx, u, year, topPerType)
	if err != nil {
		return statsYearData{}, err
	}
	ranks, err := s.store.YearRanks(ctx, u, year)
	if err != nil {
		return statsYearData{}, err
	}
	companions, err := s.store.Companions(ctx, u, "", year, statsListLimit)
	if err != nil {
		return statsYearData{}, err
	}
	newPeople, err := s.store.NewPeople(ctx, u, year)
	if err != nil {
		return statsYearData{}, err
	}
	share, err := s.store.RepeatShare(ctx, u, year)
	if err != nil {
		return statsYearData{}, err
	}
	games, err := s.store.BoardGames(ctx, u, year)
	if err != nil {
		return statsYearData{}, err
	}
	watched, err := s.store.Watched(ctx, u, year)
	if err != nil {
		return statsYearData{}, err
	}
	coverage, err := s.store.ScoreCoverage(ctx, u, year)
	if err != nil {
		return statsYearData{}, err
	}
	scores, err := s.store.Scores(ctx, u, year)
	if err != nil {
		return statsYearData{}, err
	}
	months, err := s.store.Months(ctx, u, year)
	if err != nil {
		return statsYearData{}, err
	}
	streak, err := s.store.Streak(ctx, u, year)
	if err != nil {
		return statsYearData{}, err
	}
	pages, err := s.store.Pages(ctx, u, year)
	if err != nil {
		return statsYearData{}, err
	}
	period := yearPeriod(year, now.Location())
	unlocks, err := s.store.UnlocksByGame(ctx, u, period)
	if err != nil {
		return statsYearData{}, err
	}
	rarest, err := s.store.RarestUnlocks(ctx, u, period, rarestYearShown)
	if err != nil {
		return statsYearData{}, err
	}
	perfect, err := s.store.PerfectGames(ctx, u, now.Location())
	if err != nil {
		return statsYearData{}, err
	}
	played, err := s.store.Played(ctx, u, year, now)
	if err != nil {
		return statsYearData{}, err
	}
	perfect = slices.DeleteFunc(perfect, func(g store.PerfectGame) bool { return g.Day.Year() != year })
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
	return statsYearData{
		Switch: newStatsSwitch(vol, played.OnSteam, year, today), Year: year, SoFar: year == today,
		Wrapped: offersWrapped(year, now),
		Total:   this.Total, TotalDelta: delta, DeltaAbs: max(delta, -delta), ChangeYear: changeYear,
		ByType: byType, MaxType: maxType, Top: top, HasTop: hasTop, Ranks: ranks,
		Companions: companions.People, NewPeople: newPeople,
		Share: share,
		Games: games, GamesTop: gamesTop,
		Won: games.Competitive.Wins + games.Coop.Wins, Decided: games.Competitive.Decided + games.Coop.Decided,
		Finished: finished, Scored: scored,
		Spread: spreadColumns(scores.Spread), SpreadN: scores.Scored, MinSpread: minSpreadScores,
		Watched: watched,
		Months:  monthColumns(months), MonthCounts: months, Busiest: months.Busiest(),
		Streak: newStreakView(streak, now), TypeScores: typeScores(scores.Types), Pages: pages,
		Unlocked: unlocked(unlocks), Unlocks: unlocks, Perfect: perfect, Rarest: s.gameAchievements(r, rarest),
		Hours: newHoursView(played, year), Played: played,
		scores: scores, streak: weeksSoFar(streak, year, now),
	}, nil
}
