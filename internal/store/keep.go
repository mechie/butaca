package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/keep"
	"github.com/mechie/butaca/internal/rank"
)

// The Keep import writes a plan (keep.Assemble) into a user's library.
// Every work is created as a custom work, so the whole history is in at
// once; matching to providers comes after, through the review queue.
// Every row it creates carries a source_ref, which makes a re-run skip
// what's already there:
//   - an entry: keep:work:<item key>
//   - a pass: <the line that opened it>#<season>[/<thread>]
//   - an activity row: <the line it was on>#<season>[/<thread>]
//   - a play: <its line>#<n>
//   - a recommendation: keep:work:<item key>#rec:<person or text>
//
// A work's series becomes one of the user's collections (found by name,
// or created as a series), with the work at its place in it.

// KeepReport says what an import did (or, dry, would do).
type KeepReport struct {
	Works, NewWorks          int // works in the plan; of them, new to the library
	Passes, NewPasses        int
	Activity, NewActivity    int
	Plays, NewPlays          int
	Recommendations, NewRecs int
	People, NewPeople        int // people named by aliases and lines; of them, created
	Backlog                  int // new entries put on the backlog
	Lines, SkippedLines      int
	Gone                     []string     // keys imported before that this plan no longer has
	Reconciled               []LineResult // every line's fate, after the import
}

// errDryRun rolls a dry run's transaction back.
var errDryRun = errors.New("dry run")

// ImportKeep writes plan into the user's library in one transaction.
// aliases seeds people and their aliases first (alias → people's names),
// so a group code on a line names everyone in it. With dry set, nothing
// is kept.
func (s *Store) ImportKeep(ctx context.Context, userID int64, plan keep.Plan, aliases map[string][]string, dry bool) (KeepReport, error) {
	var rep KeepReport
	err := s.tx(ctx, func(tx *sql.Tx) error {
		im := &keepImport{ctx: ctx, tx: tx, user: userID, rep: &rep}
		if err := im.seedPeople(aliases); err != nil {
			return err
		}
		var backlog []keep.PlanWork
		keys := map[string]bool{}
		for _, w := range plan.Works {
			keys[w.Key] = true
			isNew, err := im.work(w)
			if err != nil {
				return fmt.Errorf("%s: %w", w.Key, err)
			}
			if isNew && w.Backlog {
				backlog = append(backlog, w)
			}
		}
		if err := im.backlog(backlog); err != nil {
			return err
		}
		for _, l := range plan.Lines {
			rep.Lines++
			if l.Skip != "" {
				rep.SkippedLines++
			}
		}
		gone, err := queryList(ctx, tx, func(r scanner) (string, error) {
			var ref string
			return ref, r.Scan(&ref)
		}, `SELECT source_ref FROM library_entries WHERE user_id = ? AND deleted_at IS NULL AND source_ref LIKE 'keep:work:%'
			ORDER BY source_ref`, userID)
		if err != nil {
			return err
		}
		for _, ref := range gone {
			if k := strings.TrimPrefix(ref, "keep:work:"); !keys[k] {
				rep.Gone = append(rep.Gone, k)
			}
		}
		if rep.Reconciled, err = reconcileKeep(ctx, tx, userID, plan); err != nil {
			return err
		}
		if dry {
			return errDryRun
		}
		return nil
	})
	if errors.Is(err, errDryRun) {
		err = nil
	}
	return rep, err
}

// RollbackKeep moves every entry a Keep import created to the Trash (its
// passes, activity and plays go with it), so a fixed extraction can be
// imported again. It returns how many entries it trashed.
func (s *Store) RollbackKeep(ctx context.Context, userID int64) (int, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE library_entries SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE user_id = ? AND deleted_at IS NULL AND source_ref LIKE 'keep:work:%'`, userID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

type keepImport struct {
	ctx  context.Context
	tx   *sql.Tx
	user int64
	rep  *KeepReport
	seen map[int64]bool // people counted
}

func (im *keepImport) exec(q string, args ...any) (int64, error) {
	res, err := im.tx.ExecContext(im.ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// exists reports whether a row of table with this source_ref exists under
// the entry (or, for entries, the user).
func (im *keepImport) exists(table string, entryID int64, ref string) (bool, error) {
	owner, id := "entry_id", entryID
	if table == "library_entries" {
		owner, id = "user_id", im.user
	}
	var n int
	err := im.tx.QueryRowContext(im.ctx, `SELECT count(*) FROM `+table+` WHERE `+owner+` = ? AND source_ref = ? AND deleted_at IS NULL`,
		id, ref).Scan(&n)
	return n > 0, err
}

// people resolves names and aliases, counting each person once.
func (im *keepImport) people(names []string) ([]int64, error) {
	count := func() (n int, err error) {
		err = im.tx.QueryRowContext(im.ctx, `SELECT count(*) FROM people WHERE user_id = ?`, im.user).Scan(&n)
		return n, err
	}
	before, err := count()
	if err != nil {
		return nil, err
	}
	ids, err := resolvePeople(im.ctx, im.tx, im.user, names)
	if err != nil {
		return nil, err
	}
	after, err := count()
	if err != nil {
		return nil, err
	}
	im.rep.NewPeople += after - before
	if im.seen == nil {
		im.seen = map[int64]bool{}
	}
	for _, id := range ids {
		if !im.seen[id] {
			im.seen[id] = true
			im.rep.People++
		}
	}
	return ids, nil
}

func (im *keepImport) seedPeople(aliases map[string][]string) error {
	for _, alias := range slices.Sorted(maps.Keys(aliases)) {
		for _, name := range aliases[alias] {
			ids, err := im.people([]string{name})
			if err != nil {
				return err
			}
			if strings.EqualFold(alias, name) {
				continue
			}
			if _, err := im.exec(`INSERT OR IGNORE INTO person_aliases (user_id, alias, person_id) VALUES (?, ?, ?)`,
				im.user, alias, ids[0]); err != nil {
				return err
			}
		}
	}
	return nil
}

// work imports one work; isNew says the entry didn't exist before.
func (im *keepImport) work(w keep.PlanWork) (isNew bool, err error) {
	im.rep.Works++
	ref := "keep:work:" + w.Key
	// The entry imported before, or the one a match merged it into.
	var entryID, workID int64
	err = im.tx.QueryRowContext(im.ctx, `WITH RECURSIVE chain(id, depth) AS (
			SELECT id, 0 FROM library_entries WHERE user_id = ?1 AND source_ref = ?2 AND (deleted_at IS NULL OR merged_into IS NOT NULL)
			UNION SELECT e.merged_into, depth + 1 FROM chain JOIN library_entries e ON e.id = chain.id
			WHERE e.merged_into IS NOT NULL AND depth < 100)
		SELECT e.id, e.work_id FROM chain JOIN library_entries e ON e.id = chain.id
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL ORDER BY depth LIMIT 1`,
		im.user, ref).Scan(&entryID, &workID)
	if errors.Is(err, sql.ErrNoRows) {
		isNew = true
		im.rep.NewWorks++
		if entryID, workID, err = im.create(w, ref); err != nil {
			return false, err
		}
	} else if err != nil {
		return false, err
	}
	// Earliest first, so that a pass marked as a repeat can see the ones
	// before it.
	passes := slices.Clone(w.Passes)
	slices.SortStableFunc(passes, func(a, b keep.PlanPass) int { return cmp.Compare(planKey(a), planKey(b)) })
	for _, p := range passes {
		if err := im.pass(entryID, workID, p); err != nil {
			return false, err
		}
	}
	for i, p := range w.Plays {
		if err := im.play(entryID, p, fmt.Sprintf("%s#%d", p.Ref, i+1)); err != nil {
			return false, err
		}
	}
	for _, r := range w.Recommenders {
		if err := im.recommend(entryID, ref, r); err != nil {
			return false, err
		}
	}
	if w.Series != "" {
		cid, err := collectionByName(im.ctx, im.tx, im.user, w.Series, "series")
		if err != nil {
			return false, err
		}
		if err := addToCollection(im.ctx, im.tx, cid, workID, int(w.SeriesIndex)); err != nil {
			return false, err
		}
	}
	return isNew, nil
}

// create adds the custom work (with its seasons) and the entry. What the
// lines said that matching may need (other titles, creator, series,
// links, doubts, anime and season names) goes in the work's metadata.
func (im *keepImport) create(w keep.PlanWork, ref string) (entryID, workID int64, err error) {
	hints, _ := json.Marshal(map[string]any{"keep": map[string]any{
		"key": w.Key, "alt_titles": w.AltTitles, "year": w.Year, "creator": w.Creator,
		"series": w.Series, "series_index": w.SeriesIndex, "links": w.Links,
		"uncertain": w.Uncertain, "doubts": w.Doubts, "refs": w.Refs,
		"anime": w.Anime, "season_titles": w.SeasonTitles,
	}})
	var release any
	if w.Year > 0 {
		release = strconv.Itoa(w.Year)
	}
	workID, err = im.exec(`INSERT INTO works (type, title, release_date, is_custom, metadata, created_by) VALUES (?, ?, ?, 1, ?, ?)`,
		w.Type, w.Title, release, string(hints), im.user)
	if err != nil {
		return 0, 0, err
	}
	for n := 1; n <= w.Seasons; n++ {
		if err := insertSeason(im.ctx, im.tx, workID, n, w.Title); err != nil {
			return 0, 0, err
		}
	}
	entryID, err = im.exec(`INSERT INTO library_entries (user_id, work_id, notes, source_ref) VALUES (?, ?, ?, ?)`,
		im.user, workID, nullString(w.Notes), ref)
	return entryID, workID, err
}

// planKey places a planned pass as PassInput.Key places a logged one.
func planKey(p keep.PlanPass) fuzzy.Date {
	return fuzzy.Date(cmp.Or(p.Started, p.Finished))
}

func (im *keepImport) pass(entryID, workID int64, p keep.PlanPass) error {
	im.rep.Passes++
	suffix := passSuffix(p)
	ref := p.Ref + suffix
	var passID int64
	err := im.tx.QueryRowContext(im.ctx, `SELECT id FROM passes WHERE entry_id = ? AND source_ref = ? AND deleted_at IS NULL`,
		entryID, ref).Scan(&passID)
	if errors.Is(err, sql.ErrNoRows) {
		im.rep.NewPasses++
		var season int64
		if p.Season > 0 {
			err := im.tx.QueryRowContext(im.ctx, `SELECT id FROM works WHERE parent_id = ? AND sort_index = ? AND deleted_at IS NULL`,
				workID, p.Season).Scan(&season)
			if err != nil {
				return fmt.Errorf("season %d: %w", p.Season, err)
			}
		}
		repeat := p.Repeat
		if repeat {
			_, earlier, err := previousPass(im.ctx, im.tx, entryID, season, newPassID, planKey(p))
			if err != nil {
				return err
			}
			repeat = !earlier
		}
		var hours any
		if p.Hours > 0 {
			hours = p.Hours
		}
		passID, err = im.exec(`INSERT INTO passes (entry_id, season_work_id, status, ongoing, started, finished, notes,
				format, platform, completion, hours, progress, is_repeat, source_ref, source_order)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			entryID, nullID(season), p.Status, boolInt(p.Ongoing), nullString(p.Started), nullString(p.Finished), nullString(p.Notes),
			nullString(p.Format), nullString(p.Platform), nullString(p.Completion), hours, nullString(p.Progress),
			boolInt(repeat), ref, p.Order)
		if err != nil {
			return err
		}
		ids, err := im.people(p.Companions)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := im.exec(`INSERT OR IGNORE INTO pass_people (pass_id, person_id) VALUES (?, ?)`, passID, id); err != nil {
				return err
			}
		}
	} else if err != nil {
		return err
	}
	for _, s := range p.Seen {
		im.rep.Activity++
		aref := s.Ref + suffix
		if ok, err := im.exists("activity", entryID, aref); err != nil || ok {
			if err != nil {
				return err
			}
			continue
		}
		im.rep.NewActivity++
		if _, err := im.exec(`INSERT INTO activity (entry_id, pass_id, date, source_ref) VALUES (?, ?, ?, ?)`,
			entryID, passID, strconv.Itoa(s.Year), aref); err != nil {
			return err
		}
	}
	return nil
}

func (im *keepImport) play(entryID int64, p keep.PlanPlay, ref string) error {
	im.rep.Plays++
	if ok, err := im.exists("plays", entryID, ref); err != nil || ok {
		return err
	}
	im.rep.NewPlays++
	playID, err := im.exec(`INSERT INTO plays (entry_id, date, outcome, notes, source_ref) VALUES (?, ?, ?, ?, ?)`,
		entryID, nullString(p.Date), p.Outcome, nullString(p.Notes), ref)
	if err != nil {
		return err
	}
	won := p.Won != nil && *p.Won && p.Outcome == "competitive"
	var score any
	if p.Score != nil {
		score = *p.Score
	}
	if _, err := im.exec(`INSERT INTO play_players (play_id, person_id, is_self, is_winner, score) VALUES (?, NULL, 1, ?, ?)`,
		playID, boolInt(won), score); err != nil {
		return err
	}
	others, err := im.people(append(slices.Clone(p.Players), p.Winners...))
	if err != nil {
		return err
	}
	winners := map[int64]bool{}
	if p.Outcome == "competitive" && len(p.Winners) > 0 {
		ids, err := im.people(p.Winners)
		if err != nil {
			return err
		}
		for _, id := range ids {
			winners[id] = true
		}
	}
	for _, id := range others {
		if _, err := im.exec(`INSERT OR IGNORE INTO play_players (play_id, person_id, is_self, is_winner) VALUES (?, ?, 0, ?)`,
			playID, id, boolInt(winners[id])); err != nil {
			return err
		}
	}
	return nil
}

func (im *keepImport) recommend(entryID int64, workRef string, r keep.Rec) error {
	im.rep.Recommendations++
	ref := workRef + "#rec:" + cmp.Or(r.Person, r.Text)
	if ok, err := im.exists("recommendations", entryID, ref); err != nil || ok {
		return err
	}
	im.rep.NewRecs++
	if r.Text != "" {
		_, err := im.exec(`INSERT INTO recommendations (entry_id, free_text, source_ref) VALUES (?, ?, ?)`, entryID, r.Text, ref)
		return err
	}
	ids, err := im.people([]string{r.Person})
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := im.exec(`INSERT INTO recommendations (entry_id, person_id, source_ref) VALUES (?, ?, ?)`, entryID, id, ref); err != nil {
			return err
		}
	}
	return nil
}

// backlog puts new backlog entries at the bottom of the backlog, in the
// order of the latest list each was on.
func (im *keepImport) backlog(ws []keep.PlanWork) error {
	slices.SortStableFunc(ws, func(a, b keep.PlanWork) int {
		return cmp.Or(-cmp.Compare(a.BacklogOrder[0], b.BacklogOrder[0]), cmp.Compare(a.BacklogOrder[1], b.BacklogOrder[1]))
	})
	key, err := backlogKeyAtEnd(im.ctx, im.tx, im.user)
	if err != nil {
		return err
	}
	for i, w := range ws {
		if i > 0 {
			if key, err = rank.Between(key, ""); err != nil {
				return err
			}
		}
		if _, err := im.tx.ExecContext(im.ctx, `UPDATE library_entries SET in_backlog = 1, backlog_rank = ?, source_order = ?
			WHERE user_id = ? AND source_ref = ? AND deleted_at IS NULL`,
			key, w.BacklogOrder[1], im.user, "keep:work:"+w.Key); err != nil {
			return err
		}
		im.rep.Backlog++
	}
	return nil
}

// Line fates in a reconciliation, which accounts for every line of an
// extraction against what the library holds now.
const (
	LineImported = "imported" // everything it describes is in the library
	LineMerged   = "merged"   // the same, on an entry a match merged its own into
	LineSkipped  = "skipped"  // it describes nothing (the extraction says why)
	LineFailed   = "failed"   // something it describes is missing or in the Trash
)

// LineResult is what became of one line of the plan.
type LineResult struct {
	Ref    string
	Fate   string
	Reason string // skipped: the extraction's reason
	Works  []LineWork
}

// LineWork is one work a line describes, as the library has it now.
type LineWork struct {
	Key      string
	Title    string // the entry's work now (a match may have retitled it); "" if there is none
	Custom   bool
	Merged   bool // the import's entry was merged into this one
	Passes   int  // the line's own rows, in the library
	Activity int
	Plays    int
	Missing  []string // what isn't there: "not in the library", "in the Trash", "pass missing", "play in the Trash", ...
}

// passSuffix tells apart the passes (and activity rows) of the works and
// seasons one line describes.
func passSuffix(p keep.PlanPass) string {
	s := "#" + strconv.Itoa(p.Season)
	if p.Thread != "" {
		s += "/" + p.Thread
	}
	return s
}

// ReconcileKeep accounts for every line of plan against the user's
// library: each is imported, merged, skipped or failed.
func (s *Store) ReconcileKeep(ctx context.Context, userID int64, plan keep.Plan) ([]LineResult, error) {
	return reconcileKeep(ctx, s.DB, userID, plan)
}

func reconcileKeep(ctx context.Context, q querier, userID int64, plan keep.Plan) ([]LineResult, error) {
	type entry struct {
		id, mergedInto int64
		ref, title     string
		trashed        bool
		custom         bool
	}
	entries, err := queryList(ctx, q, func(r scanner) (entry, error) {
		var e entry
		var ref sql.NullString
		var into sql.NullInt64
		err := r.Scan(&e.id, &ref, &into, &e.trashed, &e.title, &e.custom)
		e.ref, e.mergedInto = ref.String, into.Int64
		return e, err
	}, `SELECT e.id, e.source_ref, e.merged_into, e.deleted_at IS NOT NULL, w.title, w.is_custom
		FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.user_id = ? ORDER BY e.id`, userID)
	if err != nil {
		return nil, err
	}
	// An entry by its ref: a live one, else one merged into another, else
	// one in the Trash.
	rank := func(e entry) int {
		switch {
		case !e.trashed:
			return 2
		case e.mergedInto != 0:
			return 1
		}
		return 0
	}
	byID := map[int64]entry{}
	byRef := map[string]entry{}
	for _, e := range entries {
		byID[e.id] = e
		if old, ok := byRef[e.ref]; e.ref != "" && (!ok || rank(e) >= rank(old)) {
			byRef[e.ref] = e
		}
	}
	// rows[entry][source_ref] says whether the row is live.
	rows := map[string]map[int64]map[string]bool{}
	for _, table := range []string{"passes", "activity", "plays"} {
		type row struct {
			entry int64
			ref   string
			live  bool
		}
		rs, err := queryList(ctx, q, func(r scanner) (row, error) {
			var x row
			return x, r.Scan(&x.entry, &x.ref, &x.live)
		}, `SELECT t.entry_id, t.source_ref, t.deleted_at IS NULL FROM `+table+` t
			JOIN library_entries e ON e.id = t.entry_id WHERE e.user_id = ? AND t.source_ref LIKE 'keep:%'`, userID)
		if err != nil {
			return nil, err
		}
		m := map[int64]map[string]bool{}
		for _, x := range rs {
			if m[x.entry] == nil {
				m[x.entry] = map[string]bool{}
			}
			m[x.entry][x.ref] = m[x.entry][x.ref] || x.live
		}
		rows[table] = m
	}

	// What each line should have made, per work.
	type want struct{ passes, activity, plays []string }
	wants := map[string]map[string]*want{} // line → key → rows
	need := func(line, key string) *want {
		if wants[line] == nil {
			wants[line] = map[string]*want{}
		}
		if wants[line][key] == nil {
			wants[line][key] = &want{}
		}
		return wants[line][key]
	}
	for _, w := range plan.Works {
		for _, p := range w.Passes {
			suffix := passSuffix(p)
			need(p.Ref, w.Key).passes = append(need(p.Ref, w.Key).passes, p.Ref+suffix)
			for _, s := range p.Seen {
				need(s.Ref, w.Key).activity = append(need(s.Ref, w.Key).activity, s.Ref+suffix)
			}
		}
		for i, p := range w.Plays {
			need(p.Ref, w.Key).plays = append(need(p.Ref, w.Key).plays, fmt.Sprintf("%s#%d", p.Ref, i+1))
		}
	}

	out := make([]LineResult, 0, len(plan.Lines))
	for _, l := range plan.Lines {
		res := LineResult{Ref: l.Ref, Fate: LineImported, Reason: l.Skip}
		if l.Skip != "" {
			res.Fate = LineSkipped
		}
		for _, key := range l.Keys {
			lw := LineWork{Key: key}
			e, ok := byRef["keep:work:"+key]
			// Follow merges to the entry that holds the rows now.
			for hops := 0; ok && e.mergedInto != 0 && hops < 100; hops++ {
				e, ok = byID[e.mergedInto]
				lw.Merged = true
			}
			if !ok {
				lw.Missing = append(lw.Missing, "not in the library")
				res.Works = append(res.Works, lw)
				res.Fate = LineFailed
				continue
			}
			lw.Title, lw.Custom = e.title, e.custom
			if e.trashed {
				lw.Missing = append(lw.Missing, "in the Trash")
			}
			wt := need(l.Ref, key)
			for _, c := range []struct {
				table, name string
				refs        []string
				n           *int
			}{
				{"passes", "pass", wt.passes, &lw.Passes},
				{"activity", "activity row", wt.activity, &lw.Activity},
				{"plays", "play", wt.plays, &lw.Plays},
			} {
				for _, ref := range c.refs {
					live, ok := rows[c.table][e.id][ref]
					switch {
					case !ok:
						lw.Missing = append(lw.Missing, c.name+" missing")
					case !live:
						lw.Missing = append(lw.Missing, c.name+" in the Trash")
					case !e.trashed:
						*c.n++
					}
				}
			}
			if len(lw.Missing) > 0 {
				res.Fate = LineFailed
			} else if lw.Merged && res.Fate == LineImported {
				res.Fate = LineMerged
			}
			res.Works = append(res.Works, lw)
		}
		out = append(out, res)
	}
	return out, nil
}
