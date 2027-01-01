package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/titles"
)

// PlayFields are what a play's changes tell of its players, beyond its own
// columns: who was at the table and who won, as JSON lists of names (the
// user's is ""), and the user's score.
var PlayFields = []string{"players", "winners", "my_score"}

// ofPlay says which play a logged change is of, with a player's row
// before and after it.
func (c *Change) ofPlay(row int64, before, after string) error {
	switch c.Table {
	case "plays":
		c.playID = row
		var r struct {
			Created string `json:"created_at"`
		}
		if err := json.Unmarshal([]byte(cmp.Or(after, "null")), &r); err != nil {
			return err
		}
		// An export's plays keep when they were first logged.
		c.imported = c.Op == "insert" && r.Created < c.At
		return nil
	case "play_players":
	default:
		return nil
	}
	read := func(state string) (*seat, error) {
		if state == "" {
			return nil, nil
		}
		var r struct {
			Play   int64  `json:"play_id"`
			Person int64  `json:"person_id"`
			Won    int    `json:"is_winner"`
			Score  *int64 `json:"score"`
		}
		if err := json.Unmarshal([]byte(state), &r); err != nil {
			return nil, err
		}
		c.playID = r.Play
		x := &seat{person: r.Person, name: c.Label, won: r.Won != 0}
		if r.Score != nil {
			x.score = sql.NullInt64{Int64: *r.Score, Valid: true}
		}
		return x, nil
	}
	var err error
	if c.was, err = read(before); err != nil {
		return err
	}
	if c.is, err = read(after); err != nil {
		return err
	}
	// Merged into the person it's now under.
	for _, f := range c.Fields {
		if f.Field == "person_id" {
			c.was.name = f.Before
		}
	}
	return nil
}

// tellPlays tells the changes to each play and its players, newest first
// like the rest, as the saves they were: logging a play with who was
// there, an edit with everything it changed, which Undo then reverses
// together. The log doesn't say which transaction wrote a change, so a save
// is told by its order: the play's own row, then the players who came off,
// then those who went on, a second apart at most (it can run into the next
// one) with nothing else of the entry's between. A save followed that
// quickly by one that changes the players alone is told with it, and two of
// those not at all if the second put back what the first changed.
func (s *Store) tellPlays(ctx context.Context, changes []Change) ([]Change, error) {
	changes, err := s.afterPlay(ctx, changes)
	if err != nil {
		return nil, err
	}
	changes = byPlay(changes)
	// Each play as it is, and its day and players as the changes walked
	// past leave them.
	type now struct {
		seats        map[int64]seat
		day, outcome string
	}
	plays := map[int64]now{}
	days := map[int64]string{}
	tables := map[int64]map[int64]seat{}
	var out []Change
	for i := 0; i < len(changes); {
		c := changes[i]
		if c.playID == 0 {
			out = append(out, c)
			i++
			continue
		}
		at, ok := tables[c.playID]
		if !ok {
			var err error
			if at, err = seatsAt(ctx, s.q(ctx), c.playID); err != nil {
				return nil, err
			}
			is := now{seats: maps.Clone(at)}
			err = s.q(ctx).QueryRowContext(ctx, `SELECT coalesce(date, ''), coalesce(outcome, '') FROM plays WHERE id = ?`, c.playID).Scan(&is.day, &is.outcome)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			plays[c.playID], tables[c.playID], days[c.playID] = is, at, is.day
		}
		n := 1
		for i+n < len(changes) && sameSave(changes[i+n-1], changes[i+n]) {
			n++
		}
		save := changes[i : i+n]
		i += n
		after := maps.Clone(at)
		told := tellSave(save, at)
		if save[n-1].Table != "plays" && maps.EqualFunc(at, after, seat.equal) {
			continue
		}
		if told.Op == "update" {
			told.Label = days[c.playID]
			is := plays[c.playID]
			told.Superseded = told.Superseded || !wonByNobody(is.seats, is.outcome) && wonByNobody(undone(save, is.seats, is.outcome))
		}
		for _, f := range told.Fields {
			if f.Field == "date" {
				days[c.playID] = f.Before
			}
		}
		if save[0].Table != "plays" && len(told.Fields) == 0 && (told.Superseded || !told.Undoable) {
			continue // one Jordan merged into another
		}
		out = append(out, told)
	}
	return out, nil
}

// afterPlay leaves out players' changes older than any of their play's:
// those are from another entry, before a merge moved the play here
// (migration 0030 logged them by the entry the play was on by then). It
// puts an imported play's players right after it: an import writes every
// play before any of their players.
func (s *Store) afterPlay(ctx context.Context, changes []Change) ([]Change, error) {
	var out []Change              // oldest first
	importing := map[int64]bool{} // the imported plays, till something else happens to them
	here := map[int64]bool{}
	var end int64 // the first change after the import
	for _, c := range slices.Backward(changes) {
		if c.Table == "plays" {
			here[c.playID] = true
		} else if c.playID != 0 && !here[c.playID] {
			continue
		}
		ok := importing[c.playID]
		if c.imported && c.ID >= end {
			var err error
			if end, err = s.importEnd(ctx, c.ID); err != nil {
				return nil, err
			}
		}
		c.imported = c.imported || ok && c.Table == "play_players" && c.Op == "insert" && c.ID < end
		switch {
		case !c.imported:
			delete(importing, c.playID)
			out = append(out, c)
		case !ok:
			importing[c.playID] = true
			out = append(out, c)
		default:
			at := len(out)
			for out[at-1].playID != c.playID {
				at--
			}
			out = slices.Insert(out, at, c)
		}
	}
	slices.Reverse(out)
	return out, nil
}

// importEnd is the first change after an import's plays and players, of
// which play is one: the import logs those one after another with no
// pause, and nobody edits a play within a second of it.
func (s *Store) importEnd(ctx context.Context, play int64) (end int64, err error) {
	err = s.q(ctx).QueryRowContext(ctx, `SELECT coalesce((SELECT c.id FROM change_log c WHERE c.id > ?1
		AND (c.table_name NOT IN ('plays', 'play_players') OR c.op <> 'insert'
			OR unixepoch(c.at) - unixepoch((SELECT b.at FROM change_log b WHERE b.id < c.id ORDER BY b.id DESC LIMIT 1)) > 1)
		ORDER BY c.id LIMIT 1), ?2)`, play, int64(math.MaxInt64)).Scan(&end)
	return end, err
}

// byPlay puts the players' changes a merge of two people made to several
// plays together play by play.
func byPlay(changes []Change) []Change {
	out := slices.Clone(changes)
	for i := 0; i < len(out); {
		last := map[int64]int{} // each play's last change in the run
		n := 0
		for ; i+n < len(out) && out[i+n].Table == "play_players" && out[i+n].Op != "insert" && (n == 0 || secondsApart(out[i+n].At, out[i+n-1].At) <= 1); n++ {
			last[out[i+n].playID] = n
		}
		slices.SortStableFunc(out[i:i+n], func(a, b Change) int { return last[a.playID] - last[b.playID] })
		i += max(n, 1)
	}
	return out
}

// undone is who a play would have at the table, and its outcome, with a
// save of it undone.
func undone(save []Change, seats map[int64]seat, outcome string) (map[int64]seat, string) {
	seats = maps.Clone(seats)
	for _, c := range save {
		if c.is != nil {
			delete(seats, c.is.person)
		}
		if c.was != nil {
			seats[c.was.person] = *c.was
		}
		for _, f := range c.Fields {
			if c.Table == "plays" && f.Field == "outcome" {
				outcome = f.Before
			}
		}
	}
	return seats, outcome
}

// wonByNobody says that a play has a winner though its outcome has none.
func wonByNobody(seats map[int64]seat, outcome string) bool {
	return outcome != "" && outcome != "competitive" && slices.ContainsFunc(slices.Collect(maps.Values(seats)), func(x seat) bool { return x.won })
}

// saveOrder is where a change comes in a save of a play.
func saveOrder(c Change) int {
	if c.Table == "plays" {
		return 0
	}
	return map[string]int{"update": 1, "delete": 2, "insert": 3}[c.Op]
}

// sameSave says whether older, the change just before newer in the entry's
// history, was part of the same save of a play.
func sameSave(newer, older Change) bool {
	return older.playID == newer.playID && (newer.imported || secondsApart(older.At, newer.At) <= 1) && newer.Table != "plays" && saveOrder(older) <= saveOrder(newer) &&
		(older.Table != "plays" || older.Op == "insert" || older.Op == "update")
}

func secondsApart(from, to string) float64 {
	a, err := time.Parse(time.RFC3339, from)
	b, err2 := time.Parse(time.RFC3339, to)
	if err != nil || err2 != nil {
		return math.Inf(1)
	}
	return b.Sub(a).Seconds()
}

// tellSave is a save's changes, newest first, as one; at is the play's
// players after it, and before it on return.
func tellSave(save []Change, at map[int64]seat) Change {
	after := maps.Clone(at)
	for _, c := range save {
		if c.is != nil {
			delete(at, c.is.person)
		}
		if c.was != nil {
			at[c.was.person] = *c.was
		}
	}
	last, first := save[0], save[len(save)-1]
	if len(save) == 1 && last.Table == "plays" && last.Op != "insert" {
		last.from = last.ID
		return last
	}
	if first.Table == "plays" && first.Op == "insert" {
		// Undone by its own row alone: the Trash keeps a play's players.
		first.from = first.ID
		first.Fields = append(slices.Clone(first.Fields), playersChanged(nil, after)...)
		return first
	}
	told := Change{ID: last.ID, from: first.ID, At: last.At, Table: "plays", Op: "update", Undoable: true, playID: last.playID}
	if first.Table == "plays" {
		told.Fields = slices.Clone(first.Fields)
	}
	back := map[int64]bool{} // came off and went on again in this save, as they are now
	for _, c := range save {
		told.Undoable = told.Undoable && c.Undoable
		switch {
		case c.Op == "insert":
			back[c.is.person] = true
		case c.was != nil && back[c.was.person]:
			continue
		}
		told.Superseded = told.Superseded || c.Superseded
	}
	told.Fields = append(told.Fields, playersChanged(at, after)...)
	return told
}

// playersChanged is what differs in who a play had at the table.
func playersChanged(before, after map[int64]seat) []FieldChange {
	tell := func(at map[int64]seat) [3]string {
		seats := slices.SortedFunc(maps.Values(at), func(a, b seat) int {
			return cmp.Or(cmp.Compare(min(a.person, 1), min(b.person, 1)), cmp.Compare(titles.Caseless(a.name), titles.Caseless(b.name)), cmp.Compare(a.person, b.person))
		})
		var all, won []string
		for _, x := range seats {
			all = append(all, x.name)
			if x.won {
				won = append(won, x.name)
			}
		}
		var score string
		if me := at[0].score; me.Int64 != 0 {
			score = strconv.FormatInt(me.Int64, 10)
		}
		return [3]string{jsonList(all), jsonList(won), score}
	}
	was, is := tell(before), tell(after)
	var out []FieldChange
	for i, f := range PlayFields {
		if was[i] != is[i] {
			out = append(out, FieldChange{Field: f, Before: was[i], After: is[i]})
		}
	}
	return out
}

// jsonList is names as a JSON list, "" for none.
func jsonList(names []string) string {
	if len(names) == 0 {
		return ""
	}
	b, _ := json.Marshal(names) // strings always marshal
	return string(b)
}

// undoPlay reverses a save of a play, by the ID History gives it.
func (s *Store) undoPlay(ctx context.Context, userID, entryID, changeID int64) error {
	told, err := s.History(ctx, userID, entryID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(told, func(c Change) bool { return c.ID == changeID && c.Undoable })
	if i < 0 {
		return ErrNotFound
	}
	return s.undoChanges(ctx, userID, entryID, told[i].from, changeID, told[i].playID, false)
}

// playsFirst readies changes to be undone, newest first: a play's own row
// before the players changed with it, so that the undo is in a save's
// order too, and the save that logged a play without its players, who stay
// with it in the Trash.
func playsFirst(changes []Change) []Change {
	seated := map[int64]bool{} // changes that logged a play's players
	last := map[int64]Change{} // each play's logging so far
	for _, c := range slices.Backward(changes) {
		before, logging := last[c.playID]
		switch {
		case c.Table == "plays" && c.Op == "insert":
			last[c.playID] = c
		case logging && c.Op == "insert" && sameSave(c, before):
			seated[c.ID], last[c.playID] = true, c
		default:
			delete(last, c.playID)
		}
	}
	var out []Change
	for _, c := range changes {
		switch {
		case seated[c.ID]:
		case c.Table == "plays":
			at := len(out)
			for at > 0 && out[at-1].Table == "play_players" && out[at-1].playID == c.playID {
				at--
			}
			out = slices.Insert(out, at, c)
		default:
			out = append(out, c)
		}
	}
	return out
}
