package store

import (
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// months reads "2024-02 60, 2024-03 30".
func months(list ...any) (ms []playedMonth) {
	for i := 0; i < len(list); i += 2 {
		ms = append(ms, playedMonth{list[i].(string), int64(list[i+1].(int))})
	}
	return ms
}

func TestOffPlaytime(t *testing.T) {
	t.Parallel()
	steam, none, gog := steamPass{service: "steam"}, steamPass{}, steamPass{service: "gog", hours: 9}
	with := func(p steamPass, h float64) steamPass { p.hours = h; return p }
	console := steamPass{platform: "Switch", hours: 9}
	for _, c := range []struct {
		name    string
		minutes int64
		passes  []steamPass
		off     bool
		fills   bool
	}{
		{"nothing logged", 600, nil, false, false},
		{"never played", 0, []steamPass{steam}, false, false},
		{"59 minutes more on Steam", 659, []steamPass{with(steam, 10)}, false, false},
		{"an hour more on Steam", 660, []steamPass{with(steam, 10)}, true, false},
		{"59 minutes fewer", 541, []steamPass{with(steam, 10)}, false, false},
		{"an hour fewer", 540, []steamPass{with(steam, 10)}, true, false},
		{"two that add up", 600, []steamPass{with(steam, 4), with(none, 6)}, false, false},
		{"no hours", 600, []steamPass{steam}, true, true},
		{"no hours, no service", 5, []steamPass{none}, true, true},
		{"no hours, a repeat", 600, []steamPass{{service: "steam", repeat: true}}, true, false},
		{"one of two without", 600, []steamPass{steam, with(steam, 10)}, true, false},
		{"beside one on GOG", 600, []steamPass{steam, gog}, true, true},
		{"beside one on a console", 600, []steamPass{{platform: "PC"}, console}, true, true},
		{"only on GOG", 600, []steamPass{gog}, true, false},
		{"beside one just begun", 600, []steamPass{with(steam, 10), {service: "steam", status: "in_progress"}}, false, false},
		{"only one just begun", 600, []steamPass{{service: "steam", status: "in_progress"}}, true, true},
		{"only on a console", 59, []steamPass{console}, false, false},
	} {
		g := steamGame{minutes: c.minutes, passes: c.passes}
		if g.offPlaytime() != c.off || (g.fillable() != nil) != c.fills {
			t.Errorf("%s: off %v, fills %v, want %v, %v", c.name, g.offPlaytime(), g.fillable() != nil, c.off, c.fills)
		}
	}
}

func TestSteamDates(t *testing.T) {
	t.Parallel()
	ms := months("2024-02", 60, "2024-05", 35)
	pass := func(status string, started, finished fuzzy.Date) steamPass {
		return steamPass{service: "steam", status: status, started: started, finished: finished}
	}
	for _, c := range []struct {
		name string
		g    steamGame
		want SteamDates
	}{
		{"both", steamGame{passes: []steamPass{pass("done", "", "")}}, SteamDates{"2024-02", "2024-05"}},
		{"given up", steamGame{passes: []steamPass{pass("dropped", "", "")}}, SteamDates{"2024-02", "2024-05"}},
		{"in progress", steamGame{passes: []steamPass{pass("in_progress", "", "")}}, SteamDates{"2024-02", ""}},
		{"known", steamGame{passes: []steamPass{pass("done", "2024-03", "2024-04-02")}}, SteamDates{}},
		{"years", steamGame{passes: []steamPass{pass("done", "2024", "2024")}}, SteamDates{"2024-02", "2024-05"}},
		{"other years", steamGame{passes: []steamPass{pass("done", "2023", "2025")}}, SteamDates{}},
		{"finished before Steam's first", steamGame{passes: []steamPass{pass("done", "", "2024-01")}}, SteamDates{}},
		{"started after Steam's last", steamGame{passes: []steamPass{pass("done", "2024-06", "")}}, SteamDates{}},
		{"played since the months", steamGame{passes: []steamPass{pass("done", "2024-02", "")}, last: time.Date(2024, 7, 9, 0, 0, 0, 0, time.UTC)}, SteamDates{"", "2024-07"}},
		{"last played late on the month's last day, west of Greenwich", steamGame{passes: []steamPass{pass("done", "", "")}, last: time.Date(2024, 6, 1, 2, 0, 0, 0, time.UTC)}, SteamDates{"2024-02", "2024-05"}},
		{"play waits", steamGame{passes: []steamPass{pass("done", "", "")}, waits: true}, SteamDates{}},
		{"a repeat", steamGame{passes: []steamPass{{service: "steam", status: "done", repeat: true}}}, SteamDates{}},
		{"two", steamGame{passes: []steamPass{pass("done", "", ""), pass("done", "", "")}}, SteamDates{}},
	} {
		c.g.minutes, c.g.months = 100, ms
		if _, got := c.g.dates(); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	for minutes, want := range map[int64]bool{90: false, 91: true, 95: true, 100: true, 101: false} {
		if got := (steamGame{minutes: minutes, months: ms}).covered(); got != want {
			t.Errorf("95 of %d minutes covered: %v", minutes, got)
		}
	}
	if !(steamGame{minutes: 95, months: months("2024-02", 100)}).covered() {
		t.Error("100 of 95 minutes not covered")
	}
	if (steamGame{}).covered() {
		t.Error("no months cover a game")
	}
}

func TestSteamDatesGlances(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ms         []playedMonth
		minutes    int64
		last, want string
	}{
		"after":                        {months("2024-02", 600, "2024-04", 60, "2024-11", 59), 719, "", "2024-02 2024-04"},
		"an hour after":                {months("2024-02", 600, "2024-04", 60, "2024-11", 60), 720, "", "2024-02 2024-11"},
		"after five months":            {months("2024-02", 600, "2024-08", 1), 601, "", "2024-02 2024-08"},
		"before":                       {months("2022-02", 59, "2024-02", 600, "2024-04", 1), 660, "", "2024-02 2024-04"},
		"an hour before":               {months("2022-02", 60, "2024-02", 600), 660, "", "2022-02 2024-02"},
		"two, each long after":         {months("2022-02", 600, "2023-02", 20, "2024-02", 20), 640, "", "2022-02 2022-02"},
		"which add up to an hour":      {months("2022-02", 600, "2023-02", 30, "2024-02", 30), 660, "", "2022-02 2022-02"},
		"since Replay was read":        {months("2024-02", 600), 601, "2024-10-05", "2024-02 2024-02"},
		"soon after":                   {months("2024-02", 600), 601, "2024-05-05", "2024-02 2024-05"},
		"of a game hardly played":      {months("2022-02", 10, "2024-02", 5), 15, "", "2022-02 2024-02"},
		"an hour with what came since": {months("2022-02", 30, "2024-02", 58), 91, "2024-03-05", "2024-02 2024-03"},
		"before an hour":               {months("2022-02", 30, "2024-02", 60), 90, "", "2024-02 2024-02"},
		"before less than an hour":     {months("2022-02", 40, "2024-02", 50), 90, "", "2022-02 2024-02"},
		"before and after":             {months("2022-02", 50, "2023-02", 40, "2024-02", 50), 140, "", "2023-02 2024-02"},
		"again in Replay's last":       {months("2024-02", 600, "2024-11", 59), 680, "2024-11-05", "2024-02 2024-02"},
		"before Replay's last":         {months("2024-02", 600, "2024-04", 60), 660, "2024-03-05", "2024-02 2024-04"},
	} {
		g := steamGame{minutes: c.minutes, months: c.ms, passes: []steamPass{{service: "steam", status: "done"}}}
		if c.last != "" {
			g.last = must[time.Time](t)(time.Parse(time.DateOnly, c.last))
		}
		if _, d := g.dates(); string(d.Started+" "+d.Finished) != c.want {
			t.Errorf("%s: %s–%s, want %s", name, d.Started, d.Finished, c.want)
		}
	}
}

func TestPlaySplit(t *testing.T) {
	t.Parallel()
	ms := months("2024-02", 600, "2024-04", 300, "2024-11", 360, "2025-01", 240)
	for _, c := range []struct {
		name  string
		pass  steamPass
		total int64
		want  string
	}{
		{"no dates, no hours", steamPass{}, 1500, "2024-02 2024-04 15 | 2024-11 2025-01 10 | false 25"},
		{"some play before the months", steamPass{}, 1560, "2024-02 2024-04 16 | 2024-11 2025-01 10 | false 26"},
		{"dated over both", steamPass{started: "2024-02-11", finished: "2025-01-20", hours: 25}, 1500, "2024-02-11 2024-04 15 | 2024-11 2025-01-20 10 | false 25"},
		{"finished before the break", steamPass{finished: "2024-04-09", hours: 12}, 1500, "2024-02 2024-04-09 12 | 2024-11 2025-01 10 | false 22"},
		{"logged part of it", steamPass{hours: 20}, 1500, "2024-02 2024-04 15 | 2024-11 2025-01 10 | false 25"},
		{"logged more than Steam has", steamPass{hours: 30}, 1500, "2024-02 2024-04 20 | 2024-11 2025-01 10 | false 30"},
		{"dated by year", steamPass{started: "2024", finished: "2024"}, 1500, "2024-02 2024-04 15 | 2024-11 2025-01 10 | false 25"},
		{"finished in the last year", steamPass{finished: "2025"}, 1500, "2024-02 2024-04 15 | 2024-11 2025-01 10 | false 25"},
		{"finished since", steamPass{finished: "2025-03"}, 1500, "2024-02 2024-04 15 | 2024-11 2025-03 10 | false 25"},
		{"started after the break", steamPass{started: "2024-11-03", finished: "2025-01-20", hours: 10}, 1500, "2024-11-03 2025-01-20 10 | 2024-02 2024-04 15 | true 25"},
	} {
		c.pass.service, c.pass.status = "steam", "done"
		s, ok := steamGame{minutes: c.total, months: ms, passes: []steamPass{c.pass}}.split()
		part := func(p PlayPart) string { return fmt.Sprint(p.From, " ", p.To, " ", p.Hours) }
		got := fmt.Sprint(part(s.Yours), " | ", part(s.New), " | ", s.NewFirst, " ", s.Hours)
		if !ok || got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
		if len(s.Months) != 12 || s.Months[0].Month != "2024-02" || s.Months[11].Month != "2025-01" || s.Months[9].Minutes != 360 || s.Months[1].Minutes != 0 {
			t.Errorf("%s: months %+v", c.name, s.Months)
		}
		if s.Months[2].New == s.Months[9].New || s.Months[9].New == s.NewFirst {
			t.Errorf("%s: months not told apart: %+v", c.name, s.Months)
		}
	}
	for name, c := range map[string]struct {
		ms     []playedMonth
		status string
		want   bool
	}{
		"six months without":      {months("2024-01", 60, "2024-08", 60), "done", true},
		"five months without":     {months("2024-01", 60, "2024-07", 60), "done", false},
		"given up":                {months("2024-01", 60, "2024-08", 60), "dropped", true},
		"still in progress":       {months("2024-01", 60, "2024-08", 60), "in_progress", false},
		"paused":                  {months("2024-01", 60, "2024-08", 60), "paused", false},
		"59 minutes after":        {months("2024-01", 60, "2024-08", 59), "done", false},
		"59 minutes before":       {months("2024-01", 59, "2024-08", 60), "done", false},
		"an hour over two months": {months("2024-01", 30, "2024-02", 30, "2024-09", 60), "done", true},
		"mostly before 2022":      {months("2024-01", 10, "2024-08", 10), "done", false},
		"one month":               {months("2024-01", 120), "done", false},
	} {
		if _, got := (steamGame{minutes: 120, months: c.ms, passes: []steamPass{{service: "steam", status: c.status}}}).split(); got != c.want {
			t.Errorf("%s: splits %v", name, got)
		}
	}
	for name, c := range map[string]struct {
		pass    steamPass
		minutes int64
		waits   bool
		ms      []playedMonth
	}{
		"play waits":                    {steamPass{hours: 2}, 120, true, months("2024-02", 60, "2024-11", 60)},
		"play was skipped":              {steamPass{hours: 1}, 60, false, months("2024-02", 60, "2024-11", 120)},
		"nothing left before the break": {steamPass{}, 1200, false, months("2024-02", 60, "2024-11", 1200)},
		"finished before it was played": {steamPass{finished: "2024-01"}, 120, false, months("2024-02", 60, "2024-11", 60)},
		"finished before it started":    {steamPass{started: "2024-10", finished: "2024-08"}, 120, false, months("2024-02", 60, "2024-11", 60)},
		"started after it was played":   {steamPass{started: "2025-02"}, 120, false, months("2024-02", 60, "2024-11", 60)},
	} {
		c.pass.service, c.pass.status = "steam", "done"
		if s, ok := (steamGame{minutes: c.minutes, waits: c.waits, months: c.ms, passes: []steamPass{c.pass}}).split(); ok {
			t.Errorf("%s: splits as %+v", name, s)
		}
	}
	// Played after Steam's months end, too, but not a year after.
	for last, want := range map[string]fuzzy.Date{"2024-10-09": "2024-10", "2025-09-09": "2024-08"} {
		s, ok := steamGame{minutes: 1201, last: must[time.Time](t)(time.Parse(time.DateOnly, last)), months: months("2024-01", 600, "2024-08", 600),
			passes: []steamPass{{service: "steam", status: "done"}}}.split()
		if !ok || s.New.To != want || s.Months[len(s.Months)-1].Month != want {
			t.Errorf("last played %s: %+v", last, s)
		}
	}
	// The longest break is the one, the first of two as long.
	for last, want := range map[string]fuzzy.Date{"2023-09": "2023-09", "2023-05": "2022-09"} {
		s, _ := steamGame{minutes: 180, months: months("2022-01", 60, "2022-09", 60, last, 60), passes: []steamPass{{service: "steam", status: "done"}}}.split()
		if s.New.From != want {
			t.Errorf("last played in %s, split at %+v", last, s)
		}
	}
}

// healthFor is a player whose games' Steam months are given, each with a
// finished playthrough with no hours.
func healthFor(t *testing.T, games map[string][]playedMonth) (*playClock, map[string]int64) {
	t.Helper()
	c := newPlayClock(t, 0)
	entries := map[string]int64{}
	var owned []SteamOwned
	years := map[int][]SteamMonth{}
	app := int64(10)
	for name, ms := range games {
		app++
		entries[name] = must[int64](t)(c.s.AddEntry(c.ctx, c.u, NewEntry{Type: "game", Title: name, ExternalIDs: map[string]any{"steam": fmt.Sprint(app)}}))
		must[int64](t)(c.s.AddPass(c.ctx, c.u, entries[name], PassInput{Status: "done", Score: 8, Notes: "Lovely"}))
		var sum int64
		for _, m := range ms {
			sum += m.Minutes
			y := fuzzy.Date(m.Month).Year()
			years[y] = append(years[y], SteamMonth{AppID: app, Month: m.Month, Minutes: m.Minutes, Sessions: 1})
		}
		owned = append(owned, SteamOwned{AppID: app, Name: name, Minutes: sum})
	}
	check(t, c.s.SaveSteamGames(c.ctx, c.u, owned, c.now))
	for y, ms := range years {
		check(t, c.s.SaveSteamYear(c.ctx, c.u, steamA, y, ms, c.now))
	}
	return c, entries
}

func (c *playClock) found(dismissed bool) string {
	c.t.Helper()
	h := must[SteamHealth](c.t)(c.s.SteamHealth(c.ctx, c.u, dismissed, func(string) Window { return Window{} }))
	out := fmt.Sprintf("fill %d", h.Fill)
	for _, check := range []string{HealthPlaytime, HealthSteamDates, HealthSplit} {
		out += " " + check + ":"
		for _, g := range h.Games[check] {
			out += g.Work.Title + ","
		}
	}
	return out
}

func (c *playClock) logged(entry int64) string {
	c.t.Helper()
	out := ""
	for _, p := range must[[]Pass](c.t)(c.s.Passes(c.ctx, c.u, entry)) {
		out += fmt.Sprintf("[%s %s–%s %v %s %s %d]", p.Status, p.Started, p.Finished, p.Hours, p.Service, p.Platform, p.Score)
	}
	return out
}

func TestSteamHealthFixes(t *testing.T) {
	t.Parallel()
	c, e := healthFor(t, map[string][]playedMonth{"Fog Lamp": months("2024-02", 90), "Ridge Runner": months("2024-02", 120, "2024-11", 60)})
	other := user(t, c.s, "sam@example.com")
	const all = "fill 2 playtime:Fog Lamp,Ridge Runner, steam_dates:Fog Lamp,Ridge Runner, split:Ridge Runner,"
	if got := c.found(false); got != all {
		t.Fatalf("found %s", got)
	}
	bare := c.logged(e["Fog Lamp"]) + c.logged(e["Ridge Runner"])

	done := must[Changed](t)(c.s.FillSteamHours(c.ctx, c.u))
	if got := c.logged(e["Fog Lamp"]) + c.logged(e["Ridge Runner"]); done.Entries != 2 || got != "[done – 1.5 steam PC 8][done – 3 steam PC 8]" {
		t.Errorf("filled in %d: %s", done.Entries, got)
	}
	if again := must[Changed](t)(c.s.FillSteamHours(c.ctx, c.u)); again != (Changed{}) {
		t.Errorf("filled in again: %+v", again)
	}
	if err := c.s.UndoRange(c.ctx, other, done.From, done.To); err != ErrNotFound {
		t.Errorf("someone else's undo: %v", err)
	}
	check(t, c.s.UndoRange(c.ctx, c.u, done.From, done.To))
	if got := c.logged(e["Fog Lamp"]) + c.logged(e["Ridge Runner"]); got != bare || c.found(false) != all {
		t.Errorf("undone: %s, %s", got, c.found(false))
	}

	fog := SteamDates{"2024-02", "2024-02"}
	if err := c.s.FillSteamDates(c.ctx, c.u, e["Fog Lamp"], SteamDates{"2024-02", "2024-03"}); err != ErrStale {
		t.Errorf("dates that aren't Steam's: %v", err)
	}
	if err := c.s.FillSteamDates(c.ctx, other, e["Fog Lamp"], fog); err != ErrNotFound {
		t.Errorf("someone else's dates: %v", err)
	}
	check(t, c.s.FillSteamDates(c.ctx, c.u, e["Fog Lamp"], fog))
	if got := c.logged(e["Fog Lamp"]); got != "[done 2024-02–2024-02 0   8]" {
		t.Errorf("dated: %s", got)
	}
	if err := c.s.FillSteamDates(c.ctx, c.u, e["Fog Lamp"], fog); err != ErrNotFound {
		t.Errorf("dated again: %v", err)
	}

	if err := c.s.SplitPlaythrough(c.ctx, c.u, e["Fog Lamp"], ""); err != ErrNotFound {
		t.Errorf("split with no break: %v", err)
	}
	before := must[int64](t)(c.s.LastChange(c.ctx, c.u, e["Ridge Runner"]))
	if err := c.s.SplitPlaythrough(c.ctx, c.u, e["Ridge Runner"], "2024-02 2024-02 9 2024-11 2024-11 1"); err != ErrStale {
		t.Errorf("split as it isn't: %v", err)
	}
	check(t, c.s.SplitPlaythrough(c.ctx, c.u, e["Ridge Runner"], "2024-02 2024-02 2 2024-11 2024-11 1"))
	if got := c.logged(e["Ridge Runner"]); got != "[done 2024-11–2024-11 1 steam PC 0][done 2024-02–2024-02 2 steam PC 8]" {
		t.Errorf("split: %s", got)
	}
	if got := c.found(false); got != "fill 1 playtime:Fog Lamp, steam_dates: split:" {
		t.Errorf("after the fixes %s", got)
	}
	check(t, c.s.UndoChanges(c.ctx, c.u, e["Ridge Runner"], before+1, must[int64](t)(c.s.LastChange(c.ctx, c.u, e["Ridge Runner"]))))
	if got := c.logged(e["Ridge Runner"]); got != "[done – 0   8]" {
		t.Errorf("split undone: %s", got)
	}
}

// The sync after a fix counts the play it finds once.
func TestSteamHealthThenSync(t *testing.T) {
	t.Parallel()
	// A sync saw 10 hours; the playthrough is logged 5 hours later.
	logged := func(hours float64) (*playClock, int64) {
		c := newPlayClock(t, 600)
		month := playStart.Format("2006-01")
		check(t, c.s.SaveSteamYear(c.ctx, c.u, steamA, 2030, []SteamMonth{{AppID: 1, Month: "2030-02", Minutes: 360}}, c.now))
		check(t, c.s.SaveSteamYear(c.ctx, c.u, steamA, playStart.Year(), []SteamMonth{{AppID: 1, Month: month, Minutes: 240}}, c.now))
		c.now = c.now.Add(5 * time.Hour)
		id := c.log(PassInput{Status: "done", Finished: fuzzy.Date(month), Service: ServiceSteam, Hours: hours})
		return c, id
	}
	split := func(c *playClock) (from, to int64) {
		from = must[int64](t)(c.s.LastChange(c.ctx, c.u, c.entry))
		x := must[PlaySplit](t)(c.s.SteamSplit(c.ctx, c.u, c.entry))
		check(t, c.onClock(func() error { return c.s.SplitPlaythrough(c.ctx, c.u, c.entry, x.Shown()) }))
		return from + 1, must[int64](t)(c.s.LastChange(c.ctx, c.u, c.entry))
	}
	sum := func(c *playClock) (minutes int64) {
		for _, p := range must[[]Pass](t)(c.s.Passes(c.ctx, c.u, c.entry)) {
			minutes += inMinutes(p.Hours)
		}
		return minutes
	}
	sync := func(c *playClock, minutes int64, ago time.Duration) {
		c.now = playStart
		c.plays(minutes, ago)
	}

	typed := func(c *playClock) (n int) {
		check(t, c.s.DB.QueryRowContext(c.ctx, `SELECT count(hours_typed_at) FROM passes WHERE entry_id = ?`, c.entry).Scan(&n))
		return n
	}

	for hours, want := range map[float64]int{9: 0, 10: 0, 11: 2} {
		c, _ := logged(hours)
		split(c)
		if got := typed(c); got != want {
			t.Errorf("%v hours split: %d are the user's, want %d", hours, got, want)
		}
	}

	c, _ := logged(11)
	split(c)
	sync(c, 60, 2*time.Hour)
	if got := sum(c); got != 660 {
		t.Errorf("typed with the hour the sync finds, split: %d minutes", got)
	}

	c, _ = logged(9)
	split(c)
	sync(c, 60, 2*time.Hour)
	if got := sum(c); got != 660 {
		t.Errorf("split into Steam's hours: %d minutes", got)
	}

	c, id := logged(10)
	c.now = playStart.Add(5 * time.Hour)
	c.edit(id, func(in *PassInput) { in.Hours = 0 })
	must[Changed](t)(c.s.FillSteamHours(c.ctx, c.u))
	sync(c, 90, 2*time.Hour)
	if got := sum(c); got != 690 {
		t.Errorf("cleared and filled in: %d minutes", got)
	}

	c, _ = logged(10)
	check(t, c.s.SetBacklog(c.ctx, c.u, c.entry, true))
	from, to := split(c)
	if e := must[Entry](t)(c.s.Entry(c.ctx, c.u, c.entry)); !e.InBacklog {
		t.Error("the split took it off the backlog")
	}
	sync(c, 90, 2*time.Hour)
	before := c.logged(c.entry)
	if err := c.s.UndoChanges(c.ctx, c.u, c.entry, from, to); err == nil || c.logged(c.entry) != before {
		t.Errorf("undid the split of hours that grew: %v, %s", err, c.logged(c.entry))
	}
}

func TestSteamHealthOrder(t *testing.T) {
	t.Parallel()
	c, e := healthFor(t, map[string][]playedMonth{"Fog Lamp": months("2024-02", 90), "Ridge Runner": months("2024-02", 120), "Tin Harbour": months("2024-02", 120)})
	for _, title := range []string{"Ridge Runner", "Tin Harbour"} {
		id := must[[]Pass](t)(c.s.Passes(c.ctx, c.u, e[title]))[0].ID
		c.edit(id, func(in *PassInput) { in.Hours = 9 })
	}
	if got := c.found(false); got != "fill 1 playtime:Ridge Runner,Tin Harbour,Fog Lamp, steam_dates:Fog Lamp,Ridge Runner,Tin Harbour, split:" {
		t.Errorf("found %s", got)
	}
}

// A game on Steam twice, such as a remaster given with it, is played in
// the months of both.
func TestSteamHealthTwoApps(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 0)
	id := must[int64](t)(c.s.AddEntry(c.ctx, c.u, NewEntry{Type: "game", Title: "Fog Lamp", ExternalIDs: map[string]any{"steam": "11", "igdb": 500}}))
	must[int64](t)(c.s.AddPass(c.ctx, c.u, id, PassInput{Status: "done"}))
	check(t, c.s.SaveSteamGames(c.ctx, c.u, []SteamOwned{{AppID: 11, Name: "Fog Lamp", Minutes: 100}, {AppID: 12, Name: "Fog Lamp Remastered", Minutes: 50}}, c.now))
	must[sql.Result](t)(c.s.DB.ExecContext(c.ctx, `UPDATE steam_games SET igdb_id = 500 WHERE app_id = 12`))
	check(t, c.s.SaveSteamYear(c.ctx, c.u, steamA, 2024, []SteamMonth{{AppID: 11, Month: "2024-02", Minutes: 70}, {AppID: 12, Month: "2024-02", Minutes: 50}, {AppID: 11, Month: "2024-03", Minutes: 30}}, c.now))
	g := must[steamGame](t)(c.s.steamGameOf(c.ctx, c.u, id))
	if want := months("2024-02", 120, "2024-03", 30); g.minutes != 150 || !slices.Equal(g.months, want) {
		t.Errorf("%d minutes, in %v; want %v", g.minutes, g.months, want)
	}
}

func TestSteamHealthDismissed(t *testing.T) {
	t.Parallel()
	c, e := healthFor(t, map[string][]playedMonth{"Fog Lamp": months("2024-02", 90), "Ridge Runner": months("2024-02", 120, "2024-11", 60)})
	for _, k := range []string{HealthPlaytime, HealthSteamDates, HealthSplit} {
		about := must[[]string](t)(c.s.DismissHealth(c.ctx, c.u, "2035-03-01", k, e["Ridge Runner"], 0))
		if len(about) != 1 || about[0] != "Ridge Runner" {
			t.Errorf("dismissed %s: %v", k, about)
		}
	}
	if _, err := c.s.DismissHealth(c.ctx, c.u, "2035-03-01", HealthSplit, e["Fog Lamp"], 0); err != ErrNotFound {
		t.Errorf("dismissed what isn't there: %v", err)
	}
	const left, gone = "fill 1 playtime:Fog Lamp, steam_dates:Fog Lamp, split:", "fill 1 playtime:Ridge Runner, steam_dates:Ridge Runner, split:Ridge Runner,"
	if o, d := c.found(false), c.found(true); o != left || d != gone {
		t.Errorf("open %s, dismissed %s", o, d)
	}
	if n := must[Changed](t)(c.s.FillSteamHours(c.ctx, c.u)); n.Entries != 1 || c.logged(e["Ridge Runner"]) != "[done – 0   8]" {
		t.Errorf("filled in %d, the dismissed one too: %s", n.Entries, c.logged(e["Ridge Runner"]))
	}
	must[[]string](t)(c.s.RestoreHealth(c.ctx, c.u, "2035-03-01", HealthSplit, e["Ridge Runner"], 0))
	if got := c.found(false); got != "fill 0 playtime: steam_dates:Fog Lamp, split:Ridge Runner," {
		t.Errorf("shown again: %s", got)
	}
}

// What waits, or was skipped, isn't missing from the hours logged.
func TestSteamHealthWaiting(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 600)
	c.log(PassInput{Status: "done", Service: ServiceSteam, Hours: 10})
	c.plays(90, time.Hour)
	if got := c.found(false); got != "fill 0 playtime: steam_dates: split:" {
		t.Errorf("while it waits: %s", got)
	}
	check(t, c.s.SkipSteamPlay(c.ctx, c.u, c.entry))
	if got := c.found(false); got != "fill 0 playtime: steam_dates: split:" {
		t.Errorf("skipped: %s", got)
	}
}

func TestSteamHealthMerged(t *testing.T) {
	t.Parallel()
	c, e := healthFor(t, map[string][]playedMonth{"Fog Lamp": months("2024-02", 90), "Ridge Runner": nil})
	must[[]string](t)(c.s.DismissHealth(c.ctx, c.u, "2035-03-01", HealthPlaytime, e["Fog Lamp"], 0))
	check(t, c.s.tx(c.ctx, func(tx *sql.Tx) error { return mergeEntry(c.ctx, tx, e["Ridge Runner"], e["Fog Lamp"]) }))
	gone := must[map[[2]int64]string](t)(c.s.healthDismissed(c.ctx, c.u, HealthPlaytime))
	if _, ok := gone[pairKey(e["Ridge Runner"], 0)]; !ok || len(gone) != 1 {
		t.Errorf("dismissed after the merge: %v", gone)
	}
}

func TestHealthGame(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 180)
	for _, service := range []string{"gog", ServiceSteam} {
		c.log(PassInput{Status: "done", Service: service, Hours: 1})
		h := must[SteamHealth](t)(c.s.SteamHealth(c.ctx, c.u, false, func(string) Window { return Window{} }))
		g := h.Games[HealthPlaytime]
		want := HealthGame{Steam: 3, OnSteam: service == ServiceSteam}
		if want.OnSteam {
			want.Logged = 1
		}
		if len(g) != 1 || g[0].Steam != want.Steam || g[0].Logged != want.Logged || g[0].OnSteam != want.OnSteam {
			t.Errorf("with one on %s: %+v", service, g)
		}
	}
}
