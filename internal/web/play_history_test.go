package web

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

func playTime(s string) time.Time {
	t, err := time.Parse("2006-01-02 15", s)
	if err != nil {
		panic(err)
	}
	return t
}

// between is play two syncs saw, last played at the later one.
func between(minutes int64, since, seen string) store.PlayStretch {
	return store.PlayStretch{AppID: 1, Minutes: minutes, Since: playTime(since), Seen: playTime(seen), Played: playTime(seen)}
}

// onDay is an evening's play.
func onDay(minutes int64, day string) store.PlayStretch {
	return between(minutes, day+" 14", day+" 20")
}

// playRecord has the days and months ("2023-10": minutes) given, every
// Replay read, and the rest of the total before them.
func playRecord(from string, before int64, months map[string]int64, days ...store.PlayStretch) store.PlayRecord {
	rec := store.PlayRecord{Total: before, Stretches: days, ReplayRead: map[int]time.Time{}, RecordedFrom: playTime(from + " 00")}
	for _, d := range days {
		rec.Total += d.Minutes
	}
	for m, minutes := range months {
		rec.Replay = append(rec.Replay, store.SteamMonth{AppID: 1, Month: m, Minutes: minutes, Sessions: 2})
		rec.Total += minutes
	}
	for y := store.FirstSteamYear; y < rec.RecordedFrom.Year(); y++ {
		rec.ReplayRead[y] = playTime(fmt.Sprintf("%d-02-01 00", rec.RecordedFrom.Year()))
	}
	return rec
}

func rowText(rows []playRow) string {
	var out []string
	for _, r := range rows {
		out = append(out, strings.TrimSpace(r.When+" "+r.Played+" "+strings.Join(r.Notes, ", ")))
	}
	return strings.ReplaceAll(strings.Join(out, "; "), "\u00a0", " ")
}

func yearsText(rows []playYear) string {
	var out []string
	for _, y := range rows {
		if y.Gap != "" {
			out = append(out, y.Gap)
		} else {
			out = append(out, fmt.Sprintf("%d %s", y.Year, y.Played))
		}
	}
	return strings.Join(out, "; ")
}

func historyOf(rec store.PlayRecord, today string, passes ...store.Pass) *playHistory {
	return newPlayHistory(i18n.For("en"), rec, passes, "", playTime(today+" 21"))
}

func TestPlayHistoryDays(t *testing.T) {
	t.Parallel()
	const today = "2026-12-23"
	for name, c := range map[string]struct {
		rec        store.PlayRecord
		list       string // or the chart's:
		width      int    // in days
		from, most string
		rows       string
	}{
		"one session": {rec: playRecord("2026-01-01", 0, nil, onDay(55, "2026-12-21")), list: "21 Dec 55min"},
		"two days":    {rec: playRecord("2026-01-01", 0, nil, onDay(40, "2026-12-19"), onDay(135, "2026-12-22")), list: "22 Dec 2h 15min; 19 Dec 40min"},
		"two syncs in a day": {rec: playRecord("2026-01-01", 0, nil, between(40, "2026-12-19 06", "2026-12-19 12"), between(50, "2026-12-19 12", "2026-12-19 18")),
			list: "19 Dec 1h 30min"},
		"three days": {rec: playRecord("2026-12-20", 0, nil, onDay(40, "2026-12-20"), onDay(30, "2026-12-21"), onDay(90, "2026-12-22")),
			width: 14, from: "Since 20 Dec", most: "Most: 1h 30min, 22 Dec", rows: "22 Dec 1h 30min; 21 Dec 30min; 20 Dec 40min"},
		"two days as long": {rec: playRecord("2026-12-20", 0, nil, onDay(40, "2026-12-20"), onDay(90, "2026-12-21"), onDay(90, "2026-12-22")),
			width: 14, from: "Since 20 Dec", most: "Most: 1h 30min, 22 Dec", rows: "22 Dec 1h 30min; 21 Dec 1h 30min; 20 Dec 40min"},
		"recorded for as long as the shortest chart": {rec: playRecord("2026-12-09", 0, nil, onDay(40, "2026-12-20"), onDay(30, "2026-12-21"), onDay(90, "2026-12-22")),
			width: 14, from: "9 Dec", most: "Most: 1h 30min, 22 Dec", rows: "22 Dec 1h 30min; 21 Dec 30min; 20 Dec 40min"},
		"a day longer": {rec: playRecord("2026-12-08", 0, nil, onDay(40, "2026-12-20"), onDay(30, "2026-12-21"), onDay(90, "2026-12-22")),
			width: 15, from: "8 Dec", most: "Most: 1h 30min, 22 Dec", rows: "22 Dec 1h 30min; 21 Dec 30min; 20 Dec 40min"},
		"the longest chart": {rec: playRecord("2026-01-01", 0, nil, onDay(40, "2026-11-11"), onDay(30, "2026-12-21"), onDay(90, "2026-12-22")),
			width: 42, from: "11 Nov", most: "Most: 1h 30min, 22 Dec", rows: "22 Dec 1h 30min; 21 Dec 30min; 11 Nov 40min"},
		"a day too old for it": {rec: playRecord("2026-01-01", 0, nil, onDay(40, "2026-11-10"), onDay(30, "2026-12-21"), onDay(90, "2026-12-22")),
			list: "22 Dec 1h 30min; 21 Dec 30min"},
		"syncs far apart": {rec: playRecord("2026-12-09", 0, nil, onDay(40, "2026-12-13"), between(300, "2026-12-13 20", "2026-12-18 03"), onDay(20, "2026-12-20"), onDay(30, "2026-12-21")),
			width: 14, from: "8 Dec", most: "Most: 5h 40min, 13 – 18 Dec", rows: "21 Dec 30min; 20 Dec 20min; 13 – 18 Dec 5h 40min"},
		"as far as a day's can be": {rec: playRecord("2026-12-09", 0, nil, between(300, "2026-12-13 08", "2026-12-14 20")), list: "14 Dec 5h"},
		"an hour more":             {rec: playRecord("2026-12-09", 0, nil, between(300, "2026-12-13 07", "2026-12-14 20")), list: "13 – 14 Dec 5h"},
		"across months":            {rec: playRecord("2026-11-09", 0, nil, between(300, "2026-11-28 07", "2026-12-03 20")), list: "28 Nov – 3 Dec 5h"},
		"another year":             {rec: playRecord("2025-01-01", 0, nil, between(300, "2025-11-28 07", "2025-12-03 20"), onDay(30, "2025-12-05")), list: "5 Dec 2025 30min; 28 Nov – 3 Dec 2025 5h"},
		"across years":             {rec: playRecord("2025-01-01", 0, nil, between(300, "2025-12-30 07", "2026-01-02 20")), list: "30 Dec 2025 – 2 Jan 5h"},
		"skipped": {rec: playRecord("2026-01-01", 0, nil, onDay(55, "2026-12-21"),
			func() store.PlayStretch { p := onDay(99, "2026-12-22"); p.Skipped = true; return p }()), list: "21 Dec 55min"},
		"without a last-played date": {rec: playRecord("2026-01-01", 0, nil,
			store.PlayStretch{AppID: 1, Minutes: 60, Since: playTime("2026-12-10 23"), Seen: playTime("2026-12-11 05")},
			store.PlayStretch{AppID: 1, Minutes: 70, Since: playTime("2026-12-13 05"), Seen: playTime("2026-12-17 05")}), list: "13 – 17 Dec 1h 10min; 10 Dec 1h"},
	} {
		if name == "syncs far apart" {
			c.rec.RecordedFrom = playTime("2026-12-08 00")
		}
		h := historyOf(c.rec, today)
		if got := rowText(h.DayList); got != c.list {
			t.Errorf("%s: list %q, want %q", name, got, c.list)
		}
		if (h.Days != nil) != (c.width > 0) {
			t.Errorf("%s: a chart: %v", name, h.Days != nil)
			continue
		}
		if h.Days == nil {
			continue
		}
		if d := h.Days; d.Width != c.width*dayUnit || d.From != c.from || strings.ReplaceAll(d.Most, "\u00a0", " ") != c.most || rowText(d.Recent) != c.rows {
			t.Errorf("%s: %d days from %q, %q: %q", name, d.Width/dayUnit, d.From, d.Most, rowText(d.Recent))
		}
	}
	if historyOf(store.PlayRecord{Total: 600}, today) != nil {
		t.Error("a history of play at no known time")
	}
}

func TestPlayHistoryBars(t *testing.T) {
	t.Parallel()
	h := historyOf(playRecord("2026-12-13", 0, nil, onDay(1, "2026-12-14"), between(300, "2026-12-15 07", "2026-12-18 20"), onDay(150, "2026-12-22")), "2026-12-23")
	// 14 days to the 22nd, so from the 9th; recorded since the 13th.
	want := []playBar{
		{X: 13*8 + 1, Y: 1, W: 6, H: 59, Title: "22 Dec: 2h\u00a030min"},
		{X: 6*8 + 1, Y: 30, W: 4*8 - 2, H: 30, Span: true, Title: "15 – 18 Dec: 5h"},
		{X: 5*8 + 1, Y: 58, W: 6, H: 2, Title: "14 Dec: 1min"},
	}
	if !slices.Equal(h.Days.Bars, want) || h.Days.Base != 4*8 || !h.Days.Open || h.TwoSides || h.Months != nil {
		t.Errorf("days %+v", h.Days)
	}

	// A stretch that began before the chart is cut to it.
	h = historyOf(playRecord("2026-01-01", 0, nil, between(600, "2026-11-01 07", "2026-11-12 20"), onDay(60, "2026-12-21"), onDay(60, "2026-12-22")), "2026-12-23")
	if b := h.Days.Bars[2]; b.X != 1 || b.W != 2*8-2 {
		t.Errorf("a bar from before the chart: %+v", b)
	}

	h = historyOf(playRecord("2026-12-01", 0, map[string]int64{"2024-01": 60, "2024-02": 12000, "2024-12": 6000}), "2026-12-23")
	y := h.Months.Years[0]
	if want := []playBar{
		{X: 223, Y: 14, W: 14, H: 14, Title: "Dec 2024: 100h"}, {X: 23, Y: 0, W: 14, H: 28, Title: "Feb 2024: 200h"}, {X: 3, Y: 26, W: 14, H: 2, Title: "Jan 2024: 1h"},
	}; !slices.Equal(y.Bars, want) || y.Width != 240 || y.Sessions != 6 || h.Months.Most != "Most: 200h, Feb 2024" {
		t.Errorf("year %+v, %q", y, h.Months.Most)
	}
}

func TestPlayHistoryListsFiveDays(t *testing.T) {
	t.Parallel()
	for _, n := range []int{5, 6, 40} {
		var days []store.PlayStretch
		for i := range n {
			days = append(days, onDay(30, playTime("2026-12-22 00").AddDate(0, 0, -i).Format(time.DateOnly)))
		}
		d := historyOf(playRecord("2026-01-01", 0, nil, days...), "2026-12-23").Days
		if len(d.Recent) != 5 || len(d.Older) != n-5 {
			t.Errorf("of %d days, %d and %d more", n, len(d.Recent), len(d.Older))
		}
	}
}

func TestPlayHistoryMonths(t *testing.T) {
	t.Parallel()
	years := func(from, to int, without ...int) map[string]int64 {
		m := map[string]int64{}
		for y := from; y <= to; y++ {
			if !slices.Contains(without, y) {
				m[fmt.Sprintf("%d-05", y)] = 600
			}
		}
		return m
	}
	for name, c := range map[string]struct {
		rec                      store.PlayRecord
		today, released          string
		untold                   bool // Steam has no Replay of this year yet
		list, years, early, rest string
	}{
		"one month":            {rec: playRecord("2026-12-01", 0, map[string]int64{"2023-10": 740}), today: "2026-12-23", list: "Oct 2023 12h 2 sessions"},
		"two":                  {rec: playRecord("2026-12-01", 0, map[string]int64{"2023-10": 740, "2024-02": 59}), today: "2026-12-23", list: "Feb 2024 59min 2 sessions; Oct 2023 12h 2 sessions"},
		"three":                {rec: playRecord("2026-12-01", 0, map[string]int64{"2023-10": 740, "2023-11": 60, "2024-02": 59}), today: "2026-12-23", years: "2024 59min; 2023 13h"},
		"days that say it all": {rec: playRecord("2026-01-01", 0, nil, onDay(30, "2026-12-20")), today: "2026-12-23"},
		"days that don't": {rec: playRecord("2026-01-01", 0, map[string]int64{"2024-02": 90}, onDay(30, "2026-12-20")), today: "2026-12-23",
			list: "Feb 2024 2h 2 sessions"},
		"a year without play": {rec: playRecord("2026-12-01", 0, years(2022, 2025, 2024)), today: "2026-12-23", years: "2025 10h; 2024 · not played; 2023 10h; 2022 10h"},
		"two of them":         {rec: playRecord("2026-12-01", 0, map[string]int64{"2022-03": 60, "2022-04": 60, "2025-05": 60}), today: "2026-12-23", years: "2025 1h; 2023 – 2024 · not played; 2022 2h"},
		"none until this year, known since June": {rec: playRecord("2026-06-01", 0, map[string]int64{"2022-03": 60, "2022-04": 60}, onDay(60, "2026-07-20")), today: "2026-08-23", untold: true,
			years: "2026 1h; 2023 – 2025 · not played; 2022 2h"},
		"six rows": {rec: playRecord("2027-12-01", 0, years(2022, 2027)), today: "2027-12-23", years: "2027 10h; 2026 10h; 2025 10h; 2024 10h; 2023 10h; 2022 10h"},
		"seven":    {rec: playRecord("2028-12-01", 0, years(2022, 2028)), today: "2028-12-23", years: "2028 10h; 2027 10h; 2026 10h; 2025 10h; 2024 10h", early: "2022 – 2023 20h"},
		"ten years on, and before": {rec: playRecord("2031-12-01", 85*60, years(2022, 2031, 2028, 2029)), today: "2031-12-23",
			years: "2031 10h; 2030 10h; 2028 – 2029 · not played; 2027 10h; 2026 10h", early: "2022 – 2025 40h", rest: "Before 2022 85h"},
		"a gap and one more year folded": {rec: playRecord("2031-12-01", 0, years(2022, 2031, 2023, 2024, 2025, 2026)), today: "2031-12-23",
			years: "2031 10h; 2030 10h; 2029 10h; 2028 10h; 2027 10h", early: "2022 10h"},
		"an hour before":               {rec: playRecord("2026-12-01", 60, map[string]int64{"2023-10": 740}), today: "2026-12-23", list: "Oct 2023 12h 2 sessions", rest: "Before 2022 1h"},
		"less than one":                {rec: playRecord("2026-12-01", 59, map[string]int64{"2023-10": 740}), today: "2026-12-23", list: "Oct 2023 12h 2 sessions"},
		"before, and a day":            {rec: playRecord("2026-01-01", 600, nil, onDay(30, "2026-12-20")), today: "2026-12-23", rest: "Before 2022 10h"},
		"out in 2021":                  {rec: playRecord("2026-01-01", 600, nil, onDay(30, "2026-12-20")), today: "2026-12-23", released: "2021-12-31", rest: "Before 2022 10h"},
		"out in 2022":                  {rec: playRecord("2026-01-01", 600, nil, onDay(30, "2026-12-20")), today: "2026-12-23", released: "2022", rest: "Undated 10h"},
		"a year Steam may yet tell of": {rec: playRecord("2026-06-01", 600, nil, onDay(30, "2026-07-20")), today: "2026-08-23", untold: true, rest: "Undated 10h"},
		"months past the total":        {rec: playRecord("2026-12-01", -100, map[string]int64{"2023-10": 740}), today: "2026-12-23", list: "Oct 2023 12h 2 sessions"},
	} {
		if len(c.rec.ReplayRead) > 0 && !c.untold {
			c.rec.ReplayRead[c.rec.RecordedFrom.Year()] = c.rec.RecordedFrom
		}
		h := newPlayHistory(i18n.For("en"), c.rec, nil, fuzzy.Date(c.released), playTime(c.today+" 21"))
		m := h.Months
		if m == nil {
			m = &playMonths{}
		}
		var early, rest string
		if m.Early != nil {
			early = m.Early.Years + " " + m.Early.Played
		}
		if m.Rest != nil {
			rest = m.Rest.When + " " + m.Rest.Played
		}
		if list, years := rowText(m.List), yearsText(m.Years); list != c.list || years != c.years || early != c.early || rest != c.rest {
			t.Errorf("%s: list %q, years %q, folded %q, rest %q", name, list, years, early, rest)
		}
		if (h.Months == nil) != (c.list+c.years+c.rest == "") {
			t.Errorf("%s: a part for months: %v", name, h.Months != nil)
		}
	}
	rec := playRecord("2026-12-01", 0, years(2022, 2025, 2024))
	delete(rec.ReplayRead, 2024)
	if got := yearsText(historyOf(rec, "2026-12-23").Months.Years); got != "2025 10h; 2023 10h; 2022 10h" {
		t.Errorf("a year nothing is known of: %q", got)
	}
	h := historyOf(playRecord("2026-12-01", -100, map[string]int64{"2023-10": 740}), "2026-12-23")
	if h.Total != 740 {
		t.Errorf("total %d, less than its months", h.Total)
	}
	if h = historyOf(playRecord("2026-01-01", 0, nil, onDay(30, "2026-01-20"), onDay(30, "2026-02-20"), onDay(30, "2026-03-20")), "2026-04-23"); h.Months.Years[0].Width != 80 || h.Months.Years[0].Sessions != 0 {
		t.Errorf("a year under way: %+v", h.Months.Years[0])
	}
}

// A year's sessions are only told when every month's are.
func TestPlayHistoryYearSessions(t *testing.T) {
	t.Parallel()
	rec := playRecord("2026-12-01", 0, map[string]int64{"2024-01": 60, "2024-02": 60, "2024-03": 60})
	for _, want := range []int{6, 0} {
		if y := historyOf(rec, "2026-12-23").Months.Years; len(y) != 1 || y[0].Sessions != want {
			t.Errorf("years %+v, want %d sessions", y, want)
		}
		rec.Replay[1].Sessions = 0
	}
}

func TestPlayHistoryNotes(t *testing.T) {
	t.Parallel()
	rec := playRecord("2026-12-01", 0, map[string]int64{"2023-10": 60, "2023-11": 60, "2023-12": 60})
	rec.Unlocks = []time.Time{playTime("2023-10-01 00"), playTime("2023-10-31 23"), playTime("2023-11-01 00")}
	h := historyOf(rec, "2026-12-23",
		store.Pass{Status: "dropped", Started: "2023-12-01", Finished: "2023-12-02", Service: "steam"},
		store.Pass{Status: "done", Started: "2023-11", Finished: "2023-11", Service: "gog"},
		store.Pass{Status: "done", Started: "2023-11", Finished: "2023-11", Platform: "Switch"},
		store.Pass{Status: "done", Started: "2023-10-20", Finished: "2023"},
		store.Pass{Status: "done", Started: "2023-10-02", Finished: "2023-10-15", Service: "steam"})
	want := "Dec 1h Started, Gave up, 2 sessions; Nov 1h 2 sessions, 1 achievement; Oct 1h Started, Finished, 2 sessions, 2 achievements"
	if got := rowText(h.Months.Years[0].Months); got != want {
		t.Errorf("months %q, want %q", got, want)
	}
	rec = playRecord("2026-01-01", 0, nil, between(60, "2026-12-10 00", "2026-12-12 20"), onDay(20, "2026-12-15"))
	rec.Unlocks = []time.Time{playTime("2026-12-09 23"), playTime("2026-12-10 00"), playTime("2026-12-12 23"), playTime("2026-12-13 00")}
	if got, want := rowText(historyOf(rec, "2026-12-23").DayList), "15 Dec 20min; 10 – 12 Dec 1h 2 achievements"; got != want {
		t.Errorf("days %q, want %q", got, want)
	}
}

func TestPlayHistoryPage(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	c := newApp(t, d, at(time.Date(2031, 12, 23, 12, 0, 0, 0, time.UTC)))
	c.get("/")
	ctx, s := t.Context(), &store.Store{DB: d}
	fatal := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var u int64
	fatal(d.QueryRowContext(ctx, `SELECT id FROM users ORDER BY id LIMIT 1`).Scan(&u))
	const account = "76561190000000001"
	fatal(s.SetSteamID(ctx, u, account))
	id, err := s.AddEntry(ctx, u, store.NewEntry{Type: "game", Title: "Orbit Gardener", ExternalIDs: map[string]any{"steam": "10"}})
	fatal(err)
	page := "/entries/" + c.id(id)
	lacks(t, "unplayed", c.get(page), `data-hook="play-history"`)

	now := time.Date(2031, 11, 30, 12, 0, 0, 0, time.UTC)
	total := int64(70000)
	for i := range 20 {
		at := now.AddDate(0, 0, i)
		fatal(s.SaveSteamGames(ctx, u, []store.SteamOwned{{AppID: 10, Name: "Orbit Gardener", Minutes: total, LastPlayed: at}}, at))
		total += 45
	}
	for y := store.FirstSteamYear; y <= 2031; y++ {
		var months []store.SteamMonth
		if y != 2028 && y != 2029 {
			for m := 1; m <= 12; m++ {
				months = append(months, store.SteamMonth{AppID: 10, Month: fmt.Sprintf("%d-%02d", y, m), Minutes: 600, Sessions: 4})
			}
		}
		fatal(s.SaveSteamYear(ctx, u, account, y, months, now.AddDate(0, 0, 21)))
	}
	html := c.get(page)
	contains(t, "page", html, `data-hook="play-history" open`, `data-hook="play-days"`, `data-hook="more-days"`, "2028 – 2029 · not played",
		"2022 – 2025", "Before 2022", "Most: 45min, ", `<b>4 sessions</b>`)
	lacks(t, "page", html, "style=")
	c.checkCatalan(page)
}
