package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/titles"
)

// The checks of what's logged of a game against what Steam knows of it.
// "Not a problem" is for good here: there's no fingerprint, and it goes
// along when entries merge.

const (
	// playGap is how many minutes apart Steam's playtime and the hours
	// logged are when they're listed.
	playGap = 60
	// longBreak is how many months in a row without play may be between
	// two playthroughs.
	longBreak = 6
	// aGlance is how many minutes on the far side of a long break are
	// too few to be part of playing the game.
	aGlance = 60
)

// playedMonth is a month (YYYY-MM) a game was played in.
type playedMonth struct {
	Month   string
	Minutes int64
}

func (m playedMonth) index() int { return fuzzy.Date(m.Month).Year()*12 + fuzzy.Date(m.Month).Month() }

// steamGame is what Steam and the user's playthroughs say of a game they
// track.
type steamGame struct {
	id      int64
	title   string
	minutes int64 // played on Steam, less what was skipped or waits
	passes  []steamPass
	months  []playedMonth // from Steam's Replay, in order
	last    time.Time     // last played; zero: unknown
	waits   bool          // some play waits
}

// computers are the platforms of a playthrough on no service that may be
// Steam's.
var computers = []string{"", "pc", "pc (microsoft windows)", "windows", "mac", "macos", "linux", "steamos", "steam deck", "steam"}

// mayBeSteams says whether a playthrough's hours are Steam's, or may be.
func mayBeSteams(service, platform string) bool {
	return service == ServiceSteam || service == "" && slices.Contains(computers, strings.ToLower(platform))
}

// mayBeSteamsSQL is mayBeSteams for the passes row named p.
var mayBeSteamsSQL = `(p.service IS '` + ServiceSteam + `' OR coalesce(p.service, '') = '' AND lower(coalesce(p.platform, '')) IN ('` + strings.Join(computers, `', '`) + `'))`

// MayBeSteams says whether the playthrough is Steam's, or may be.
func (p Pass) MayBeSteams() bool { return mayBeSteams(p.Service, p.Platform) }

// onSteam lists the playthroughs that are Steam's, or may be.
func (g steamGame) onSteam() []steamPass {
	return slices.DeleteFunc(slices.Clone(g.passes), func(p steamPass) bool { return !mayBeSteams(p.service, p.platform) })
}

// only is the game's one playthrough on Steam, nil if it has several or
// none.
func (g steamGame) only() *steamPass {
	if on := g.onSteam(); len(on) == 1 {
		return &on[0]
	}
	return nil
}

func inMinutes(hours float64) int64 { return int64(math.Round(hours * 60)) }

// logged is the minutes logged on Steam, and whether a playthrough there
// lacks its own: one just begun beside another has none yet.
func (g steamGame) logged() (minutes int64, bare bool) {
	on := g.onSteam()
	for _, p := range on {
		minutes += inMinutes(p.hours)
		bare = bare || p.hours == 0 && (p.status != "in_progress" || len(on) == 1)
	}
	return minutes, bare
}

func (g steamGame) offPlaytime() bool {
	if g.minutes <= 0 || len(g.passes) == 0 {
		return false
	}
	logged, bare := g.logged()
	return bare || max(g.minutes-logged, logged-g.minutes) >= playGap
}

// fillable is the playthrough all of Steam's playtime belongs to, when it
// has no hours; nil: there's none.
func (g steamGame) fillable() *steamPass {
	if p := g.only(); p != nil && g.minutes > 0 && p.hours == 0 && !p.repeat {
		return p
	}
	return nil
}

// covered says whether Steam's months make up its playtime, give or take
// a twentieth: nothing much was played before them, and none of them is
// play that was skipped.
func (g steamGame) covered() bool {
	var sum int64
	for _, m := range g.months {
		sum += m.Minutes
	}
	return len(g.months) > 0 && sum*20 >= g.minutes*19 && sum*19 <= g.minutes*20
}

// between is how many months without play are between two played in.
func between(a, b playedMonth) int { return b.index() - a.index() - 1 }

// played is the months the game was really played in, up to the last one
// Steam knows of: without a glance at it long before or after the rest.
func (g steamGame) played() []playedMonth {
	ms := slices.Clone(g.months)
	var rest int64
	for _, m := range ms {
		rest += m.Minutes
	}
	if !g.last.IsZero() && len(ms) > 0 {
		if m := string(playDay(g.last))[:len("2006-01")]; m > ms[len(ms)-1].Month {
			left := max(g.minutes-rest, 0)
			ms, rest = append(ms, playedMonth{m, left}), rest+left
		}
	}
	cut := func(at int, side []playedMonth) bool {
		var n int64
		for _, m := range side {
			n += m.Minutes
		}
		if between(ms[at-1], ms[at]) < longBreak || n >= aGlance || rest-n < aGlance {
			return false
		}
		rest -= n
		return true
	}
	for i := 1; i < len(ms); i++ {
		if cut(i, ms[:i]) {
			ms, i = ms[i:], 0
		}
	}
	for i := len(ms) - 1; i > 0; i-- {
		if cut(i, ms[i:]) {
			ms = ms[:i]
		}
	}
	return ms
}

// SteamDates are the months a playthrough started and finished in,
// as Steam knows them, for the ones it leaves out; "" for the others.
type SteamDates struct{ Started, Finished fuzzy.Date }

// lacks says whether a playthrough's date could be the month: it has
// none, or only the month's year.
func lacks(d, month fuzzy.Date) bool {
	return d == "" || d.Precision() == fuzzy.Year && d.Year() == month.Year()
}

func (g steamGame) dates() (pass *steamPass, d SteamDates) {
	p := g.only()
	if p == nil || p.repeat || !g.covered() || g.waits {
		return nil, d
	}
	ms := g.played()
	first, last := fuzzy.Date(ms[0].Month), fuzzy.Date(ms[len(ms)-1].Month)
	if lacks(p.started, first) && !(p.finished != "" && p.finished.Before(first)) {
		d.Started = first
	}
	if (p.status == "done" || p.status == "dropped") && lacks(p.finished, last) && !(p.started != "" && last.Before(p.started)) {
		d.Finished = last
	}
	return p, d
}

// PlayPart is the months a playthrough takes in a split.
type PlayPart struct {
	From, To fuzzy.Date
	Hours    float64
}

// PlaySplit is a playthrough with a long break, as two: Yours, which
// keeps its score and notes, and New.
type PlaySplit struct {
	Yours, New PlayPart
	NewFirst   bool // New is the one before the break
	Months     []SplitMonth
	Hours      float64 // all of them
	pass       steamPass
	fromSteam  bool // the hours are Steam's total, not the user's
}

// Shown is what the user is shown of it, to tell it's still that.
func (s PlaySplit) Shown() string {
	return fmt.Sprint(s.Yours.From, " ", s.Yours.To, " ", s.Yours.Hours, " ", s.New.From, " ", s.New.To, " ", s.New.Hours)
}

// SplitMonth is a month from the first played to the last, those without
// play too.
type SplitMonth struct {
	Month   fuzzy.Date
	Minutes int64
	New     bool
}

func (g steamGame) split() (PlaySplit, bool) {
	var s PlaySplit
	p := g.only()
	if p == nil || p.status != "done" && p.status != "dropped" || !g.covered() || g.waits {
		return s, false
	}
	ms := g.played()
	var sum, before int64
	for _, m := range ms {
		sum += m.Minutes
	}
	at, gap := 0, 0
	for i := 1; i < len(ms); i++ {
		before += ms[i-1].Minutes
		if d := between(ms[i-1], ms[i]); d > gap && before >= aGlance && sum-before >= aGlance {
			at, gap = i, d
		}
	}
	if gap < longBreak {
		return s, false
	}
	span := func(part []playedMonth) (from, to fuzzy.Date, minutes int64) {
		for _, m := range part {
			minutes += m.Minutes
		}
		return fuzzy.Date(part[0].Month), fuzzy.Date(part[len(part)-1].Month), minutes
	}
	bf, bt, bm := span(ms[:at])
	af, at2, am := span(ms[at:])
	s.pass, s.fromSteam = *p, inMinutes(p.hours) < g.minutes
	s.NewFirst = p.started != "" && bt.Before(p.started)
	other := am
	if s.NewFirst {
		other = bm
	}
	// Whatever hours are logged past Steam's stay with Yours.
	logged := inMinutes(p.hours)
	yours := g.minutes - other
	if logged >= g.minutes {
		yours = logged - other
	} else if logged > 0 {
		yours = min(logged, yours)
	}
	s.Yours, s.New = PlayPart{bf, bt, exactHours(yours)}, PlayPart{af, at2, exactHours(other)}
	if s.NewFirst {
		s.Yours.From, s.Yours.To, s.New.From, s.New.To = af, at2, bf, bt
	}
	if !lacks(p.started, s.Yours.From) {
		s.Yours.From = p.started
	}
	switch {
	case lacks(p.finished, s.Yours.To):
	case s.NewFirst || p.finished.Before(af):
		s.Yours.To = p.finished
	case !lacks(p.finished, s.New.To):
		s.New.To = p.finished
	}
	if yours <= 0 || s.Yours.To.Before(s.Yours.From) || s.New.To.Before(s.New.From) {
		return s, false
	}
	s.Hours = exactHours(yours + other)
	for i, k := ms[0].index(), 0; k < len(ms); i++ {
		m := SplitMonth{Month: fuzzy.Date(time.Date(0, time.Month(i), 1, 0, 0, 0, 0, time.UTC).Format("2006-01"))}
		m.New = (k >= at) != s.NewFirst
		if ms[k].index() == i {
			m.Minutes = ms[k].Minutes
			k++
		}
		s.Months = append(s.Months, m)
	}
	return s, true
}

func (g steamGame) has(check string) bool {
	switch check {
	case HealthPlaytime:
		return g.offPlaytime()
	case HealthSteamDates:
		_, d := g.dates()
		return d != SteamDates{}
	case HealthSplit:
		_, ok := g.split()
		return ok
	}
	return false
}

// playedOnSteam is the user's tracked games played on Steam, by entry.
func (s *Store) playedOnSteam(ctx context.Context, userID int64) (map[int64]steamGame, error) {
	q := s.q(ctx)
	totals, err := s.steamTotals(ctx, q, userID)
	if err != nil || len(totals) == 0 {
		return nil, err
	}
	names, err := queryList(ctx, q, func(r scanner) (steamGame, error) {
		var g steamGame
		return g, r.Scan(&g.id, &g.title)
	}, `SELECT e.id, `+shownTitle(ctx, "w")+` FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND w.type = 'game'`, userID)
	if err != nil {
		return nil, err
	}
	games := map[int64]steamGame{}
	for _, g := range names {
		if g.minutes = totals[g.id]; g.minutes > 0 {
			games[g.id] = g
		}
	}
	open, err := openStretches(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	for id, g := range games {
		for _, x := range open[id] {
			g.minutes -= x.minutes
			g.waits = true
		}
		games[id] = g
	}
	passes, err := steamPassesOf(ctx, q, `p.entry_id IN (SELECT id FROM library_entries WHERE user_id = ? AND deleted_at IS NULL)`, userID)
	if err != nil {
		return nil, err
	}
	for _, p := range passes {
		if g, ok := games[p.entry]; ok {
			g.passes = append(g.passes, p)
			games[p.entry] = g
		}
	}
	links, err := loadSteamLinks(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	type row struct {
		app, igdb, minutes int64
		month, last        string
	}
	months, err := queryList(ctx, q, func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.app, &x.igdb, &x.month, &x.minutes, &x.last)
	}, `SELECT g.app_id, coalesce(g.igdb_id, 0), coalesce(m.month, ''), coalesce(m.minutes, 0), coalesce(g.last_played, '')
		FROM steam_games g JOIN users u ON u.id = g.user_id
		LEFT JOIN steam_months m ON m.user_id = g.user_id AND m.steam_id = u.steam_id AND m.app_id = g.app_id AND m.minutes > 0
		WHERE g.user_id = ? ORDER BY m.month`, userID)
	if err != nil {
		return nil, err
	}
	for _, x := range months {
		id := links.entry(x.app, x.igdb)
		g, ok := games[id]
		if !ok {
			continue
		}
		if at := parseTS(x.last); at.After(g.last) {
			g.last = at
		}
		if n := len(g.months); n > 0 && g.months[n-1].Month == x.month {
			g.months[n-1].Minutes += x.minutes
		} else if x.month != "" {
			g.months = append(g.months, playedMonth{x.month, x.minutes})
		}
		games[id] = g
	}
	return games, nil
}

// HealthGame is a game one of the Steam checks found.
type HealthGame struct {
	Entry
	Steam, Logged float64 // hours
	OnSteam       bool    // a playthrough is Steam's, or may be
	Dates         SteamDates
	Split         PlaySplit
}

// SteamHealth is what the Steam checks found.
type SteamHealth struct {
	Games map[string][]HealthGame // by check
	Count map[string]HealthCount
	Fill  int // open games FillSteamHours would fill in
}

// SteamHealth lists, for each of the Steam checks, the window of(check)
// of the games it finds, by title (those only lacking hours last): the
// open ones, or the dismissed. It counts both.
func (s *Store) SteamHealth(ctx context.Context, userID int64, dismissed bool, of func(check string) Window) (SteamHealth, error) {
	h := SteamHealth{Games: map[string][]HealthGame{}, Count: map[string]HealthCount{}}
	games, err := s.playedOnSteam(ctx, userID)
	if err != nil {
		return h, err
	}
	all := slices.SortedFunc(maps.Values(games), func(a, b steamGame) int {
		return cmp.Or(strings.Compare(titles.Fold(a.title), titles.Fold(b.title)), cmp.Compare(a.id, b.id))
	})
	for _, check := range []string{HealthPlaytime, HealthSteamDates, HealthSplit} {
		found := slices.DeleteFunc(slices.Clone(all), func(g steamGame) bool { return !g.has(check) })
		if check == HealthPlaytime {
			slices.SortStableFunc(found, func(a, b steamGame) int {
				return cmp.Compare(boolInt(a.fillable() != nil), boolInt(b.fillable() != nil))
			})
		}
		list, n, err := healthSplit(ctx, s, userID, check, found, func(g steamGame) ([2]int64, string) {
			return pairKey(g.id, 0), fingerprint()
		}, dismissed, of(check))
		if err != nil {
			return h, err
		}
		h.Count[check] = n
		for _, g := range list {
			e, err := s.Entry(ctx, userID, g.id)
			if err != nil {
				return h, err
			}
			v := HealthGame{Entry: e, Steam: exactHours(g.minutes)}
			logged, _ := g.logged()
			v.Logged, v.OnSteam = exactHours(logged), len(g.onSteam()) > 0
			_, v.Dates = g.dates()
			v.Split, _ = g.split()
			h.Games[check] = append(h.Games[check], v)
		}
	}
	fill, err := s.toFill(ctx, userID, games)
	h.Fill = len(fill)
	return h, err
}

// toFill lists the games FillSteamHours fills in, in order.
func (s *Store) toFill(ctx context.Context, userID int64, games map[int64]steamGame) ([]steamGame, error) {
	gone, err := s.healthDismissed(ctx, userID, HealthPlaytime)
	if err != nil {
		return nil, err
	}
	var fill []steamGame
	for _, id := range slices.Sorted(maps.Keys(games)) {
		if _, no := gone[pairKey(id, 0)]; !no && games[id].fillable() != nil {
			fill = append(fill, games[id])
		}
	}
	return fill, nil
}

// Changed is a run of the user's logged changes, over several entries,
// for UndoRange.
type Changed struct {
	Entries  int
	From, To int64
}

// FillSteamHours gives every playthrough that is its game's only one on
// Steam, and has no hours, Steam's playtime, and marks it as Steam's.
func (s *Store) FillSteamHours(ctx context.Context, userID int64) (Changed, error) {
	var c Changed
	err := withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		games, err := s.playedOnSteam(ctx, userID)
		if err != nil {
			return err
		}
		fill, err := s.toFill(ctx, userID, games)
		if err != nil || len(fill) == 0 {
			return err
		}
		before, err := lastChange(ctx, tx)
		if err != nil {
			return err
		}
		for _, g := range fill {
			p := g.fillable()
			if _, err := tx.ExecContext(ctx, `UPDATE passes SET hours = ?, hours_typed_at = NULL, service = '`+ServiceSteam+`', platform = coalesce(nullif(platform, ''), '`+SteamPlatform+`'),
				updated_at = `+nowSQL+` WHERE id = ?`, exactHours(g.minutes), p.id); err != nil {
				return err
			}
			if p.onSteam() {
				continue
			}
			if err := playedOn(ctx, tx, g.id, ServiceSteam); err != nil {
				return err
			}
		}
		c.Entries, c.From = len(fill), before+1
		c.To, err = lastChange(ctx, tx)
		return err
	})
	return c, err
}

// UndoRange reverses the user's changes from from to to in every entry
// they touched, or none of them. ErrNotFound: there are none.
func (s *Store) UndoRange(ctx context.Context, userID, from, to int64) error {
	return withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		entries, err := queryList(ctx, tx, scanOne[int64], `SELECT DISTINCT entry_id FROM change_log
			WHERE user_id = ? AND id BETWEEN ? AND ? AND entry_id IS NOT NULL ORDER BY entry_id`, userID, from, to)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			return ErrNotFound
		}
		for _, id := range entries {
			if err := s.undoChanges(ctx, userID, id, from, to, 0, false); err != nil {
				return err
			}
		}
		return nil
	})
}

// steamGameOf is one of the user's games as playedOnSteam has it.
func (s *Store) steamGameOf(ctx context.Context, userID, entryID int64) (steamGame, error) {
	games, err := s.playedOnSteam(ctx, userID)
	if err != nil {
		return steamGame{}, err
	}
	g, ok := games[entryID]
	if !ok {
		return g, ErrNotFound
	}
	return g, nil
}

// ErrStale is for a fix that would no longer do what the user was shown.
var ErrStale = errors.New("changed since it was shown")

// FillSteamDates gives an entry's playthrough the months Steam knows it
// lacks, as shown. ErrNotFound: there are none.
func (s *Store) FillSteamDates(ctx context.Context, userID, entryID int64, shown SteamDates) error {
	return withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		g, err := s.steamGameOf(ctx, userID, entryID)
		if err != nil {
			return err
		}
		p, d := g.dates()
		if d == (SteamDates{}) {
			return ErrNotFound
		}
		if d != shown {
			return ErrStale
		}
		_, err = tx.ExecContext(ctx, `UPDATE passes SET started = coalesce(?, started), finished = coalesce(?, finished), updated_at = `+nowSQL+`
			WHERE id = ?`, d.Started.Null(), d.Finished.Null(), p.id)
		return err
	})
}

// SteamSplit is how an entry's playthrough would split at its longest
// break. ErrNotFound: it has none long enough.
func (s *Store) SteamSplit(ctx context.Context, userID, entryID int64) (PlaySplit, error) {
	g, err := s.steamGameOf(ctx, userID, entryID)
	if err != nil {
		return PlaySplit{}, err
	}
	split, ok := g.split()
	if !ok {
		return split, ErrNotFound
	}
	return split, nil
}

// SplitPlaythrough makes an entry's playthrough two, as SteamSplit says
// and was shown (PlaySplit.Shown). Hours that were the user's still count
// from when they were given.
func (s *Store) SplitPlaythrough(ctx context.Context, userID, entryID int64, shown string) error {
	return withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		x, err := s.SteamSplit(ctx, userID, entryID)
		if err != nil {
			return err
		}
		if x.Shown() != shown {
			return ErrStale
		}
		if _, err := tx.ExecContext(ctx, `UPDATE passes SET started = ?, finished = ?, hours = ?, hours_typed_at = CASE WHEN ? THEN NULL ELSE hours_typed_at END,
			service = '`+ServiceSteam+`', platform = coalesce(nullif(platform, ''), '`+SteamPlatform+`'), updated_at = `+nowSQL+` WHERE id = ?`,
			x.Yours.From.Null(), x.Yours.To.Null(), x.Yours.Hours, x.fromSteam, x.pass.id); err != nil {
			return err
		}
		id, err := s.addPass(ctx, tx, userID, entryID, PassInput{Status: x.pass.status, Started: x.New.From, Finished: x.New.To,
			Hours: x.New.Hours, Service: ServiceSteam, Platform: cmp.Or(x.pass.platform, SteamPlatform)}, false)
		if err != nil || x.fromSteam {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE passes SET hours_typed_at = (SELECT hours_typed_at FROM passes WHERE id = ?) WHERE id = ?`, x.pass.id, id)
		return err
	})
}
