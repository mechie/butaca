package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
)

// An assistant connected with write access acts through Record: each of
// its tool calls runs in one transaction, and one that changed anything
// leaves an agent_actions row naming the change_log rows it wrote. The
// whole action is undone at once (UndoAction): entries it added go to the
// Trash, entries it trashed come back, and its other changes are undone
// as an entry's history undoes them.

// Action is one tool call of an assistant's that changed something.
type Action struct {
	ID          int64
	GrantID     int64
	Tool        string
	Subject     string // what it acted on: a title
	Count       int    // how many entries it touched
	First, Last int64  // its change_log rows
	At          string
	UndoneAt    string
	UndoneBy    string // user or assistant
}

// Undone reports whether the action was undone.
func (a Action) Undone() bool { return a.UndoneAt != "" }

// Who undid an action.
const (
	UndoneByUser      = "user"
	UndoneByAssistant = "assistant"
)

// ErrGrantEnded is a write by a connection revoked or expired meanwhile.
var ErrGrantEnded = errors.New("the connection was revoked or has expired")

// Record runs fn in one transaction for the assistant behind grant: every
// Store and Shared method called with fn's context joins it. If fn
// changed anything, the action is recorded with the subject fn returns,
// and its ID returned; otherwise the ID is 0. An error from fn rolls
// everything back.
func (s *Store) Record(ctx context.Context, userID, grantID int64, tool string,
	fn func(ctx context.Context) (subject string, err error)) (int64, error) {
	return s.RecordAs(ctx, userID, grantID, func(ctx context.Context) (string, string, error) {
		subject, err := fn(ctx)
		return tool, subject, err
	})
}

// RecordAs is Record for a call that knows only in the write which tool
// tells what it did: adding a work the user has by then may only note who
// recommended it. With no tool, what it changed is only the catalog's (a
// show's new season): kept, but no action of the user's to undo.
func (s *Store) RecordAs(ctx context.Context, userID, grantID int64,
	fn func(ctx context.Context) (tool, subject string, err error)) (int64, error) {
	var id int64
	err := withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		// Checked in the write: a revoke before it commits stops it.
		if err := grantLive(ctx, tx, userID, grantID); err != nil {
			return err
		}
		before, err := lastChange(ctx, tx)
		if err != nil {
			return err
		}
		tool, subject, err := fn(ctx)
		if err != nil {
			return err
		}
		var first, last sql.NullInt64
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT min(id), max(id), count(DISTINCT entry_id) FILTER (WHERE user_id = ?)
			FROM change_log WHERE id > ?`, userID, before).Scan(&first, &last, &count); err != nil {
			return err
		}
		if !first.Valid || tool == "" {
			return nil
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO agent_actions (user_id, grant_id, tool, subject, count, first_change, last_change, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, `+nowSQL+`)`, userID, grantID, tool, subject, count, first.Int64, last.Int64)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

// GrantLive is ErrGrantEnded once the user's grant is revoked or expired.
func (s *Store) GrantLive(ctx context.Context, userID, grantID int64) error {
	return grantLive(ctx, s.q(ctx), userID, grantID)
}

func grantLive(ctx context.Context, tx querier, userID, grantID int64) error {
	var live bool
	err := tx.QueryRowContext(ctx, `SELECT revoked_at IS NULL AND expires_at > `+nowSQL+` FROM oauth_grants
		WHERE id = ? AND user_id = ?`, grantID, userID).Scan(&live)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !live {
		return ErrGrantEnded
	}
	return err
}

const actionSelect = `SELECT id, grant_id, tool, subject, count, first_change, last_change, at,
	coalesce(undone_at, ''), coalesce(undone_by, '') FROM agent_actions`

func scanAction(r scanner) (Action, error) {
	var a Action
	return a, r.Scan(&a.ID, &a.GrantID, &a.Tool, &a.Subject, &a.Count, &a.First, &a.Last, &a.At, &a.UndoneAt, &a.UndoneBy)
}

// Actions returns what the assistant behind one of the user's grants did,
// newest first: the window w of them, and how many there are.
func (s *Store) Actions(ctx context.Context, userID, grantID int64, w Window) ([]Action, int, error) {
	var total int
	if err := s.q(ctx).QueryRowContext(ctx, `SELECT count(*) FROM agent_actions WHERE user_id = ? AND grant_id = ?`,
		userID, grantID).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit, args := w.sql()
	as, err := queryList(ctx, s.q(ctx), scanAction, actionSelect+` WHERE user_id = ? AND grant_id = ? ORDER BY id DESC`+limit,
		append([]any{userID, grantID}, args...)...)
	return as, total, err
}

// Action returns one of the user's actions.
func (s *Store) Action(ctx context.Context, userID, id int64) (Action, error) {
	a, err := scanAction(s.q(ctx).QueryRowContext(ctx, actionSelect+` WHERE id = ? AND user_id = ?`, id, userID))
	return a, notFound(err)
}

// ActionEntry is an entry an action touched, and how.
type ActionEntry struct {
	EntryID int64
	Title   string
	Added   bool // the action added it
	Trashed bool // the action moved it to the Trash
	Live    bool // not in the Trash now
	Waiting int  // its works' rows waiting in the review queue (imports)
	Changes []Change
}

// ActionEntries lists the entries an action touched, in the order it
// touched them, each with its changes in the action (newest first).
func (s *Store) ActionEntries(ctx context.Context, userID int64, a Action) ([]ActionEntry, error) {
	type touched struct {
		id                   int64
		title                string
		added, trashed, live bool
		waiting              int
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (touched, error) {
		var t touched
		return t, r.Scan(&t.id, &t.title, &t.added, &t.trashed, &t.live, &t.waiting)
	}, `SELECT e.id, `+shownTitle(ctx, "w")+`,
			EXISTS (SELECT 1 FROM change_log c WHERE c.id BETWEEN ?2 AND ?3 AND c.table_name = 'library_entries' AND c.row_id = e.id AND c.op = 'insert'),
			EXISTS (SELECT 1 FROM change_log c WHERE c.id BETWEEN ?2 AND ?3 AND c.table_name = 'library_entries' AND c.row_id = e.id AND c.op = 'delete'),
			e.deleted_at IS NULL,
			(SELECT count(*) FROM matches m WHERE m.user_id = ?1 AND m.work_id = e.work_id AND m.status IN ('pending', 'review', 'failed'))
		FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND e.id IN (SELECT entry_id FROM change_log WHERE id BETWEEN ?2 AND ?3 AND user_id = ?1 AND entry_id IS NOT NULL)
		ORDER BY (SELECT min(id) FROM change_log c WHERE c.id BETWEEN ?2 AND ?3 AND c.entry_id = e.id)`, userID, a.First, a.Last)
	if err != nil {
		return nil, err
	}
	out := make([]ActionEntry, len(rows))
	for i, t := range rows {
		out[i] = ActionEntry{EntryID: t.id, Title: t.title, Added: t.added, Trashed: t.trashed, Live: t.live, Waiting: t.waiting}
		if out[i].Changes, err = s.history(ctx, userID, t.id, a.First, a.Last, -1); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// UndoAction undoes everything an action did, in one transaction: an
// entry it added goes to the Trash (its matching stops: kept custom), one
// it trashed comes back, and its other changes are undone as UndoChanges
// does. It's refused when undoing would undo something done since
// (undoRefused), and, as UndoChanges is, when the user changed those
// fields since; an action undone already is ErrNotFound. Undone by the
// assistant, its connection must still be live.
func (s *Store) UndoAction(ctx context.Context, userID, id int64, by string) error {
	if by != UndoneByUser && by != UndoneByAssistant {
		return errors.New("undo action: who undoes it?")
	}
	return withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		a, err := s.Action(ctx, userID, id)
		if err != nil {
			return err
		}
		if a.Undone() {
			return ErrNotFound
		}
		if by == UndoneByAssistant {
			if err := grantLive(ctx, tx, userID, a.GrantID); err != nil {
				return err
			}
		}
		entries, err := s.ActionEntries(ctx, userID, a)
		if err != nil {
			return err
		}
		if refused, err := undoRefused(ctx, tx, userID, a, entries); err != nil || refused {
			if err == nil {
				err = invalid("undo", "error.undo_changed")
			}
			return err
		}
		start, err := lastChange(ctx, tx)
		if err != nil {
			return err
		}
		for _, e := range entries {
			switch {
			case e.Added:
				// Its rows waiting for matching or review stop: kept as a
				// custom work, as matches rows are never deleted. Not when
				// another live entry of the user's holds the work now: its
				// matching isn't the action's.
				if _, err := tx.ExecContext(ctx, `UPDATE matches SET status = 'kept_custom', decided_by = 'user', updated_at = `+nowSQL+`
					WHERE user_id = :user AND status IN ('pending', 'review', 'failed')
					AND work_id = (SELECT work_id FROM library_entries WHERE id = :entry)
					AND NOT EXISTS (SELECT 1 FROM library_entries o WHERE o.user_id = :user AND o.work_id = matches.work_id
						AND o.deleted_at IS NULL AND o.id <> :entry)`, sql.Named("user", userID), sql.Named("entry", e.EntryID)); err != nil {
					return err
				}
				if e.Live {
					if err := s.TrashEntry(ctx, userID, e.EntryID); err != nil {
						return err
					}
				}
				continue
			case e.Trashed && !e.Live:
				if err := s.Restore(ctx, userID, "entry", e.EntryID); err != nil {
					return err
				}
			}
			if slices.ContainsFunc(e.Changes, func(c Change) bool { return c.inRange }) {
				// Without the renumbering: those entries are in the list too.
				if err := s.undoChanges(ctx, userID, e.EntryID, a.First, a.Last, 0, false); err != nil {
					return err
				}
			}
		}
		var first, last sql.NullInt64
		if by == UndoneByAssistant {
			if err := tx.QueryRowContext(ctx, `SELECT min(id), max(id) FROM change_log WHERE id > ?`, start).Scan(&first, &last); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE agent_actions SET undone_at = `+nowSQL+`, undone_by = ?, undo_first = ?, undo_last = ?
			WHERE id = ?`, by, first, last, a.ID)
		return err
	})
}

// UndoRefused says whether UndoAction would refuse the action for what
// was done since (undoRefused), given its entries (ActionEntries): the
// connection's page leaves its Undo out.
func (s *Store) UndoRefused(ctx context.Context, userID int64, a Action, entries []ActionEntry) (bool, error) {
	return undoRefused(ctx, s.q(ctx), userID, a, entries)
}

// undoRefused says whether undoing action a would undo something done
// since: a row it added changed since (a pass's score, which would go
// with it), or a row linked to it (a companion on a pass it added); a
// pass's companions it changed changed again since; a field it changed
// changed again since, even back to what it was (the
// user's latest call stands), a score and choosing to give none being
// one field; an entry of it merged into another since
// (its data lives on there); an entry it added, still live, edited since (laterEdits);
// or an entry it trashed, restored and trashed again since.
//
// It starts from the action's own changes and looks up the later ones by
// row and by pass, so its cost is what happened to those, not everything
// the user changed since. CROSS JOIN keeps SQLite to that order, and the
// indexes are named, here and in laterEdits: with statistics from when
// the log was nearly empty (db.Optimize gathers them once a day), SQLite
// reads all of it instead.
func undoRefused(ctx context.Context, tx querier, userID int64, a Action, entries []ActionEntry) (bool, error) {
	var later bool
	if err := tx.QueryRowContext(ctx, `WITH
		did AS MATERIALIZED (SELECT table_name, row_id, op, before, after FROM change_log
			WHERE id BETWEEN :first AND :last AND table_name <> 'works'),
		-- The passes it added, whose rows of any table count, and those it
		-- changed rows of, whose rows of that table do.
		on_pass (pass_id, of_table) AS MATERIALIZED (
			SELECT row_id, NULL FROM did WHERE op = 'insert' AND table_name = 'passes'
			UNION SELECT coalesce(before ->> 'pass_id', after ->> 'pass_id'), table_name FROM did
				WHERE coalesce(before ->> 'pass_id', after ->> 'pass_id') IS NOT NULL)
		SELECT EXISTS (SELECT 1 FROM did r CROSS JOIN change_log l INDEXED BY change_log_row ON l.table_name = r.table_name AND l.row_id = r.row_id
				WHERE l.id > :last AND l.user_id = :user AND CASE r.op WHEN 'insert' THEN r.table_name <> 'library_entries' ELSE
					EXISTS (SELECT 1 FROM json_each(r.after) f WHERE f.key NOT IN ('deleted_at', 'merged_into', 'backlog_rank')
						AND r.before -> f.fullkey IS NOT r.after -> f.fullkey AND l.before -> f.fullkey IS NOT l.after -> f.fullkey)
					OR r.table_name IN ('library_entries', 'passes')
						AND (r.before ->> 'score', r.before ->> 'score_declined') IS NOT (r.after ->> 'score', r.after ->> 'score_declined')
						AND (l.before ->> 'score', l.before ->> 'score_declined') IS NOT (l.after ->> 'score', l.after ->> 'score_declined') END)
			OR EXISTS (SELECT 1 FROM on_pass p CROSS JOIN change_log l INDEXED BY change_log_pass_before ON l.before ->> 'pass_id' = p.pass_id
				WHERE l.id > :last AND l.user_id = :user AND l.table_name = coalesce(p.of_table, l.table_name))
			OR EXISTS (SELECT 1 FROM on_pass p CROSS JOIN change_log l INDEXED BY change_log_pass_after ON l.after ->> 'pass_id' = p.pass_id
				WHERE l.id > :last AND l.user_id = :user AND l.table_name = coalesce(p.of_table, l.table_name))`,
		sql.Named("first", a.First), sql.Named("last", a.Last), sql.Named("user", userID)).Scan(&later); err != nil || later {
		return later, err
	}
	for _, e := range entries {
		var merged bool
		if err := tx.QueryRowContext(ctx, `SELECT merged_into IS NOT NULL FROM library_entries WHERE id = ?`, e.EntryID).Scan(&merged); err != nil {
			return false, err
		}
		if merged {
			return true, nil
		}
		var refused bool
		var err error
		switch {
		case e.Added && e.Live:
			refused, err = laterEdits(ctx, tx, userID, e.EntryID, a.Last)
		case e.Trashed && !e.Live:
			err = tx.QueryRowContext(ctx, `SELECT count(*) > 0 FROM change_log INDEXED BY change_log_row WHERE id > ? AND table_name = 'library_entries'
				AND row_id = ? AND op IN ('delete', 'restore')`, a.Last, e.EntryID).Scan(&refused)
		}
		if err != nil || refused {
			return refused, err
		}
	}
	return false, nil
}

// laterEdits says whether the user changed an entry after change after:
// logged anything on it (a pass, a tag), changed its backlog, score or
// notes, trashed or restored it, or another entry was merged into it. Reordering the backlog doesn't
// count, nor matching its work.
func laterEdits(ctx context.Context, tx querier, userID, entryID, after int64) (bool, error) {
	var edited bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM change_log INDEXED BY change_log_entry WHERE id > :after AND user_id = :user AND entry_id = :entry
			AND (table_name NOT IN ('library_entries', 'works')
				OR (table_name = 'library_entries' AND op IN ('delete', 'restore'))
				OR (table_name = 'library_entries' AND op = 'update' AND (
					before ->> 'in_backlog' IS NOT after ->> 'in_backlog' OR before ->> 'score' IS NOT after ->> 'score'
					OR before ->> 'score_declined' IS NOT after ->> 'score_declined'
					OR before ->> 'notes' IS NOT after ->> 'notes'))))
		OR EXISTS (SELECT 1 FROM library_entries m INDEXED BY library_entries_merged
			CROSS JOIN change_log l INDEXED BY change_log_row ON l.table_name = 'library_entries' AND l.row_id = m.id
			WHERE m.merged_into = :entry AND l.id > :after AND l.user_id = :user
				AND l.after ->> 'merged_into' = :entry AND l.before ->> 'merged_into' IS NULL)`,
		sql.Named("after", after), sql.Named("user", userID), sql.Named("entry", entryID)).Scan(&edited)
	return edited, err
}

// ActionBy is which assistant made the changes from First to Last.
type ActionBy struct {
	First, Last int64
	Name        string // the connection's or token's name
}

// ActionsBetween returns the ranges of the user's actions with changes
// from from to to, and the name of the assistant behind each: an entry's
// history marks what assistants did, undoing included.
func (s *Store) ActionsBetween(ctx context.Context, userID, from, to int64) ([]ActionBy, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (ActionBy, error) {
		var a ActionBy
		return a, r.Scan(&a.First, &a.Last, &a.Name)
	}, `WITH ranges (grant_id, first, last) AS (
			SELECT grant_id, first_change, last_change FROM agent_actions WHERE user_id = :user
			UNION ALL SELECT grant_id, undo_first, undo_last FROM agent_actions WHERE user_id = :user AND undo_first IS NOT NULL)
		SELECT r.first, r.last, coalesce(c.name, g.name, '')
		FROM ranges r JOIN oauth_grants g ON g.id = r.grant_id LEFT JOIN oauth_clients c ON c.id = g.client_id
		WHERE r.last >= :from AND r.first <= :to
		ORDER BY r.first`, sql.Named("user", userID), sql.Named("from", from), sql.Named("to", to))
}
