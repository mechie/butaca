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

// Record runs fn in one transaction for the assistant behind grant: every
// Store and Shared method called with fn's context joins it. If fn
// changed anything, the action is recorded with the subject fn returns,
// and its ID returned; otherwise the ID is 0. An error from fn rolls
// everything back.
func (s *Store) Record(ctx context.Context, userID, grantID int64, tool string,
	fn func(ctx context.Context) (subject string, err error)) (int64, error) {
	var id int64
	err := withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		var before int64
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM change_log`).Scan(&before); err != nil {
			return err
		}
		subject, err := fn(ctx)
		if err != nil {
			return err
		}
		var first, last sql.NullInt64
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT min(id), max(id), count(DISTINCT entry_id) FILTER (WHERE user_id = ?)
			FROM change_log WHERE id > ?`, userID, before).Scan(&first, &last, &count); err != nil {
			return err
		}
		if !first.Valid {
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

const actionSelect = `SELECT id, grant_id, tool, subject, count, first_change, last_change, at,
	coalesce(undone_at, ''), coalesce(undone_by, '') FROM agent_actions`

func scanAction(r scanner) (Action, error) {
	var a Action
	return a, r.Scan(&a.ID, &a.GrantID, &a.Tool, &a.Subject, &a.Count, &a.First, &a.Last, &a.At, &a.UndoneAt, &a.UndoneBy)
}

// MaxActionsShown is how many of a connection's actions its page lists.
const MaxActionsShown = 200

// Actions returns what the assistant behind one of the user's grants did,
// newest first, at most MaxActionsShown of them.
func (s *Store) Actions(ctx context.Context, userID, grantID int64) ([]Action, error) {
	return queryList(ctx, s.q(ctx), scanAction, actionSelect+` WHERE user_id = ? AND grant_id = ? ORDER BY id DESC LIMIT ?`,
		userID, grantID, MaxActionsShown)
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
// entry it added goes to the Trash (and its rows waiting in the review
// queue leave it), one it trashed comes back, and its other changes are
// undone as UndoChanges does. It's refused, as UndoChanges is, when the
// user has changed those fields since, or logged anything on an entry it
// added (a pass, a tag); an action undone already is ErrNotFound.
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
		entries, err := s.ActionEntries(ctx, userID, a)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.Added {
				// Matched into an entry the user had: its data lives on
				// there, which this can't take back.
				var merged bool
				if err := tx.QueryRowContext(ctx, `SELECT merged_into IS NOT NULL FROM library_entries WHERE id = ?`, e.EntryID).Scan(&merged); err != nil {
					return err
				}
				if merged {
					return invalid("undo", "error.undo_changed")
				}
				if !e.Live {
					continue
				}
				// What the user logged on it since would go to the Trash
				// with it: refused, as a field changed since is.
				if later, err := laterEdits(ctx, tx, userID, e.EntryID, a.Last); err != nil || later {
					if err == nil {
						err = invalid("undo", "error.undo_changed")
					}
					return err
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM matches WHERE user_id = ? AND status IN ('pending', 'review', 'failed')
					AND work_id = (SELECT work_id FROM library_entries WHERE id = ?)`, userID, e.EntryID); err != nil {
					return err
				}
				if err := s.TrashEntry(ctx, userID, e.EntryID); err != nil {
					return err
				}
				continue
			}
			if e.Trashed && !e.Live {
				// Restored and trashed again since: the user's call stands.
				var again int
				if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE id > ? AND table_name = 'library_entries'
					AND row_id = ? AND op IN ('delete', 'restore')`, a.Last, e.EntryID).Scan(&again); err != nil {
					return err
				}
				if again > 0 {
					return invalid("undo", "error.undo_changed")
				}
				if err := s.Restore(ctx, userID, "entry", e.EntryID); err != nil {
					return err
				}
			}
			if !slices.ContainsFunc(e.Changes, func(c Change) bool { return c.inRange }) {
				continue
			}
			if err := s.UndoChanges(ctx, userID, e.EntryID, a.First, a.Last); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE agent_actions SET undone_at = `+nowSQL+`, undone_by = ? WHERE id = ?`, by, a.ID)
		return err
	})
}

// laterEdits says whether the user changed an entry after change after:
// logged anything on it (a pass, a tag), or changed its backlog, score
// or notes. Reordering the backlog doesn't count, nor matching its work.
func laterEdits(ctx context.Context, tx *sql.Tx, userID, entryID, after int64) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE id > ? AND user_id = ? AND entry_id = ?
		AND (table_name NOT IN ('library_entries', 'works')
			OR (table_name = 'library_entries' AND op = 'update' AND (
				before ->> 'in_backlog' IS NOT after ->> 'in_backlog' OR before ->> 'score' IS NOT after ->> 'score'
				OR before ->> 'notes' IS NOT after ->> 'notes')))`, after, userID, entryID).Scan(&n)
	return n > 0, err
}

// ActionBy is which assistant made the changes from First to Last.
type ActionBy struct {
	First, Last int64
	Name        string // the connection's or token's name
}

// ActionsBetween returns the user's actions with changes from from to
// to, and the name of the assistant behind each: an entry's history
// marks what assistants did.
func (s *Store) ActionsBetween(ctx context.Context, userID, from, to int64) ([]ActionBy, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (ActionBy, error) {
		var a ActionBy
		return a, r.Scan(&a.First, &a.Last, &a.Name)
	}, `SELECT a.first_change, a.last_change, coalesce(c.name, g.name, '')
		FROM agent_actions a JOIN oauth_grants g ON g.id = a.grant_id LEFT JOIN oauth_clients c ON c.id = g.client_id
		WHERE a.user_id = ? AND a.last_change >= ? AND a.first_change <= ?
		ORDER BY a.first_change`, userID, from, to)
}
