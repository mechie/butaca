package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// playClock is a user with one Steam game, on a clock of the test's own:
// what the store stamps on playthroughs is moved to it after each change.
type playClock struct {
	t     *testing.T
	s     *Store
	ctx   context.Context
	u     int64
	entry int64
	now   time.Time
	total int64
}

var playStart = time.Date(2035, 3, 1, 12, 0, 0, 0, time.UTC)

func newPlayClock(t *testing.T, total int64) *playClock {
	t.Helper()
	s := newStore(t)
	c := &playClock{t: t, s: s, ctx: t.Context(), u: user(t, s, "alex@example.com"), now: playStart, total: total}
	check(t, s.SetSteamID(c.ctx, c.u, steamA))
	c.entry = must[int64](t)(s.AddEntry(c.ctx, c.u, NewEntry{Type: "game", Title: "Orbit Gardener", ExternalIDs: map[string]any{"steam": "1"}}))
	c.save(time.Time{})
	return c
}

func (c *playClock) save(last time.Time) {
	c.t.Helper()
	check(c.t, c.s.SaveSteamGames(c.ctx, c.u, []SteamOwned{{AppID: 1, Name: "Orbit Gardener", Minutes: c.total, LastPlayed: last}}, c.now))
}

// plays has a sync six hours on see minutes more, last played ago before it.
func (c *playClock) plays(minutes int64, ago time.Duration) {
	c.t.Helper()
	c.now = c.now.Add(6 * time.Hour)
	c.total += minutes
	c.save(c.now.Add(-ago))
	must[int](c.t)(c.s.SettleSteamPlay(c.ctx, c.u))
}

// onClock moves what a change just stamped to the test's clock, in the
// change log too.
func (c *playClock) onClock(change func() error) error {
	c.t.Helper()
	last := func() (id int64) {
		check(c.t, c.s.DB.QueryRowContext(c.ctx, `SELECT coalesce(max(id), 0) FROM change_log`).Scan(&id))
		return id
	}
	from := last()
	err := change()
	to := last()
	at := ts(c.now)
	for _, col := range []string{"created_at", "stopped_at", "hours_typed_at"} {
		must[sql.Result](c.t)(c.s.DB.ExecContext(c.ctx, `UPDATE passes SET `+col+` = ? WHERE `+col+` < '2034'`, at))
		must[sql.Result](c.t)(c.s.DB.ExecContext(c.ctx, `DELETE FROM change_log WHERE id > ?`, to))
		for _, side := range []string{"before", "after"} {
			must[sql.Result](c.t)(c.s.DB.ExecContext(c.ctx, `UPDATE change_log SET `+side+` = json_set(`+side+`, '$.`+col+`', ?)
				WHERE id > ? AND table_name = 'passes' AND `+side+` ->> '`+col+`' < '2034'`, at, from))
		}
	}
	return err
}

func (c *playClock) log(in PassInput) int64 {
	c.t.Helper()
	var id int64
	check(c.t, c.onClock(func() (err error) { id, err = c.s.AddPass(c.ctx, c.u, c.entry, in); return err }))
	c.now = c.now.Add(time.Hour)
	return id
}

func (c *playClock) status(id int64, status string) {
	c.t.Helper()
	check(c.t, c.onClock(func() error { return c.s.SetPassStatus(c.ctx, c.u, id, status, "") }))
	c.now = c.now.Add(time.Hour)
}

func (c *playClock) edit(id int64, change func(*PassInput)) {
	c.t.Helper()
	in := must[Pass](c.t)(c.s.Pass(c.ctx, c.u, id)).Input()
	change(&in)
	check(c.t, c.onClock(func() error { return c.s.UpdatePass(c.ctx, c.u, id, in) }))
	c.now = c.now.Add(time.Hour)
}

// minutes is what a playthrough's hours come to.
func (c *playClock) minutes(id int64) int64 {
	c.t.Helper()
	var h float64
	check(c.t, c.s.DB.QueryRowContext(c.ctx, `SELECT coalesce(hours, 0) FROM passes WHERE id = ?`, id).Scan(&h))
	return int64(math.Round(h * 60))
}

// offer is what waits, as "kind minutes", or "".
func (c *playClock) offer() string {
	c.t.Helper()
	o, ok, err := c.s.SteamPlayOffer(c.ctx, c.u, c.entry)
	check(c.t, err)
	all := must[[]PlayOffer](c.t)(c.s.SteamPlayOffers(c.ctx, c.u))
	if !ok {
		if len(all) != 0 {
			c.t.Fatalf("the inbox offers %+v, the entry nothing", all)
		}
		return ""
	}
	if len(all) != 1 || all[0].Kind != o.Kind || all[0].Minutes != o.Minutes {
		c.t.Fatalf("the inbox offers %+v, the entry %+v", all, o)
	}
	return fmt.Sprint(o.Kind, " ", o.Minutes)
}

func (c *playClock) states() string {
	c.t.Helper()
	return strings.Join(must[[]string](c.t)(queryList(c.ctx, c.s.DB, scanOne[string],
		`SELECT state || ' ' || minutes || coalesce(' ' || pass_id, '') FROM steam_playtime ORDER BY seen_at, id`)), ", ")
}

func (c *playClock) want(what, offer string, minutes map[int64]int64) {
	c.t.Helper()
	if got := c.offer(); got != offer {
		c.t.Errorf("%s: offers %q, want %q (%s)", what, got, offer, c.states())
	}
	for id, want := range minutes {
		if got := c.minutes(id); got != want {
			c.t.Errorf("%s: playthrough %d has %d minutes, want %d (%s)", what, id, got, want, c.states())
		}
	}
}

// tap runs an answer and returns its toast's Undo.
func (c *playClock) tap(answer func() error) (undo func() error) {
	c.t.Helper()
	from := must[int64](c.t)(c.s.LastChange(c.ctx, c.u, c.entry)) + 1
	check(c.t, c.onClock(answer))
	to := must[int64](c.t)(c.s.LastChange(c.ctx, c.u, c.entry))
	return func() error { return c.s.UndoChanges(c.ctx, c.u, c.entry, from, to) }
}

var steamPlaying = PassInput{Status: "in_progress", Service: ServiceSteam, Hours: 5}

func TestPlayGoesToTheOneOpen(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	p := c.log(steamPlaying)
	c.plays(61, time.Hour)
	c.want("in progress", "", map[int64]int64{p: 361})
	c.plays(1, time.Hour)
	c.want("a minute more", "", map[int64]int64{p: 362})
	if n := must[int](t)(c.s.SettleSteamPlay(c.ctx, c.u)); n != 0 {
		t.Errorf("settled %d with nothing new", n)
	}

	// Finished since it was last played.
	c.status(p, "done")
	c.plays(30, 7*time.Hour)
	c.want("played before it was finished", "", map[int64]int64{p: 392})
	c.plays(30, time.Hour)
	c.want("played after", "finished 30", map[int64]int64{p: 392})

	// A new one takes what comes from then on, and what waited is in its
	// typed hours.
	q := c.log(steamPlaying)
	c.want("started again", "", map[int64]int64{p: 392, q: 300})
	c.plays(20, time.Hour)
	c.want("and played", "", map[int64]int64{p: 392, q: 320})
}

func TestPlayOffers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		passes []PassInput
		offer  string
	}{
		{"no playthrough", nil, "none 45"},
		{"two on Steam", []PassInput{steamPlaying, steamPlaying}, "choose 45"},
		{"one on Steam, one elsewhere", []PassInput{steamPlaying, {Status: "in_progress", Service: "gog"}}, ""},
		{"no service", []PassInput{{Status: "in_progress"}}, "mark 45"},
		{"two with none", []PassInput{{Status: "in_progress"}, {Status: "in_progress"}}, "choose 45"},
		{"paused", []PassInput{{Status: "paused", Service: ServiceSteam}}, "paused 45"},
		{"paused elsewhere", []PassInput{{Status: "paused", Service: "gog"}}, "finished 45"},
		{"elsewhere", []PassInput{{Status: "in_progress", Service: "gog"}}, "other 45"},
		{"finished", []PassInput{{Status: "done", Service: ServiceSteam}}, "finished 45"},
		{"given up", []PassInput{{Status: "dropped"}}, "finished 45"},
		{"finished and paused", []PassInput{{Status: "done", Service: ServiceSteam}, {Status: "paused", Service: ServiceSteam}}, "paused 45"},
	} {
		c := newPlayClock(t, 6000)
		for _, in := range tc.passes {
			c.log(in)
		}
		c.plays(45, time.Hour)
		c.want(tc.name, tc.offer, nil)
	}
}

func TestPlayOfferDetails(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	c.plays(6, 2*time.Hour)
	c.want("under ten minutes", "", nil)
	since := playStart
	c.plays(4, 3*time.Hour)
	c.want("ten", "none 10", nil)
	o, _, err := c.s.SteamPlayOffer(c.ctx, c.u, c.entry)
	check(t, err)
	if !o.Since.Equal(since) || !o.LastPlayed.Equal(c.now.Add(-3*time.Hour)) || o.AppID != 1 || o.Pass.ID != 0 {
		t.Errorf("offer %+v", o)
	}

	done := c.log(PassInput{Status: "done", Service: ServiceSteam, Hours: 8, Finished: fuzzy.DayOf(c.now.AddDate(0, -2, 0))})
	other := c.log(PassInput{Status: "done", Service: "gog", Finished: fuzzy.DayOf(c.now.AddDate(0, -1, 0))})
	c.want("over before the play", "finished 10", map[int64]int64{done: 480, other: 0})
	if o, _, err = c.s.SteamPlayOffer(c.ctx, c.u, c.entry); err != nil || o.Pass.ID != done {
		t.Errorf("the last one on Steam: %+v, %v", o.Pass, err)
	}
	a, b := c.log(PassInput{Status: "in_progress", Service: ServiceSteam, Started: "2035-03-01"}), int64(0)
	c.want("its hours not typed", "", map[int64]int64{a: 10})
	b = c.log(PassInput{Status: "in_progress", Service: ServiceSteam, Started: "2035-03-01"})
	c.plays(50, time.Hour)
	if o, _, err = c.s.SteamPlayOffer(c.ctx, c.u, c.entry); err != nil || len(o.Open) != 2 || o.WithPlay(o.Open[slices.IndexFunc(o.Open, func(p Pass) bool { return p.ID == a })]) != 1 {
		t.Errorf("chooser %+v, %v", o.Open, err)
	}
	check(t, c.s.AddSteamPlay(c.ctx, c.u, c.entry, b, false))
	c.want("chosen", "", map[int64]int64{a: 10, b: 50, done: 480})
}

func TestPlayAnswersAndUndo(t *testing.T) {
	t.Parallel()
	setup := func(in PassInput) (*playClock, int64) {
		c := newPlayClock(t, 6000)
		p := c.log(in)
		c.plays(40, time.Hour)
		c.plays(5, time.Hour)
		return c, p
	}
	paused := PassInput{Status: "paused", Service: ServiceSteam, Hours: 5}
	answers := map[string]struct {
		in      PassInput
		answer  func(c *playClock, p int64) error
		minutes int64
		status  string
	}{
		"resume":   {paused, func(c *playClock, p int64) error { return c.s.AddSteamPlay(c.ctx, c.u, c.entry, p, true) }, 345, "in_progress"},
		"just add": {paused, func(c *playClock, p int64) error { return c.s.AddSteamPlay(c.ctx, c.u, c.entry, p, false) }, 345, "paused"},
		"skip":     {paused, func(c *playClock, _ int64) error { return c.s.SkipSteamPlay(c.ctx, c.u, c.entry) }, 300, "paused"},
		"new": {paused, func(c *playClock, _ int64) error {
			_, err := c.s.NewSteamPlaythrough(c.ctx, c.u, c.entry, "2035-03-01")
			return err
		}, 300, "paused"},
		"mark": {PassInput{Status: "in_progress", Hours: 5}, func(c *playClock, p int64) error {
			return c.s.AddSteamPlay(c.ctx, c.u, c.entry, p, false)
		}, 345, "in_progress"},
	}
	for name, a := range answers {
		c, p := setup(a.in)
		before, states := c.offer(), c.states()
		undo := c.tap(func() error { return a.answer(c, p) })
		c.want(name, "", map[int64]int64{p: a.minutes})
		if got := must[Pass](t)(c.s.Pass(c.ctx, c.u, p)); got.Status != a.status {
			t.Errorf("%s: %s", name, got.Status)
		}
		if err := a.answer(c, p); !errors.Is(err, ErrNoPlay) {
			t.Errorf("%s twice: %v", name, err)
		}
		check(t, undo())
		c.want(name+" undone", before, map[int64]int64{p: 300})
		if c.states() != states {
			t.Errorf("%s undone: %s, want %s", name, c.states(), states)
		}
		// Again, undone from the history page.
		if name == "skip" {
			continue
		}
		c.tap(func() error { return a.answer(c, p) })
		for _, h := range must[[]Change](t)(c.s.History(c.ctx, c.u, c.entry)) {
			if h.Table == "steam_playtime" {
				t.Fatal("the history shows steam_playtime")
			}
			if h.Undoable && !h.Superseded {
				check(t, c.s.UndoChange(c.ctx, c.u, c.entry, h.ID))
				break
			}
		}
		c.want(name+" undone from the history", before, map[int64]int64{p: 300})
	}
}

func TestPlayNewPlaythrough(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	c.log(PassInput{Status: "done", Service: ServiceSteam, Hours: 5})
	c.plays(40, time.Hour)
	var id int64
	check(t, c.onClock(func() (err error) { id, err = c.s.NewSteamPlaythrough(c.ctx, c.u, c.entry, "2035-03-01"); return err }))
	p := must[Pass](t)(c.s.Pass(c.ctx, c.u, id))
	if p.Status != "in_progress" || p.Started != "2035-03-01" || p.Service != ServiceSteam || p.Platform != SteamPlatform {
		t.Errorf("new playthrough %+v", p)
	}
	// Its hours came from Steam, so play before now still to be seen counts.
	c.plays(20, 6*time.Hour)
	c.want("play seen late", "", map[int64]int64{id: 60})
}

// A new playthrough undone is in the Trash without the play, which waits
// again: put back, it doesn't count it twice.
func TestPlayNewUndoneAndRestored(t *testing.T) {
	t.Parallel()
	for _, fromHistory := range []bool{false, true} {
		c := newPlayClock(t, 6000)
		done := c.log(PassInput{Status: "done", Service: ServiceSteam, Hours: 5})
		c.plays(40, time.Hour)
		var id int64
		undo := c.tap(func() (err error) { id, err = c.s.NewSteamPlaythrough(c.ctx, c.u, c.entry, ""); return err })
		if fromHistory {
			for _, h := range must[[]Change](t)(c.s.History(c.ctx, c.u, c.entry)) {
				if h.Table == "passes" {
					undo = func() error { return c.s.UndoChange(c.ctx, c.u, c.entry, h.ID) }
					break
				}
			}
		}
		check(t, undo())
		c.want("undone", "finished 40", map[int64]int64{done: 300, id: 0})
		check(t, c.s.Restore(c.ctx, c.u, "pass", id))
		must[int](t)(c.s.SettleSteamPlay(c.ctx, c.u))
		if got := c.minutes(id); got != 40 {
			t.Errorf("from the history %v: restored with %d minutes (%s)", fromHistory, got, c.states())
		}
	}
}

func TestPlayUndoneFromAddedStays(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	p := c.log(steamPlaying)
	c.plays(60, time.Hour)
	h := must[[]Change](t)(c.s.History(c.ctx, c.u, c.entry))[0]
	check(t, c.s.UndoChange(c.ctx, c.u, c.entry, h.ID))
	must[int](t)(c.s.SettleSteamPlay(c.ctx, c.u))
	c.want("undone", "", map[int64]int64{p: 300})
	c.plays(10, time.Hour)
	c.want("and played on", "", map[int64]int64{p: 310})
}

func TestPlayTotals(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 600)
	c.log(PassInput{Status: "done", Service: "gog"})
	c.plays(100, time.Hour)
	check(t, c.s.SkipSteamPlay(c.ctx, c.u, c.entry))
	if h := must[float64](t)(c.s.SteamHours(c.ctx, c.u, c.entry)); h != 10 {
		t.Errorf("Steam's total %v hours with some skipped, want 10", h)
	}
	p := c.log(PassInput{Status: "in_progress", Service: ServiceSteam})
	must[int](t)(c.s.SettleSteamPlay(c.ctx, c.u))
	c.want("its only one on Steam", "", map[int64]int64{p: 600})
	c.plays(30, time.Hour)
	c.want("and played", "", map[int64]int64{p: 630})
	c.edit(p, func(in *PassInput) { in.Hours = 0 })
	must[int](t)(c.s.SettleSteamPlay(c.ctx, c.u))
	c.want("hours cleared", "", map[int64]int64{p: 0})
}

func TestPlayBacklog(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 600)
	c.plays(30, time.Hour)
	undo := c.tap(func() error { return c.s.SetBacklog(c.ctx, c.u, c.entry, true) })
	c.want("on the backlog", "", nil)
	check(t, undo())
	c.want("off it", "none 30", nil)
	check(t, c.s.SetBacklog(c.ctx, c.u, c.entry, true))
	c.plays(1, time.Hour)
	c.want("played more", "none 31", nil)
}

// A game added straight to the backlog isn't offered for what was played
// before; one just added to the library is.
func TestPlayAddedToBacklog(t *testing.T) {
	t.Parallel()
	for _, backlog := range []bool{true, false} {
		c := newPlayClock(t, 600)
		c.now = c.now.Add(6 * time.Hour)
		owned := func(minutes int64) []SteamOwned {
			return []SteamOwned{{AppID: 1, Name: "Orbit Gardener", Minutes: 600}, {AppID: 2, Name: "Ridge Runner", Minutes: minutes},
				{AppID: 3, Name: "Fog Lamp", Minutes: minutes}}
		}
		check(t, c.s.SaveSteamGames(c.ctx, c.u, owned(30), c.now))
		check(t, c.s.SetSteamMatches(c.ctx, c.u, []int64{3}, map[int64]SteamMatch{3: {Game: 900}}, c.now))
		must[int64](t)(c.s.AddEntry(c.ctx, c.u, NewEntry{Type: "game", Title: "Ridge Runner", Backlog: backlog, ExternalIDs: map[string]any{"steam": "2"}}))
		must[Added](t)(c.s.AddFromCatalog(c.ctx, c.u, CatalogWork{Type: "game", Title: "Fog Lamp", Source: "igdb", ExternalIDs: map[string]any{"igdb": int64(900)}}, backlog))
		want := 2
		if backlog {
			want = 0
		}
		if got := must[[]PlayOffer](t)(c.s.SteamPlayOffers(c.ctx, c.u)); len(got) != want {
			t.Errorf("backlog %v: %d offered, want %d", backlog, len(got), want)
		}
		c.now = c.now.Add(6 * time.Hour)
		check(t, c.s.SaveSteamGames(c.ctx, c.u, owned(31), c.now))
		if got := must[[]PlayOffer](t)(c.s.SteamPlayOffers(c.ctx, c.u)); len(got) != 2 {
			t.Errorf("backlog %v, played more: %d offered, want 2", backlog, len(got))
		}
	}
}

func TestPlayTypedHours(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	p := c.log(PassInput{Status: "paused", Service: ServiceSteam, Hours: 5})
	c.plays(40, time.Hour)
	c.edit(p, func(in *PassInput) { in.Notes = "on hold" })
	c.want("another field", "paused 40", map[int64]int64{p: 300})
	c.edit(p, func(in *PassInput) { in.Hours = 9 })
	c.want("typed", "", map[int64]int64{p: 540})
	c.edit(p, func(in *PassInput) { in.Status, in.Hours = "in_progress", 10 })
	c.plays(25, 7*time.Hour)
	c.want("play before the typing", "", map[int64]int64{p: 600})
	c.plays(25, time.Hour)
	c.want("play after it", "", map[int64]int64{p: 625})
	c.edit(p, func(in *PassInput) { in.Service = "gog" })
	c.want("another service", "", map[int64]int64{p: 625})
	c.plays(15, time.Hour)
	c.want("played on Steam since", "other 15", map[int64]int64{p: 625})
	if err := c.s.AddSteamPlay(c.ctx, c.u, c.entry, p, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("adding to one on GOG: %v", err)
	}

	// Over before the play: hours typed for it since aren't about it.
	d := newPlayClock(t, 6000)
	q := d.log(PassInput{Status: "done", Service: ServiceSteam, Hours: 5, Finished: "2034-12"})
	d.plays(40, time.Hour)
	d.edit(q, func(in *PassInput) { in.Hours = 6 })
	d.want("an old one's hours", "finished 40", map[int64]int64{q: 360})
	d.tap(func() error { return d.s.AddSteamPlay(d.ctx, d.u, d.entry, q, false) })
	d.want("added to it anyway", "", map[int64]int64{q: 400})
}

func TestPlayTypedHoursIncludeEveryStretch(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	p := c.log(PassInput{Status: "paused", Service: ServiceSteam, Hours: 5})
	c.plays(40, time.Hour)
	c.plays(30, time.Hour)
	c.want("played twice", "paused 70", map[int64]int64{p: 300})
	c.edit(p, func(in *PassInput) { in.Hours = 9 })
	c.want("typed", "", map[int64]int64{p: 540})

	d := newPlayClock(t, 6000)
	d.plays(40, time.Hour)
	d.plays(30, time.Hour)
	d.want("played twice", "none 70", nil)
	q := d.log(PassInput{Status: "done", Hours: 8})
	d.want("logged with hours", "", map[int64]int64{q: 480})
}

// Play from before the only playthrough open now started isn't its own.
func TestPlayFromBeforeItStarted(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	old := c.log(PassInput{Status: "done", Service: ServiceSteam, Hours: 5, Finished: "2034-12"})
	start := func(days int) PassInput {
		return PassInput{Status: "in_progress", Service: ServiceSteam, Started: fuzzy.DayOf(c.now.AddDate(0, 0, days))}
	}
	p := c.log(start(3))
	c.plays(45, time.Hour)
	c.want("before it", "finished 45", map[int64]int64{old: 300, p: 0})
	if o, _, _ := c.s.SteamPlayOffer(c.ctx, c.u, c.entry); o.Pass.ID != old {
		t.Errorf("offers to add it to %d, want %d", o.Pass.ID, old)
	}

	c = newPlayClock(t, 6000)
	in := start(3)
	in.Hours = 2
	p = c.log(in)
	c.plays(45, time.Hour)
	c.want("before the only one", "mark 45", map[int64]int64{p: 120})
	check(t, c.s.AddSteamPlay(c.ctx, c.u, c.entry, p, false))
	c.want("added", "", map[int64]int64{p: 165})

	// With no hours, Steam's total isn't its own while that play waits.
	c = newPlayClock(t, 6000)
	p = c.log(start(3))
	c.plays(45, time.Hour)
	c.want("before the only one, with no hours", "mark 45", map[int64]int64{p: 0})
	c.plays(0, 7*time.Hour)
	c.want("at the next sync", "mark 45", map[int64]int64{p: 0})
	c.now = c.now.AddDate(0, 0, 4)
	c.plays(60, time.Hour)
	c.want("played since", "mark 45", map[int64]int64{p: 60})
	check(t, c.s.AddSteamPlay(c.ctx, c.u, c.entry, p, false))
	c.want("and added", "", map[int64]int64{p: 105})

	c = newPlayClock(t, 6000)
	p = c.log(start(3))
	c.plays(45, time.Hour)
	check(t, c.s.AddSteamPlay(c.ctx, c.u, c.entry, p, false))
	c.want("added to one with no hours", "", map[int64]int64{p: 6045})
}

// Steam's total given for another store's playthrough is as typed: put on
// Steam later, play from before then isn't added again.
func TestPlayTotalOnAnotherService(t *testing.T) {
	t.Parallel()
	for name, log := range map[string]func(c *playClock, in PassInput) int64{
		"logged": func(c *playClock, in PassInput) int64 { return c.log(in) },
		"edited": func(c *playClock, in PassInput) int64 {
			id := c.log(PassInput{Status: in.Status, Service: in.Service, Hours: 1})
			c.edit(id, func(p *PassInput) { p.Hours = in.Hours })
			return id
		},
	} {
		c := newPlayClock(t, 6000)
		c.plays(45, 3*time.Hour)
		c.want(name, "none 45", nil)
		p := log(c, PassInput{Status: "in_progress", Service: "gog", Hours: 100.75})
		c.want(name+" on GOG", "other 45", map[int64]int64{p: 6045})
		c.edit(p, func(in *PassInput) { in.Service = ServiceSteam })
		c.want(name+", then on Steam", "", map[int64]int64{p: 6045})
	}
}

// Hours typed in the middle of a stretch: at most the time since is new.
func TestPlayTypedMidway(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		typed   time.Duration // before the sync
		minutes int64
		want    int64
	}{{10 * time.Minute, 130, 10}, {10*time.Minute + time.Second, 130, 11}, {2 * time.Hour, 45, 45}} {
		p := newPlayClock(t, 6000)
		p.now = p.now.Add(6*time.Hour - c.typed)
		id := p.log(PassInput{Status: "in_progress", Service: ServiceSteam, Hours: 5})
		p.now = playStart
		p.plays(c.minutes, 0)
		p.want("typed midway", "", map[int64]int64{id: 300 + c.want})
		if want := fmt.Sprintf("added %d %d", c.minutes, id); p.states() != want {
			t.Errorf("states %s, want %s", p.states(), want)
		}
		added := must[[]Change](t)(p.s.History(p.ctx, p.u, p.entry))[0]
		check(t, p.s.UndoChange(p.ctx, p.u, p.entry, added.ID))
		p.want("undone", "", map[int64]int64{id: 300})
	}
}

// Hours that are Steam's own total aren't typed: play since the sync that
// saw it, but before the logging, is new.
func TestPlayHoursFromSteam(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 600)
	c.now = c.now.Add(3 * time.Hour)
	p := c.log(PassInput{Status: "in_progress", Service: ServiceSteam, Hours: 10})
	c.now = playStart
	c.plays(120, 4*time.Hour)
	c.want("logged with the total", "", map[int64]int64{p: 720})
	c.edit(p, func(in *PassInput) { in.Hours = 5 })
	c.now = c.now.Add(3 * time.Hour)
	c.edit(p, func(in *PassInput) { in.Hours = 12 })
	c.now = c.now.Add(-5 * time.Hour)
	c.plays(30, 4*time.Hour)
	c.want("set back to it", "", map[int64]int64{p: 750})
}

func TestPlayTypingUndone(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	p := c.log(steamPlaying)
	c.now = c.now.Add(4 * time.Hour)
	c.edit(p, func(in *PassInput) { in.Hours = 70 })
	typed := must[[]Change](t)(c.s.History(c.ctx, c.u, c.entry))[0]
	c.now = c.now.Add(-6 * time.Hour)
	c.plays(60, 3*time.Hour)
	c.want("typed after the play", "", map[int64]int64{p: 4200})
	check(t, c.s.UndoChange(c.ctx, c.u, c.entry, typed.ID))
	must[int](t)(c.s.SettleSteamPlay(c.ctx, c.u))
	c.want("undone, and synced", "", map[int64]int64{p: 360})
}

// Play of a Steam account the user no longer has isn't theirs to add.
func TestPlayOfAnotherAccount(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	p := c.log(PassInput{Status: "paused", Service: ServiceSteam, Hours: 5})
	c.plays(120, time.Hour)
	c.want("waits", "paused 120", nil)
	check(t, c.s.SetSteamID(c.ctx, c.u, steamB))
	c.want("another account", "", nil)
	c.status(p, "in_progress")
	c.want("resumed", "", map[int64]int64{p: 300})
	c.status(p, "paused")
	check(t, c.s.SetSteamID(c.ctx, c.u, steamA))
	must[int](t)(c.s.SettleSteamPlay(c.ctx, c.u))
	c.want("back to the first", "", map[int64]int64{p: 420})

	c.plays(0, time.Hour)
	c.plays(40, time.Hour)
	c.want("waits again", "paused 40", nil)
	check(t, c.s.SetBacklog(c.ctx, c.u, c.entry, true))
	check(t, c.s.SetSteamID(c.ctx, c.u, steamB))
	c.plays(0, time.Hour)
	c.plays(15, time.Hour)
	c.want("put off, then the other's", "paused 15", nil)
}

func TestSteamPassOpenAt(t *testing.T) {
	t.Parallel()
	at := time.Date(2035, 3, 10, 14, 0, 0, 0, time.UTC)
	if a, b := playDay(at), playDay(at.Add(-3*time.Hour)); a != "2035-03-10" || b != "2035-03-09" {
		t.Errorf("play days %s, %s", a, b)
	}
	before, after := at.Add(-time.Hour), at.Add(2*time.Hour)
	for started, want := range map[fuzzy.Date]bool{"": false, "2035-03-10": false, "2035-03-11": false, "2035-03-12": true, "2035": false, "2035-04": true} {
		if got := (steamPass{started: started}).startedAfter(at); got != want {
			t.Errorf("started %q: after %v", started, got)
		}
	}
	for name, tc := range map[string]struct {
		p          steamPass
		open, over bool
	}{
		"in progress":                  {steamPass{status: "in_progress", created: before}, true, false},
		"logged since":                 {steamPass{status: "in_progress", created: after}, false, false},
		"logged since, started before": {steamPass{status: "in_progress", created: after, started: "2035-03-10"}, true, false},
		"logged since, started since":  {steamPass{status: "in_progress", created: after, started: "2035-03-11"}, false, false},
		"finished the same day":        {steamPass{status: "done", created: after, stopped: after, finished: "2035-03-10"}, true, false},
		"finished, logged days later":  {steamPass{status: "done", created: at.Add(30 * time.Hour), stopped: at.Add(30 * time.Hour), finished: "2035-03-11"}, false, false},
		"finished the day before":      {steamPass{status: "done", created: before, stopped: after, finished: "2035-03-09"}, false, true},
		"stopped since":                {steamPass{status: "paused", created: before, stopped: after}, true, false},
		"stopped before":               {steamPass{status: "paused", created: before, stopped: before}, false, false},
		"stopped sometime":             {steamPass{status: "paused", created: before}, false, false},
	} {
		if open, over := tc.p.openAt(at), tc.p.overBy(at); open != tc.open || over != tc.over {
			t.Errorf("%s: open %v, over %v", name, open, over)
		}
	}
}

// What a change to the playthroughs does right away with play that waits,
// from two syncs, without another.
func TestPlayAfterAChange(t *testing.T) {
	t.Parallel()
	steam := func(status string, hours float64) PassInput {
		return PassInput{Status: status, Service: ServiceSteam, Hours: hours}
	}
	gog := PassInput{Status: "in_progress", Service: "gog"}
	log := func(in PassInput) func(*playClock, []int64) {
		return func(c *playClock, _ []int64) { c.log(in) }
	}
	edit := func(change func(*PassInput)) func(*playClock, []int64) {
		return func(c *playClock, ids []int64) { c.edit(ids[0], change) }
	}
	hours := func(h float64) func(*playClock, []int64) {
		return edit(func(in *PassInput) { in.Hours = h })
	}
	for name, tc := range map[string]struct {
		before []PassInput
		change func(*playClock, []int64)
		offer  string
		first  int64 // the first playthrough's minutes, of those there are then
	}{
		"logged in progress on Steam":     {nil, log(PassInput{Status: "in_progress", Service: ServiceSteam, Started: "2035-03-01"}), "", 6045},
		"logged in progress, no service":  {nil, log(PassInput{Status: "in_progress"}), "mark 45", 0},
		"logged with hours":               {nil, log(steam("done", 8)), "", 480},
		"logged finished elsewhere":       {nil, log(PassInput{Status: "done", Service: "gog"}), "finished 45", 0},
		"logged finished beside another":  {[]PassInput{gog}, func(c *playClock, _ []int64) { c.log(steam("done", 0)) }, "", 0},
		"hours typed elsewhere":           {[]PassInput{gog}, hours(3), "other 45", 180},
		"hours typed":                     {[]PassInput{steam("paused", 5)}, hours(6), "", 360},
		"hours cleared":                   {[]PassInput{steam("paused", 5)}, hours(0), "paused 45", 0},
		"hours typed for one in progress": {[]PassInput{steam("in_progress", 5), steam("in_progress", 5)}, hours(6), "", 360},
		"hours typed for one paused":      {[]PassInput{steam("paused", 5), steam("paused", 5)}, hours(6), "paused 45", 360},
		"resumed":                         {[]PassInput{steam("paused", 5)}, func(c *playClock, ids []int64) { c.status(ids[0], "in_progress") }, "", 345},
		"resumed with its hours cleared":  {[]PassInput{steam("paused", 5)}, edit(func(in *PassInput) { in.Status, in.Hours = "in_progress", 0 }), "", 45},
		"the other in the Trash": {[]PassInput{steam("in_progress", 5), steam("in_progress", 5)},
			func(c *playClock, ids []int64) { check(c.t, c.s.TrashPass(c.ctx, c.u, ids[1])) }, "", 345},
		"off a backlog it wasn't on": {nil, func(c *playClock, _ []int64) { check(c.t, c.s.SetBacklog(c.ctx, c.u, c.entry, false)) }, "none 45", 0},
		"on the backlog":             {nil, func(c *playClock, _ []int64) { check(c.t, c.s.SetBacklog(c.ctx, c.u, c.entry, true)) }, "", 0},
	} {
		c := newPlayClock(t, 6000)
		ids := []int64{}
		for _, in := range tc.before {
			ids = append(ids, c.log(in))
		}
		c.plays(40, time.Hour)
		c.plays(5, time.Hour)
		tc.change(c, ids)
		want := map[int64]int64{}
		var first int64
		check(t, c.s.DB.QueryRowContext(c.ctx, `SELECT coalesce(min(id), 0) FROM passes`).Scan(&first))
		if first != 0 {
			want[first] = tc.first
		}
		c.want(name, tc.offer, want)
	}
}

func TestSettleSteamPlayCounts(t *testing.T) {
	t.Parallel()
	settle := func(c *playClock) int { t.Helper(); return must[int](t)(c.s.SettleSteamPlay(c.ctx, c.u)) }
	c := newPlayClock(t, 6000)
	p := c.log(steamPlaying)
	c.total += 20
	c.now = c.now.Add(time.Hour)
	c.save(c.now)
	if n := settle(c); n != 1 {
		t.Errorf("settled %d, want 1", n)
	}
	c.want("settled", "", map[int64]int64{p: 320})

	bare := newPlayClock(t, 6000)
	p = bare.log(PassInput{Status: "in_progress", Service: ServiceSteam})
	other := bare.log(PassInput{Status: "in_progress", Service: "gog"})
	if n := settle(bare); n != 1 {
		t.Errorf("settled %d with no hours, want 1", n)
	}
	bare.want("beside one elsewhere", "", map[int64]int64{p: 6000, other: 0})

	unplayed := newPlayClock(t, 0)
	unplayed.log(PassInput{Status: "in_progress", Service: ServiceSteam})
	if n := settle(unplayed); n != 0 {
		t.Errorf("settled %d of a game never played", n)
	}
}

func TestPlayOfferOfSeveralStretches(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	c.plays(40, time.Hour)
	first := c.now.Add(-time.Hour)
	c.plays(5, time.Hour)
	offer := func() PlayOffer {
		t.Helper()
		o, _, err := c.s.SteamPlayOffer(c.ctx, c.u, c.entry)
		check(t, err)
		return o
	}
	if o := offer(); !o.First.Equal(first) || o.Total != 6045 {
		t.Errorf("first played %s of %d minutes", o.First, o.Total)
	}
	if w := must[Waiting](t)(c.s.Waiting(c.ctx, c.u, "2035-03-02", time.UTC)); w.Inbox != 1 {
		t.Errorf("%d in the inbox, want 1", w.Inbox)
	}
	c.log(PassInput{Status: "in_progress"})
	if o := offer(); o.Total != 0 {
		t.Errorf("a total of %d with a playthrough", o.Total)
	}
	c.log(PassInput{Status: "in_progress"})
	if o := offer(); o.Kind != PlayChoose || len(o.Open) != 2 {
		t.Errorf("%s of %d logged since, want both", o.Kind, len(o.Open))
	}
	id := must[int64](t)(c.s.NewSteamPlaythrough(c.ctx, c.u, c.entry, ""))
	c.want("a new one", "", map[int64]int64{id: 45})
}

func TestPlayUndoneAfterMore(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	p := c.log(PassInput{Status: "paused", Service: ServiceSteam, Hours: 5})
	c.plays(40, time.Hour)
	c.plays(5, time.Hour)
	change := func() int64 {
		t.Helper()
		for _, h := range must[[]Change](t)(c.s.History(c.ctx, c.u, c.entry)) {
			if h.Table == "passes" {
				return h.ID
			}
		}
		t.Fatal("no change")
		return 0
	}
	c.tap(func() error { return c.s.AddSteamPlay(c.ctx, c.u, c.entry, p, false) })
	added := change()
	c.edit(p, func(in *PassInput) { in.Hours = 10 })
	if err := c.s.UndoChange(c.ctx, c.u, c.entry, added); err == nil {
		t.Error("undid hours typed over since")
	}
	c.want("typed over", "", map[int64]int64{p: 600})

	// Both syncs' play went to it at once, and stays taken back.
	c = newPlayClock(t, 6000)
	p = c.log(PassInput{Status: "paused", Service: ServiceSteam})
	c.plays(40, time.Hour)
	c.plays(5, time.Hour)
	c.status(p, "in_progress")
	c.want("resumed", "", map[int64]int64{p: 6045})
	check(t, c.s.UndoChange(c.ctx, c.u, c.entry, change()))
	c.want("its hours undone", "", map[int64]int64{p: 0})
	if want := fmt.Sprintf("included 40 %d, included 5 %[1]d", p); c.states() != want {
		t.Errorf("states %s, want %s", c.states(), want)
	}
}

func TestPlayNewUndoneOfSeveral(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	done := c.log(PassInput{Status: "done", Service: ServiceSteam, Hours: 5})
	c.plays(40, time.Hour)
	c.plays(5, time.Hour)
	var id int64
	undo := c.tap(func() (err error) { id, err = c.s.NewSteamPlaythrough(c.ctx, c.u, c.entry, ""); return err })
	check(t, undo())
	c.want("undone", "finished 45", map[int64]int64{done: 300, id: 0})
}

func TestPlayTrashedPlaythrough(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	p := c.log(steamPlaying)
	c.plays(40, time.Hour)
	check(t, c.s.TrashPass(c.ctx, c.u, p))
	c.want("in the Trash", "", map[int64]int64{p: 340})
	c.plays(15, time.Hour)
	c.want("played since", "none 15", map[int64]int64{p: 340})
	check(t, c.s.Restore(c.ctx, c.u, "pass", p))
	c.want("restored", "", map[int64]int64{p: 355})
}

func TestPlaySeenTwiceInASecond(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	p := c.log(steamPlaying)
	c.plays(40, time.Hour)
	c.total += 20
	c.save(c.now)
	must[int](t)(c.s.SettleSteamPlay(c.ctx, c.u))
	c.want("both added", "", map[int64]int64{p: 360})
}

func TestPlayIsTheUsersOwn(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	p := c.log(PassInput{Status: "paused", Service: ServiceSteam})
	c.plays(40, time.Hour)
	other := user(t, c.s, "sam@example.com")
	_, err := c.s.NewSteamPlaythrough(c.ctx, other, c.entry, "")
	for _, err := range []error{err, c.s.AddSteamPlay(c.ctx, other, c.entry, p, true), c.s.SkipSteamPlay(c.ctx, other, c.entry)} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("another user's: %v", err)
		}
	}
	c.want("untouched", "paused 40", nil)
}

// FuzzSteamPlay plays a game at random between syncs (some lost to a
// crash, some answered badly by Steam) and random edits, answers and
// undos, and checks that every minute Steam saw is in one place: waiting,
// skipped, or in the hours of the one playthrough it went to.
func FuzzSteamPlay(f *testing.F) {
	for seed := range uint64(40) {
		r := rand.New(rand.NewPCG(seed, 0x706c6179)) // #nosec G404 -- test programs, not secrets
		prog := make([]byte, 60+r.IntN(200))
		for i := range prog {
			prog[i] = byte(r.Uint32())
		}
		f.Add(prog)
	}
	f.Fuzz(runPlayModel)
}

type playState struct {
	hours, added map[int64]int64 // minutes, by playthrough
	typed        map[int64]string
	rows         string
}

func runPlayModel(t *testing.T, prog []byte) {
	if len(prog) > 400 {
		return
	}
	p := &undoProgram{b: prog}
	start := int64(p.pick(3)*300 + 1) // from 0, old play isn't counted (newPlay)
	c := newPlayClock(t, start)
	var trace []string
	fail := func(format string, args ...any) {
		t.Helper()
		t.Fatalf(format+"\n%s\n%s", append(args, strings.Join(trace, "\n"), c.states())...)
	}
	list := func(q string) []string { return must[[]string](t)(queryList(c.ctx, c.s.DB, scanOne[string], q)) }
	state := func() playState {
		st := playState{hours: map[int64]int64{}, added: map[int64]int64{}, typed: map[int64]string{}}
		for _, id := range must[[]int64](t)(queryList(c.ctx, c.s.DB, scanOne[int64], `SELECT id FROM passes`)) {
			st.hours[id] = c.minutes(id)
			var added int64
			var typed string
			check(t, c.s.DB.QueryRowContext(c.ctx, `SELECT coalesce(sum(added), 0) FROM steam_playtime WHERE pass_id = ?`, id).Scan(&added))
			check(t, c.s.DB.QueryRowContext(c.ctx, `SELECT coalesce(hours_typed_at, '') FROM passes WHERE id = ?`, id).Scan(&typed))
			st.added[id], st.typed[id] = added, typed
		}
		st.rows = strings.Join(append(list(`SELECT concat_ws(' ', id, status, hours, service, platform, started, finished, stopped_at, hours_typed_at, is_repeat) FROM passes WHERE deleted_at IS NULL ORDER BY id`),
			list(`SELECT concat_ws(' ', id, state, minutes, added, pass_id) FROM steam_playtime ORDER BY id`)...), "\n")
		return st
	}
	pass := func(live bool) int64 {
		ids := must[[]int64](t)(queryList(c.ctx, c.s.DB, scanOne[int64], `SELECT id FROM passes WHERE (deleted_at IS NULL) = ? ORDER BY id`, live))
		if len(ids) == 0 {
			return 0
		}
		return pickOf(p, ids)
	}
	date := func() fuzzy.Date {
		return pickOf(p, []fuzzy.Date{"", fuzzy.DayOf(c.now), fuzzy.DayOf(c.now.AddDate(0, 0, -2)), "2034"})
	}
	input := func() PassInput {
		return PassInput{Status: pickOf(p, Statuses), Service: pickOf(p, []string{"", ServiceSteam, ServiceSteam, "gog"}), Hours: float64(p.pick(4)) * 1.5,
			Started: date(), Finished: date(), IsRepeat: p.pick(5) == 0}
	}
	seen := int64(0)
	for !p.done() {
		before := state()
		c.now = c.now.Add(time.Duration(1+p.pick(30)) * time.Hour)
		var what string
		var undo func() error
		tap := func(name string, change func() error) {
			what = name
			from := must[int64](t)(c.s.LastChange(c.ctx, c.u, c.entry)) + 1
			err := c.onClock(change)
			var refused *ValidationError
			if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrNoPlay) && !errors.As(err, &refused) {
				fail("%s: %v", name, err)
			}
			what = fmt.Sprintf("%s: %v", name, err)
			to := must[int64](t)(c.s.LastChange(c.ctx, c.u, c.entry))
			if to >= from {
				undo = func() error { return c.onClock(func() error { return c.s.UndoChanges(c.ctx, c.u, c.entry, from, to) }) }
			}
		}
		switch p.pick(12) {
		case 0, 1, 2, 3:
			minutes := int64(p.pick(200))
			last := c.now.Add(-time.Duration(p.pick(40)) * time.Hour)
			if p.pick(5) == 0 {
				last = time.Time{}
			}
			what = fmt.Sprintf("sync, %d more, last %s", minutes, last.Format(time.DateTime))
			c.total += minutes
			if p.pick(6) == 0 {
				// A bad answer: a total lower than before.
				good := c.total
				c.total = int64(p.pick(int(min(good, 255)) + 1))
				if c.total < good-minutes {
					c.save(time.Time{})
				}
				c.total = good
			}
			c.save(last)
			seen += minutes
			if p.pick(5) > 0 {
				must[int](t)(c.s.SettleSteamPlay(c.ctx, c.u))
			}
		case 4:
			in := input()
			tap(fmt.Sprintf("log %+v", in), func() error { _, err := c.s.AddPass(c.ctx, c.u, c.entry, in); return err })
		case 5:
			id, in := pass(true), input()
			tap(fmt.Sprintf("edit %d %+v", id, in), func() error { return c.s.UpdatePass(c.ctx, c.u, id, in) })
		case 6:
			id, status := pass(true), pickOf(p, Statuses)
			tap(fmt.Sprintf("set %d %s", id, status), func() error { return c.s.SetPassStatus(c.ctx, c.u, id, status, "") })
		case 7:
			if id := pass(true); p.pick(2) == 0 {
				tap(fmt.Sprintf("trash %d", id), func() error { return c.s.TrashPass(c.ctx, c.u, id) })
			} else {
				id = pass(false)
				tap(fmt.Sprintf("restore %d", id), func() error { return c.s.Restore(c.ctx, c.u, "pass", id) })
			}
		case 8:
			id, resume := pass(true), p.pick(2) == 0
			tap(fmt.Sprintf("add to %d, resume %v", id, resume), func() error { return c.s.AddSteamPlay(c.ctx, c.u, c.entry, id, resume) })
		case 9:
			tap("new playthrough", func() error { _, err := c.s.NewSteamPlaythrough(c.ctx, c.u, c.entry, ""); return err })
		case 10:
			if p.pick(2) == 0 {
				tap("skip", func() error { return c.s.SkipSteamPlay(c.ctx, c.u, c.entry) })
			} else {
				tap("backlog", func() error { return c.s.SetBacklog(c.ctx, c.u, c.entry, true) })
			}
		case 11:
			// The newest change in the history, then the next sync.
			for _, h := range must[[]Change](t)(c.s.History(c.ctx, c.u, c.entry)) {
				if !h.Undoable || h.Superseded {
					continue
				}
				what = fmt.Sprintf("undo change %d", h.ID)
				var refused *ValidationError
				if err := c.onClock(func() error { return c.s.UndoChange(c.ctx, c.u, c.entry, h.ID) }); err != nil && !errors.As(err, &refused) {
					fail("%s: %v", what, err)
				}
				break
			}
		}
		trace = append(trace, fmt.Sprintf("%s %s\n    %s", c.now.Format("01-02 15:04"), what, strings.ReplaceAll(state().rows, "\n", "\n    ")))

		after := state()
		for id, h := range after.hours {
			grew, added := h-before.hours[id], after.added[id]-before.added[id]
			_, had := before.hours[id]
			filled := before.hours[id] == 0 && grew >= added && h <= c.total || h == 0 && grew <= added || // Steam's whole total, or it undone
				h == int64(math.Round(must[float64](t)(c.s.SteamHours(c.ctx, c.u, c.entry))*60)) // or it typed
			if grew != added && had && after.typed[id] == before.typed[id] && !filled {
				fail("playthrough %d grew by %d minutes, %d of them added", id, grew, added)
			}
		}
		var rows int64
		check(t, c.s.DB.QueryRowContext(c.ctx, `SELECT coalesce(sum(minutes), 0) FROM steam_playtime`).Scan(&rows))
		if rows != seen {
			fail("Steam saw %d minutes played, %d are kept", seen, rows)
		}
		if bad := list(`SELECT id FROM steam_playtime WHERE (state IN ('added', 'included')) <> (pass_id IS NOT NULL) OR (state = 'added') <> (added > 0) OR added > minutes`); len(bad) > 0 {
			fail("stretches %v are on a playthrough and not, or the other way round", bad)
		}
		c.offer()

		if undo != nil && p.pick(3) == 0 {
			if err := undo(); err != nil {
				fail("undoing it: %v", err)
			}
			if got := state().rows; got != before.rows {
				fail("undone, it's\n%s\nand was\n%s", got, before.rows)
			}
			trace = append(trace, "undone")
		}
		if p.pick(4) == 0 {
			must[int](t)(c.s.SettleSteamPlay(c.ctx, c.u))
			settled := state().rows
			if n := must[int](t)(c.s.SettleSteamPlay(c.ctx, c.u)); n != 0 || state().rows != settled {
				fail("settling twice changed %d", n)
			}
		}
	}
}
