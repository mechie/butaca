package web

import (
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

const (
	playChartFrom = 3  // played days or months that make a chart; fewer are a list
	playDaysLeast = 14 // days a chart spans
	playDaysMost  = 42
	playDaysList  = 5 // days listed before Show more
	playYearRows  = 5 // rows of years before older ones fold into one
	// playGap is the time between two syncs past which the play they saw
	// can't be told to be of one day.
	playGap = 36 * time.Hour
	// playRest is the least play from no known month worth a line, in minutes.
	playRest = 60

	// The charts' drawing units: pixels down, stretched across.
	dayUnit, dayHeight       = 8, 59
	monthUnit, yearRowHeight = 20, 28
	leastBar                 = 2
)

// playHistory is a game's play on Steam on its page: its days, as a list
// or a chart, and its months.
type playHistory struct {
	Total    int64
	Days     *playChart
	DayList  []playRow // too few for a chart
	Months   *playMonths
	TwoSides bool // both charts, side by side where there's room
}

// playRow is a day's or month's line in a list.
type playRow struct {
	When, Played string
	Notes        []string
}

// playBar is a bar of a chart, in its drawing's units.
type playBar struct {
	X, Y, W, H int
	Span       bool // several days' play, which ones isn't known
	Title      string
}

type playChart struct {
	Most          string
	Width         int
	Bars          []playBar
	Base          int // where the line under them starts
	From, To      string
	Since         bool // From is where recording began
	Open          bool
	Recent, Older []playRow
}

type playMonths struct {
	List  []playRow // too few for a chart
	Most  string
	Years []playYear
	Early *playEarly
	Rest  *playRow // play of no known month
}

// playYear is a year's row, or with Gap the years without play between two.
type playYear struct {
	Gap      string
	Year     int
	Bars     []playBar
	Width    int // of the line under them
	Played   string
	minutes  int64
	Sessions int
	Months   []playRow
}

// playEarly is the oldest years, folded.
type playEarly struct {
	Years, Played string
	Rows          []playYear
}

// playSpan is play on a day, or on some of the days From to To.
type playSpan struct {
	From, To time.Time // their starts
	Minutes  int64
}

func (d playSpan) days() int     { return daysFrom(d.From, d.To) + 1 }
func (d playSpan) rate() float64 { return float64(d.Minutes) / float64(d.days()) }

// dayStart is t's day in loc, as midnight UTC, so that days are all as long.
func dayStart(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func daysFrom(a, b time.Time) int { return int(b.Sub(a) / (24 * time.Hour)) }

// playSpans is the play syncs saw by day, latest first. A stretch between
// syncs too far apart spans all its days, with any others' play on them.
func playSpans(stretches []store.PlayStretch, loc *time.Location) []playSpan {
	var all []playSpan
	for _, p := range stretches {
		if p.Skipped {
			continue
		}
		day := dayStart(p.At(), loc)
		x := playSpan{From: day, To: day, Minutes: p.Minutes}
		if p.Seen.Sub(p.Since) > playGap {
			if since := dayStart(p.Since, loc); since.Before(day) {
				x.From = since
			}
			if p.Played.IsZero() {
				x.To = dayStart(p.Seen, loc)
			}
		}
		all = append(all, x)
	}
	slices.SortFunc(all, func(a, b playSpan) int { return a.From.Compare(b.From) })
	var out []playSpan
	for _, x := range all {
		if n := len(out); n > 0 && !x.From.After(out[n-1].To) {
			last := &out[n-1]
			last.Minutes += x.Minutes
			if x.To.After(last.To) {
				last.To = x.To
			}
			continue
		}
		out = append(out, x)
	}
	slices.Reverse(out)
	return out
}

func (s *server) playHistory(r *http.Request, e store.Entry, passes []store.Pass) (*playHistory, error) {
	rec, err := s.store.PlayRecord(r.Context(), userID(r), e.ID)
	if err != nil {
		return nil, err
	}
	return newPlayHistory(reqCtx(r.Context()).printer, rec, passes, e.Work.ReleaseDate, s.today(r)), nil
}

// playView makes a playHistory: p's words, today in the user's zone.
type playView struct {
	p     *i18n.Printer
	rec   store.PlayRecord
	today time.Time
}

func newPlayHistory(p *i18n.Printer, rec store.PlayRecord, passes []store.Pass, released fuzzy.Date, today time.Time) *playHistory {
	v := playView{p, rec, today}
	loc := today.Location()
	months, spans := rec.Months(loc), playSpans(rec.Stretches, loc)
	if len(months) == 0 && len(spans) == 0 {
		return nil
	}
	var sum int64
	for _, m := range months {
		sum += m.Minutes
	}
	h := &playHistory{Total: max(rec.Total, sum)}
	shown := v.days(h, spans)
	h.Months = v.months(months, shown, passes, h.Total-sum, released)
	if h.Days != nil {
		h.Days.Open = h.Months == nil
		h.TwoSides = h.Months != nil
	}
	return h
}

// days fills in h's days, and returns those it shows.
func (v playView) days(h *playHistory, spans []playSpan) []playSpan {
	if len(spans) == 0 {
		return nil
	}
	last := spans[0].To
	seenFrom := last
	if !v.rec.RecordedFrom.IsZero() {
		seenFrom = dayStart(v.rec.RecordedFrom, v.today.Location())
	}
	width := min(playDaysMost, max(playDaysLeast, daysFrom(seenFrom, last)+1))
	start := last.AddDate(0, 0, 1-width)
	n := 0
	for n < len(spans) && !spans[n].To.Before(start) {
		n++
	}
	if n < playChartFrom {
		shown := spans[:min(len(spans), playChartFrom-1)]
		h.DayList = v.dayRows(shown)
		return shown
	}
	shown := spans[:n]
	top := slices.MaxFunc(shown, func(a, b playSpan) int {
		if a.rate() < b.rate() {
			return -1
		} else if a.rate() > b.rate() {
			return 1
		}
		return 0
	})
	c := &playChart{Width: width * dayUnit, To: v.day(last, false),
		Most: v.p.T("playhistory.most", runtime(v.p, int(top.Minutes)), v.span(top))}
	for _, d := range shown {
		x := max(0, daysFrom(start, d.From))
		height := barHeight(d.rate(), top.rate(), dayHeight)
		c.Bars = append(c.Bars, playBar{X: x*dayUnit + 1, Y: dayHeight + 1 - height, W: (daysFrom(start, d.To)-x+1)*dayUnit - 2, H: height,
			Span: d.days() > 1, Title: v.span(d) + ": " + runtime(v.p, int(d.Minutes))})
	}
	from := start
	if seenFrom.After(start) {
		from, c.Since = seenFrom, true
		c.Base = daysFrom(start, seenFrom) * dayUnit
	}
	c.From = v.day(from, from.Year() != last.Year())
	if c.Since {
		c.From = v.p.T("playhistory.since", c.From)
	}
	rows := v.dayRows(shown)
	c.Recent = rows[:min(len(rows), playDaysList)]
	c.Older = rows[len(c.Recent):]
	h.Days = c
	return shown
}

// barHeight is n's bar on a scale where top is height tall; the smallest
// keeps a sliver.
func barHeight(n, top float64, height int) int {
	return max(leastBar, int(n*float64(height)/top+0.5))
}

// day is a day without its year, unless it isn't this one.
func (v playView) day(d time.Time, year bool) string {
	if year || d.Year() != v.today.Year() {
		return v.p.Date(fuzzy.DayOf(d))
	}
	return v.shortDay(d)
}

func (v playView) shortDay(d time.Time) string {
	return v.p.T("playhistory.day", v.p.T("month.of."+strconv.Itoa(int(d.Month()))), d.Day())
}

func (v playView) span(d playSpan) string {
	to := v.day(d.To, false)
	switch {
	case d.From.Equal(d.To):
		return to
	case d.From.Year() != d.To.Year():
		return v.p.T("pass.date_range", v.day(d.From, true), to)
	case d.From.Month() != d.To.Month():
		return v.p.T("pass.date_range", v.shortDay(d.From), to)
	}
	return v.p.T("pass.date_range", strconv.Itoa(d.From.Day()), to)
}

func (v playView) dayRows(spans []playSpan) []playRow {
	loc := v.today.Location()
	out := make([]playRow, len(spans))
	for i, d := range spans {
		n := 0
		for _, at := range v.rec.Unlocks {
			if day := dayStart(at, loc); !day.Before(d.From) && !day.After(d.To) {
				n++
			}
		}
		out[i] = playRow{When: v.span(d), Played: runtime(v.p, int(d.Minutes)), Notes: v.counts(0, n)}
	}
	return out
}

func (v playView) counts(sessions, achievements int) []string {
	var out []string
	if sessions > 0 {
		out = append(out, v.p.N("playhistory.sessions", sessions))
	}
	if achievements > 0 {
		out = append(out, v.p.N("playhistory.achievements", achievements))
	}
	return out
}

// about is minutes as a month's or year's length: whole hours from one up.
func (v playView) about(minutes int64) string {
	if minutes < 60 {
		return runtime(v.p, int(minutes))
	}
	return hours(v.p, int(minutes))
}

// months is the months' part, or nil when the days shown say it all. rest
// is the play that's in none of them.
func (v playView) months(all []store.PlayedMonth, shown []playSpan, passes []store.Pass, rest int64, released fuzzy.Date) *playMonths {
	inDays := map[time.Time]int64{}
	for _, d := range shown {
		inDays[time.Date(d.To.Year(), d.To.Month(), 1, 0, 0, 0, 0, v.today.Location())] += d.Minutes
	}
	more := slices.DeleteFunc(slices.Clone(all), func(m store.PlayedMonth) bool { return m.Minutes <= inDays[m.Month] })
	out := &playMonths{}
	if rest >= playRest {
		label := v.p.T("playhistory.undated")
		if v.rec.Complete(v.today) && (released == "" || released.Year() < store.FirstSteamYear) {
			label = v.p.T("playhistory.before", store.FirstSteamYear)
		}
		out.Rest = &playRow{When: label, Played: v.about(rest)}
	}
	if len(more) == 0 && out.Rest == nil {
		return nil
	}
	rows := v.monthRows(passes)
	if len(all) < playChartFrom {
		slices.Reverse(more)
		for _, m := range more {
			out.List = append(out.List, rows(m, v.p.Date(fuzzy.MonthOf(m.Month))))
		}
		return out
	}
	top := slices.MaxFunc(all, func(a, b store.PlayedMonth) int { return int(a.Minutes - b.Minutes) })
	out.Most = v.p.T("playhistory.most", v.about(top.Minutes), v.p.Date(fuzzy.MonthOf(top.Month)))
	for i := len(all) - 1; i >= 0; {
		y := playYear{Year: all[i].Month.Year(), Width: 12 * monthUnit}
		if n := len(out.Years); n > 0 && out.Years[n-1].Year-y.Year > 1 && v.knowsAll(y.Year+1, out.Years[n-1].Year-1) {
			out.Years = append(out.Years, playYear{Gap: v.p.T("playhistory.gap", yearRange(y.Year+1, out.Years[n-1].Year-1))})
		}
		if y.Year == v.today.Year() {
			y.Width = int(v.today.Month()) * monthUnit
		}
		known := true
		for ; i >= 0 && all[i].Month.Year() == y.Year; i-- {
			m := all[i]
			height := barHeight(float64(m.Minutes), float64(top.Minutes), yearRowHeight)
			y.Bars = append(y.Bars, playBar{X: (int(m.Month.Month())-1)*monthUnit + 3, Y: yearRowHeight - height, W: monthUnit - 6, H: height,
				Title: v.p.Date(fuzzy.MonthOf(m.Month)) + ": " + v.about(m.Minutes)})
			y.Months = append(y.Months, rows(m, v.p.MonthName(int(m.Month.Month()))))
			y.minutes += m.Minutes
			y.Sessions += m.Sessions
			known = known && m.Sessions > 0
		}
		if !known {
			y.Sessions = 0
		}
		y.Played = v.about(y.minutes)
		out.Years = append(out.Years, y)
	}
	if len(out.Years) > playYearRows+1 {
		out.Early = v.early(out.Years[playYearRows:])
		out.Years = out.Years[:playYearRows]
	}
	return out
}

func (v playView) knowsAll(from, to int) bool {
	for y := from; y <= to; y++ {
		if !v.rec.Knows(y, v.today.Location()) {
			return false
		}
	}
	return true
}

func (v playView) early(rows []playYear) *playEarly {
	var minutes int64
	var first, last int
	for _, y := range rows {
		if y.Gap != "" {
			continue
		}
		if last == 0 {
			last = y.Year
		}
		first = y.Year
		minutes += y.minutes
	}
	return &playEarly{Years: yearRange(first, last), Played: v.about(minutes), Rows: rows}
}

func yearRange(from, to int) string {
	if from == to {
		return strconv.Itoa(from)
	}
	return strconv.Itoa(from) + " – " + strconv.Itoa(to)
}

// monthRows lists months with what happened in them: the user's
// playthroughs started and over, sessions and achievements.
func (v playView) monthRows(passes []store.Pass) func(store.PlayedMonth, string) playRow {
	unlocks, notes := map[fuzzy.Date]int{}, map[fuzzy.Date][]string{}
	for _, at := range v.rec.Unlocks {
		unlocks[fuzzy.MonthOf(at.In(v.today.Location()))]++
	}
	note := func(d fuzzy.Date, id string) {
		if d.Month() == 0 {
			return
		}
		m, text := d[:len("2006-01")], v.p.T(id)
		if !slices.Contains(notes[m], text) {
			notes[m] = append(notes[m], text)
		}
	}
	for _, p := range slices.Backward(passes) { // the oldest first
		if !p.MayBeSteams() {
			continue
		}
		over := "pass.finished"
		if p.Status == "dropped" {
			over = "status.dropped"
		}
		note(p.Started, "pass.started")
		note(p.Finished, over)
	}
	return func(m store.PlayedMonth, when string) playRow {
		month := fuzzy.MonthOf(m.Month)
		return playRow{When: when, Played: v.about(m.Minutes),
			Notes: append(slices.Clone(notes[month]), v.counts(m.Sessions, unlocks[month])...)}
	}
}
