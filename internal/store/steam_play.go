package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// A stretch of Steam play (steam_playtime) goes to the playthrough that
// was open when the game was last played. One that can't be told waits for
// the user, who answers in the inbox or on the game's page.
const (
	playWaiting  = "waiting"  // offered
	playLater    = "later"    // on the backlog: offered again once there's more
	playAdded    = "added"    // counted into pass_id's hours
	playIncluded = "included" // already in the hours typed for pass_id
	playSkipped  = "skipped"  // left out, of Steam's total too
)

// What an offer asks, by the entry's playthroughs.
const (
	PlayAdd       = "add"      // no question: it goes to the offer's Pass
	PlayChoose    = "choose"   // several in progress
	PlayMark      = "mark"     // one in progress, on no service or started since
	PlayPaused    = "paused"   // one paused
	PlayElsewhere = "other"    // one in progress, on another service
	PlayFinished  = "finished" // none open; Pass is the last one on Steam, if any
	PlayNone      = "none"     // no playthrough
)

// minPlayOffer is how many minutes make an offer worth showing.
const minPlayOffer = 10

// steamPass is a playthrough, as deciding where play goes needs it.
type steamPass struct {
	id, entry                 int64
	status, service, platform string
	hours                     float64
	repeat                    bool
	started, finished         fuzzy.Date
	created, stopped, hoursAt time.Time
	stretches                 bool // Steam play went to it before
}

func (p steamPass) onSteam() bool { return p.service == ServiceSteam }

// maybeSteam is a playthrough on Steam, or that doesn't say.
func (p steamPass) maybeSteam() bool { return p.onSteam() || p.service == "" }

// playDay is the date of a moment, late enough for any time zone's
// evening to still be its own day.
func playDay(at time.Time) fuzzy.Date { return fuzzy.DayOf(at.UTC().Add(-12 * time.Hour)) }

// overBy says whether the playthrough finished before the day of at.
func (p steamPass) overBy(at time.Time) bool {
	return p.finished != "" && p.finished.Before(playDay(at))
}

// startedAfter says whether the playthrough started on a day after that of
// at, in any time zone.
func (p steamPass) startedAfter(at time.Time) bool {
	return fuzzy.DayOf(at.UTC().Add(14 * time.Hour)).Before(p.started)
}

// openAt says whether the playthrough was in progress at a moment, even
// if it was logged a little later.
func (p steamPass) openAt(at time.Time) bool {
	begun := !p.created.After(at) || p.started != "" && !fuzzy.DayOf(at).Before(p.started) ||
		p.finished != "" && at.After(p.created.Add(-24*time.Hour))
	if p.status == "in_progress" {
		return begun
	}
	return begun && !p.stopped.IsZero() && !at.After(p.stopped) && !p.overBy(at)
}

// playGoesTo decides where play last seen at goes, given the entry's live
// playthroughs, latest first. Those started since only count when there's
// no other it could go to.
func playGoesTo(passes []steamPass, at time.Time) (string, *steamPass) {
	earlier := slices.ContainsFunc(passes, func(p steamPass) bool { return p.maybeSteam() && !p.startedAfter(at) })
	only := func(keep func(steamPass) bool) (n int, first *steamPass) {
		for i := range passes {
			if keep(passes[i]) && !(earlier && passes[i].startedAfter(at)) {
				if n++; first == nil {
					first = &passes[i]
				}
			}
		}
		return n, first
	}
	now := func(p steamPass) bool { return p.status == "in_progress" }
	for _, open := range []func(steamPass) bool{
		func(p steamPass) bool { return p.onSteam() && p.openAt(at) },
		func(p steamPass) bool { return p.onSteam() && now(p) },
	} {
		switch n, p := only(open); {
		case n == 1 && p.startedAfter(at):
			return PlayMark, p
		case n == 1:
			return PlayAdd, p
		case n > 1:
			return PlayChoose, nil
		}
	}
	switch n, p := only(func(p steamPass) bool { return now(p) && p.service == "" }); {
	case n == 1:
		return PlayMark, p
	case n > 1:
		return PlayChoose, nil
	}
	if n, p := only(func(p steamPass) bool { return p.status == "paused" && p.maybeSteam() }); n > 0 {
		return PlayPaused, p
	}
	if n, p := only(now); n > 0 {
		return PlayElsewhere, p
	}
	if len(passes) == 0 {
		return PlayNone, nil
	}
	_, p := only(steamPass.maybeSteam)
	return PlayFinished, p
}

// stretch is a row of steam_playtime not answered yet.
type stretch struct {
	id, app, minutes int64
	state            string
	since, seen      time.Time
	at               time.Time // last played, or since when Steam doesn't say
	dated            bool
}

const openStretch = `state IN ('waiting', 'later')`

// openStretches returns the unanswered play of the user's account by the entry that
// tracks the game (0: none does), oldest first.
func openStretches(ctx context.Context, q querier, userID int64) (map[int64][]stretch, error) {
	type row struct {
		stretch
		igdb int64
	}
	rows, err := queryList(ctx, q, func(r scanner) (row, error) {
		var x row
		var since, seen, at string
		if err := r.Scan(&x.id, &x.app, &x.igdb, &x.minutes, &x.state, &since, &seen, &at); err != nil {
			return x, err
		}
		var err error
		if x.since, err = time.Parse(tsLayout, since); err != nil {
			return x, err
		}
		if x.seen, err = time.Parse(tsLayout, seen); err != nil {
			return x, err
		}
		if x.at = x.since; at != "" {
			x.dated = true
			x.at, err = time.Parse(tsLayout, at)
		}
		return x, err
	}, `SELECT p.id, p.app_id, coalesce(g.igdb_id, 0), p.minutes, p.state, p.since, p.seen_at, coalesce(p.played_at, '')
		FROM steam_playtime p JOIN users u ON u.id = p.user_id AND u.steam_id = p.steam_id
		LEFT JOIN steam_games g ON g.user_id = p.user_id AND g.app_id = p.app_id
		WHERE p.user_id = ? AND p.`+openStretch+` ORDER BY p.seen_at, p.id`, userID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	links, err := loadSteamLinks(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	out := map[int64][]stretch{}
	for _, x := range rows {
		e := links.entry(x.app, x.igdb)
		out[e] = append(out[e], x.stretch)
	}
	return out, nil
}

func steamPasses(ctx context.Context, q querier, entryID int64) ([]steamPass, error) {
	return steamPassesOf(ctx, q, `p.entry_id = ?`, entryID)
}

// steamPassesOf reads the live playthroughs matching where, a constant
// condition on p, latest first.
func steamPassesOf(ctx context.Context, q querier, where string, arg int64) ([]steamPass, error) {
	return queryList(ctx, q, func(r scanner) (steamPass, error) {
		var p steamPass
		var started, finished, created, stopped, typed string
		if err := r.Scan(&p.id, &p.entry, &p.status, &p.service, &p.platform, &p.hours, &p.repeat, &started, &finished, &created, &stopped, &typed, &p.stretches); err != nil {
			return p, err
		}
		p.started, p.finished = fuzzy.Date(started), fuzzy.Date(finished)
		for _, t := range []struct {
			from string
			to   *time.Time
		}{{created, &p.created}, {stopped, &p.stopped}, {typed, &p.hoursAt}} {
			if t.from == "" {
				continue
			}
			var err error
			if *t.to, err = time.Parse(tsLayout, t.from); err != nil {
				return p, err
			}
		}
		return p, nil
	}, `SELECT p.id, p.entry_id, p.status, coalesce(p.service, ''), coalesce(p.platform, ''), coalesce(p.hours, 0), p.is_repeat, coalesce(p.started, ''), coalesce(p.finished, ''),
			p.created_at, coalesce(p.stopped_at, ''), coalesce(p.hours_typed_at, ''),
			EXISTS (SELECT 1 FROM steam_playtime t WHERE t.pass_id = p.id)
		FROM passes p WHERE `+where+` AND p.deleted_at IS NULL`+passOrder, arg)
}

// addMinutes adds minutes to hours, which keep two decimals: enough to
// tell every minute, and few enough to be logged and read back the same.
func addMinutes(h float64, minutes int64) float64 {
	return exactHours(int64(math.Round(h*60)) + minutes)
}

func exactHours(minutes int64) float64 { return math.Round(float64(minutes)/60*100) / 100 }

// getsTotal says whether p stands for all of the entry's play on Steam: its
// only playthrough there, with no hours, not marked as a repeat.
func getsTotal(p steamPass, passes []steamPass) bool {
	n := 0
	for _, x := range passes {
		if x.maybeSteam() {
			n++
		}
	}
	return n == 1 && p.hours == 0 && !p.repeat && p.hoursAt.IsZero() && !p.stretches
}

// startedAfterAny says whether some of the play was before the playthrough:
// Steam's total isn't all its own.
func (p steamPass) startedAfterAny(play []stretch) bool {
	return slices.ContainsFunc(play, func(x stretch) bool { return p.startedAfter(x.at) })
}

// markStretch records what became of a stretch, and how many minutes of it
// were added to the playthrough's hours.
func markStretch(ctx context.Context, tx *sql.Tx, id int64, state string, added, entryID, passID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE steam_playtime SET state = ?, added = ?, entry_id = ?, pass_id = ?, updated_at = `+nowSQL+` WHERE id = ?`,
		state, added, nullID(entryID), nullID(passID), id)
	return err
}

// takeStretches gives stretches of play to one of the entry's
// playthroughs, marking it as Steam's: the minutes that fresh says are new
// are added to its hours, which include the rest already. One change to the playthrough, its status
// in p too, comes before the stretches': undoPlayOf counts on it.
func (s *Store) takeStretches(ctx context.Context, tx *sql.Tx, userID, entryID int64, p *steamPass, passes []steamPass, all []stretch, fresh func(stretch) int64) error {
	h, added := p.hours, make([]int64, len(all))
	for i, x := range all {
		added[i] = fresh(x)
		h = addMinutes(h, added[i])
	}
	if getsTotal(*p, passes) {
		left, err := openPlay(ctx, tx, userID, entryID)
		if err != nil {
			return err
		}
		left = slices.DeleteFunc(left, func(x stretch) bool {
			return slices.ContainsFunc(all, func(y stretch) bool { return y.id == x.id })
		})
		totals, err := s.steamTotals(ctx, tx, userID)
		if err != nil {
			return err
		}
		if !p.startedAfterAny(left) {
			h = max(h, exactHours(totals[entryID]))
		}
	}
	p.hours, p.service, p.stretches = h, ServiceSteam, true
	if _, err := tx.ExecContext(ctx, `UPDATE passes SET hours = ?1, service = '`+ServiceSteam+`', platform = coalesce(nullif(platform, ''), '`+SteamPlatform+`'),
		status = ?2, finished = iif(status <> ?2, NULL, finished), stopped_at = `+stoppedSQL+`, updated_at = `+nowSQL+`
		WHERE id = ?3 AND (hours IS NOT ?1 OR service IS NOT '`+ServiceSteam+`' OR status <> ?2)`,
		nullFloat(h), p.status, p.id); err != nil {
		return err
	}
	for i, x := range all {
		state := playAdded
		if added[i] == 0 {
			state = playIncluded
		}
		if err := markStretch(ctx, tx, x.id, state, added[i], entryID, p.id); err != nil {
			return err
		}
	}
	if len(all) == 0 { // only its hours were filled in
		return nil
	}
	return playedOn(ctx, tx, entryID, ServiceSteam)
}

// allNew counts every stretch: the user said to add it.
func allNew(x stretch) int64 { return x.minutes }

// untyped is how much of a stretch the hours typed for p don't include:
// none of one that was over by then, and of one that wasn't, at most what
// there was time for before the sync that saw it.
func (p steamPass) untyped(x stretch) int64 {
	switch {
	case p.hoursAt.IsZero():
		return x.minutes
	case !x.at.After(p.hoursAt):
		return 0
	}
	return min(x.minutes, max(0, int64(math.Ceil(x.seen.Sub(p.hoursAt).Minutes()))))
}

// steamsHours says whether hours given for one of the entry's
// playthroughs, on Steam or no service, are the total its last sync saw, as the log sheet offers:
// play since then isn't in them.
func (s *Store) steamsHours(ctx context.Context, q querier, userID, entryID int64, in PassInput) (bool, error) {
	if in.Hours == 0 || in.Service != "" && in.Service != ServiceSteam {
		return false, nil
	}
	totals, err := s.steamTotals(ctx, q, userID)
	return in.Hours == exactHours(totals[entryID]), err
}

// settlePlay adds the play that waits on an entry wherever it's clear
// where it goes, and reports whether any was.
func (s *Store) settlePlay(ctx context.Context, tx *sql.Tx, userID, entryID int64, open []stretch) (bool, error) {
	if len(open) == 0 {
		return false, nil
	}
	passes, err := steamPasses(ctx, tx, entryID)
	if err != nil {
		return false, err
	}
	settled := false
	for len(open) > 0 {
		kind, p := playGoesTo(passes, open[0].at)
		if kind != PlayAdd {
			open = open[1:]
			continue
		}
		take, rest := open[:1], open[1:]
		if getsTotal(*p, passes) {
			all, err := openPlay(ctx, tx, userID, entryID)
			if err != nil {
				return settled, err
			}
			// Steam's total has all of it, what couldn't be placed too.
			if !p.startedAfterAny(all) {
				take, rest = all, nil
			}
		}
		open = rest
		if err := s.takeStretches(ctx, tx, userID, entryID, p, passes, take, p.untyped); err != nil {
			return settled, err
		}
		settled = true
	}
	return settled, nil
}

func openPlay(ctx context.Context, q querier, userID, entryID int64) ([]stretch, error) {
	open, err := openStretches(ctx, q, userID)
	return open[entryID], err
}

// playthroughChanged settles an entry's waiting play after one of its
// playthroughs changed.
func (s *Store) playthroughChanged(ctx context.Context, tx *sql.Tx, userID, entryID int64) error {
	open, err := openPlay(ctx, tx, userID, entryID)
	if err != nil {
		return err
	}
	_, err = s.settlePlay(ctx, tx, userID, entryID, open)
	return err
}

// playLogged is what a playthrough just added does to the play that
// waits. Typed hours are taken to include it, unless the playthrough was
// over by then, and so is one logged as over without a service; one
// logged as over on Steam, with no hours, gets them from it.
func (s *Store) playLogged(ctx context.Context, tx *sql.Tx, userID, entryID, passID int64) error {
	open, err := openPlay(ctx, tx, userID, entryID)
	if err != nil {
		return err
	}
	passes, err := steamPasses(ctx, tx, entryID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(passes, func(p steamPass) bool { return p.id == passID })
	if i < 0 {
		return nil
	}
	p := &passes[i]
	open = slices.DeleteFunc(open, func(x stretch) bool { return p.overBy(x.at) })
	if p.maybeSteam() && len(open) > 0 && (p.hours > 0 || p.status != "in_progress") {
		if p.hours == 0 && p.onSteam() {
			return s.takeStretches(ctx, tx, userID, entryID, p, passes, open, allNew)
		}
		for _, x := range open {
			if err := markStretch(ctx, tx, x.id, playIncluded, 0, entryID, passID); err != nil {
				return err
			}
		}
		return nil
	}
	return s.playthroughChanged(ctx, tx, userID, entryID)
}

// hoursTyped marks the play that waits as included in hours just typed
// for a playthrough it could go to.
func (s *Store) hoursTyped(ctx context.Context, tx *sql.Tx, userID, entryID, passID int64) error {
	open, err := openPlay(ctx, tx, userID, entryID)
	if err != nil || len(open) == 0 {
		return err
	}
	passes, err := steamPasses(ctx, tx, entryID)
	if err != nil {
		return err
	}
	others := 0
	for _, p := range passes {
		if p.id != passID && p.maybeSteam() {
			others++
		}
	}
	for _, p := range passes {
		if p.id != passID || !p.maybeSteam() || p.hours == 0 {
			continue
		}
		for _, x := range open {
			if p.overBy(x.at) || others > 0 && p.status != "in_progress" && p.finished == "" {
				continue
			}
			if err := markStretch(ctx, tx, x.id, playIncluded, 0, entryID, passID); err != nil {
				return err
			}
		}
	}
	return nil
}

// playForLater stops offering an entry's waiting play until there's more:
// the game went on the backlog.
func playForLater(ctx context.Context, tx *sql.Tx, userID, entryID int64) error {
	open, err := openPlay(ctx, tx, userID, entryID)
	if err != nil {
		return err
	}
	for _, x := range open {
		if x.state == playWaiting {
			if err := markStretch(ctx, tx, x.id, playLater, 0, entryID, 0); err != nil {
				return err
			}
		}
	}
	return nil
}

// SettleSteamPlay adds what the last sync saw played to the playthroughs
// it's clear it belongs to, fills in the hours of a game's only
// playthrough on Steam, in progress and with none, and returns how many
// games' hours changed. The rest waits (SteamPlayOffers).
func (s *Store) SettleSteamPlay(ctx context.Context, userID int64) (int, error) {
	changed := 0
	err := s.tx(ctx, func(tx *sql.Tx) error {
		open, err := openStretches(ctx, tx, userID)
		if err != nil {
			return err
		}
		for _, entryID := range slices.Sorted(maps.Keys(open)) {
			if entryID == 0 {
				continue
			}
			settled, err := s.settlePlay(ctx, tx, userID, entryID, open[entryID])
			if err != nil {
				return err
			}
			if settled {
				changed++
			}
		}
		totals, err := s.steamTotals(ctx, tx, userID)
		if err != nil {
			return err
		}
		bare, err := queryList(ctx, tx, scanOne[int64], `SELECT DISTINCT e.id FROM library_entries e JOIN passes p ON p.entry_id = e.id
			WHERE e.user_id = ? AND e.deleted_at IS NULL AND p.deleted_at IS NULL AND p.status = 'in_progress' AND p.service = '`+ServiceSteam+`' AND p.hours IS NULL
			ORDER BY e.id`, userID)
		if err != nil {
			return err
		}
		for _, entryID := range bare {
			passes, err := steamPasses(ctx, tx, entryID)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(passes, func(p steamPass) bool { return p.status == "in_progress" && p.onSteam() })
			if totals[entryID] <= 0 || !getsTotal(passes[i], passes) {
				continue
			}
			waiting, err := openPlay(ctx, tx, userID, entryID)
			if err != nil {
				return err
			}
			if passes[i].startedAfterAny(waiting) {
				continue
			}
			if err := s.takeStretches(ctx, tx, userID, entryID, &passes[i], passes, waiting, allNew); err != nil {
				return err
			}
			changed++
		}
		return nil
	})
	return changed, err
}

// PlayOffer is Steam play that waits for the user to say which
// playthrough it belongs to.
type PlayOffer struct {
	EntryID    int64
	AppID      int64 // the game last played, of those the entry stands for
	Minutes    int64
	Since      time.Time
	First      time.Time // when the first of it was played, or since when
	LastPlayed time.Time // zero: Steam didn't say
	Kind       string
	Pass       Pass      // the one Kind is about; none for some
	Stopped    time.Time // when Pass was, if it's known
	Open       []Pass    // PlayChoose: those in progress it could go to
	LastTo     int64     // the one of Open play went to last; 0: none
	Total      int64     // PlayNone: Steam's whole total, in minutes
}

// SteamPlayOffers returns the play that waits on the user's answer, most
// recently played first.
func (s *Store) SteamPlayOffers(ctx context.Context, userID int64) ([]PlayOffer, error) {
	open, err := openStretches(ctx, s.q(ctx), userID)
	if err != nil {
		return nil, err
	}
	out := []PlayOffer{}
	for _, entryID := range slices.Sorted(maps.Keys(open)) {
		if entryID == 0 {
			continue
		}
		o, ok, err := s.playOffer(ctx, userID, entryID, open[entryID])
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, o)
		}
	}
	slices.SortStableFunc(out, func(a, b PlayOffer) int { return b.at().Compare(a.at()) })
	return out, nil
}

func (o PlayOffer) at() time.Time {
	if o.LastPlayed.IsZero() {
		return o.Since
	}
	return o.LastPlayed
}

// SteamPlayOffer returns the play that waits on one of the user's
// entries, if any.
func (s *Store) SteamPlayOffer(ctx context.Context, userID, entryID int64) (PlayOffer, bool, error) {
	open, err := openPlay(ctx, s.q(ctx), userID, entryID)
	if err != nil {
		return PlayOffer{}, false, err
	}
	return s.playOffer(ctx, userID, entryID, open)
}

func (s *Store) playOffer(ctx context.Context, userID, entryID int64, open []stretch) (PlayOffer, bool, error) {
	o := PlayOffer{EntryID: entryID}
	offered := false
	var last time.Time
	for _, x := range open {
		offered = offered || x.state == playWaiting
		o.Minutes += x.minutes
		if o.Since.IsZero() || x.since.Before(o.Since) {
			o.Since = x.since
		}
		if o.First.IsZero() || x.at.Before(o.First) {
			o.First = x.at
		}
		if !x.at.Before(last) {
			last, o.AppID = x.at, x.app
			if x.dated {
				o.LastPlayed = x.at
			}
		}
	}
	if !offered || o.Minutes < minPlayOffer {
		return o, false, nil
	}
	sp, err := steamPasses(ctx, s.q(ctx), entryID)
	if err != nil {
		return o, false, err
	}
	passes, err := s.Passes(ctx, userID, entryID)
	if err != nil {
		return o, false, err
	}
	byID := map[int64]Pass{}
	for _, x := range passes {
		byID[x.ID] = x
	}
	sp = slices.DeleteFunc(sp, func(x steamPass) bool { return byID[x.id].ID == 0 }) // trashed meanwhile
	var p *steamPass
	if o.Kind, p = playGoesTo(sp, last); o.Kind == PlayAdd {
		return o, false, nil // no question: the next sync adds it
	}
	if o.Kind == PlayChoose {
		for _, x := range sp {
			if x.maybeSteam() && (x.status == "in_progress" || x.openAt(last)) {
				o.Open = append(o.Open, byID[x.id])
			}
		}
		if err := s.q(ctx).QueryRowContext(ctx, `SELECT coalesce((SELECT t.pass_id FROM steam_playtime t JOIN passes p ON p.id = t.pass_id
			WHERE p.entry_id = ? AND p.deleted_at IS NULL AND p.status = 'in_progress' ORDER BY t.seen_at DESC, t.id DESC LIMIT 1), 0)`, entryID).Scan(&o.LastTo); err != nil {
			return o, false, err
		}
	}
	if o.Kind == PlayNone {
		totals, err := s.steamTotals(ctx, s.q(ctx), userID)
		if err != nil {
			return o, false, err
		}
		o.Total = totals[entryID]
	}
	if p != nil {
		o.Stopped = p.stopped
		o.Pass = byID[p.id]
	}
	return o, true, nil
}

// WithPlay is a playthrough's hours once an offer's play is added.
func (o PlayOffer) WithPlay(p Pass) float64 { return addMinutes(p.Hours, o.Minutes) }

// ErrNoPlay answers what no longer waits.
var ErrNoPlay = errors.New("no Steam play waits")

// answerPlay runs an answer to what waits on one of the user's entries.
func (s *Store) answerPlay(ctx context.Context, userID, entryID int64, answer func(tx *sql.Tx, open []stretch) error) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, _, err := entryWork(ctx, tx, userID, entryID); err != nil {
			return err
		}
		open, err := openPlay(ctx, tx, userID, entryID)
		if err != nil {
			return err
		}
		if len(open) == 0 {
			return ErrNoPlay
		}
		return answer(tx, open)
	})
}

// AddSteamPlay adds the play waiting on an entry to one of its
// playthroughs, which becomes Steam's; resume also puts it back in
// progress.
func (s *Store) AddSteamPlay(ctx context.Context, userID, entryID, passID int64, resume bool) error {
	return s.answerPlay(ctx, userID, entryID, func(tx *sql.Tx, open []stretch) error {
		passes, err := steamPasses(ctx, tx, entryID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(passes, func(p steamPass) bool { return p.id == passID && p.maybeSteam() })
		if i < 0 {
			return ErrNotFound
		}
		if resume {
			passes[i].status = "in_progress"
		}
		return s.takeStretches(ctx, tx, userID, entryID, &passes[i], passes, open, allNew)
	})
}

// NewSteamPlaythrough logs a playthrough in progress on Steam with the play
// waiting on an entry as its hours, started on the given day.
func (s *Store) NewSteamPlaythrough(ctx context.Context, userID, entryID int64, started fuzzy.Date) (int64, error) {
	var id int64
	err := s.answerPlay(ctx, userID, entryID, func(tx *sql.Tx, open []stretch) error {
		var minutes int64
		for _, x := range open {
			minutes += x.minutes
		}
		var err error
		if id, err = s.addPass(ctx, tx, userID, entryID, PassInput{Status: "in_progress", Started: started,
			Service: ServiceSteam, Platform: SteamPlatform, Hours: exactHours(minutes)}, false); err != nil {
			return err
		}
		if err := offBacklog(ctx, tx, entryID); err != nil {
			return err
		}
		for _, x := range open {
			if err := markStretch(ctx, tx, x.id, playAdded, x.minutes, entryID, id); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

// SkipSteamPlay leaves the play waiting on an entry out for good, of the
// game's Steam total too.
func (s *Store) SkipSteamPlay(ctx context.Context, userID, entryID int64) error {
	return s.answerPlay(ctx, userID, entryID, func(tx *sql.Tx, open []stretch) error {
		for _, x := range open {
			if err := markStretch(ctx, tx, x.id, playSkipped, 0, entryID, 0); err != nil {
				return err
			}
		}
		return nil
	})
}

// playMark is a logged change to where a stretch of play went. minutes is
// what undoing it adds to the hours of the playthrough it's tied to; moved
// says the stretch has gone elsewhere since.
type playMark struct {
	id, stretch, minutes int64
	moved                bool
}

// tiedPlay lists what a change to a playthrough did with Steam play, newest
// first: the marks logged before the playthrough's next change.
func tiedPlay(ctx context.Context, tx *sql.Tx, changeID int64) ([]playMark, error) {
	return queryList(ctx, tx, func(r scanner) (playMark, error) {
		var m playMark
		return m, r.Scan(&m.id, &m.stretch, &m.minutes, &m.moved)
	}, `SELECT m.id, m.row_id, (m.before ->> 'added') * (m.before ->> 'pass_id' = c.row_id IS TRUE)
				- (m.after ->> 'added') * (m.after ->> 'pass_id' = c.row_id IS TRUE),
			t.state IS NOT m.after ->> 'state' OR t.pass_id IS NOT m.after ->> 'pass_id'
		FROM change_log c JOIN change_log m ON m.entry_id = c.entry_id AND m.table_name = 'steam_playtime'
			AND c.row_id IN (m.before ->> 'pass_id', m.after ->> 'pass_id')
		JOIN steam_playtime t ON t.id = m.row_id
		WHERE c.id = ?1 AND c.table_name = 'passes' AND m.id > ?1
			AND m.id < coalesce((SELECT min(n.id) FROM change_log n WHERE n.table_name = 'passes' AND n.row_id = c.row_id AND n.id > ?1), 9223372036854775807)
		ORDER BY m.id DESC`, changeID)
}

// undoPassChange undoes a change to one of the entry's playthroughs from
// its history, with what it did with Steam play. Minutes taken back that
// the next sync would only add again count as included, so the hours stay
// as they are; play that was included waits for that sync.
func undoPassChange(ctx context.Context, tx *sql.Tx, userID, entryID int64, c Change) error {
	marks, err := tiedPlay(ctx, tx, c.ID)
	if err != nil {
		return err
	}
	for _, m := range marks {
		if m.moved && m.minutes != 0 && c.Op == "update" {
			return invalid("undo", "error.undo_changed")
		}
	}
	marks = slices.DeleteFunc(marks, func(m playMark) bool { return m.moved })
	for _, m := range marks {
		c.play += m.minutes
	}
	if err := undoChange(ctx, tx, c); err != nil || len(marks) == 0 {
		return err
	}
	undone := map[int64]bool{}
	for _, m := range marks {
		if err := undoChange(ctx, tx, Change{ID: m.id, Table: "steam_playtime", Op: "update"}); err != nil {
			return err
		}
		undone[m.stretch] = undone[m.stretch] || m.minutes != 0
	}
	open, err := openPlay(ctx, tx, userID, entryID)
	if err != nil {
		return err
	}
	passes, err := steamPasses(ctx, tx, entryID)
	if err != nil {
		return err
	}
	for _, x := range open {
		if kind, p := playGoesTo(passes, x.at); undone[x.id] && kind == PlayAdd {
			if err := markStretch(ctx, tx, x.id, playIncluded, 0, entryID, p.id); err != nil {
				return err
			}
		}
	}
	return nil
}
