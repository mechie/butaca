package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/rank"
)

// Work is an item in the shared catalog. A show's seasons are works with
// ParentID set to the show and SortIndex to the season number.
type Work struct {
	ID            int64
	Type          string
	Title         string
	OriginalTitle string
	ReleaseDate   fuzzy.Date
	ParentID      int64
	SortIndex     int
	IsCustom      bool
	CoverPath     string         // file name in the covers folder
	ExternalIDs   map[string]any // provider IDs, e.g. {"tmdb": 438631}
}

// Entry is a user's library entry for a work.
type Entry struct {
	ID          int64
	Work        Work
	Seasons     []Work // shows only, by season number
	InBacklog   bool
	BacklogRank string
	Score       int // board games only; 0 = none
	Notes       string
	AddedAt     string
	DeletedAt   string
}

// NewEntry is what the add form collects: a custom work and how to file it.
type NewEntry struct {
	Type          string
	Title         string
	OriginalTitle string
	ReleaseDate   fuzzy.Date
	Seasons       int // shows: how many seasons to create
	Backlog       bool
}

func (n *NewEntry) validate() error {
	n.Title = strings.TrimSpace(n.Title)
	n.OriginalTitle = strings.TrimSpace(n.OriginalTitle)
	if !oneOf(n.Type, WorkTypes) {
		return invalid("type", "error.type")
	}
	if n.Title == "" {
		return invalid("title", "error.required")
	}
	if n.Seasons < 0 || n.Seasons > 100 || (n.Seasons > 0 && n.Type != "show") {
		return invalid("seasons", "error.seasons")
	}
	return nil
}

// AddEntry creates a custom work (with its seasons) and the user's entry
// for it. A backlog entry goes to the bottom of the backlog.
func (s *Store) AddEntry(ctx context.Context, userID int64, n NewEntry) (int64, error) {
	if err := n.validate(); err != nil {
		return 0, err
	}
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO works (type, title, original_title, release_date, is_custom) VALUES (?, ?, ?, ?, 1)`,
			n.Type, n.Title, nullString(n.OriginalTitle), n.ReleaseDate.Null())
		if err != nil {
			return err
		}
		workID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		for i := 1; i <= n.Seasons; i++ {
			if err := insertSeason(ctx, tx, workID, i, n.Title); err != nil {
				return err
			}
		}
		var key any
		if n.Backlog {
			k, err := backlogKeyAtEnd(ctx, tx, userID)
			if err != nil {
				return err
			}
			key = k
		}
		res, err = tx.ExecContext(ctx,
			`INSERT INTO library_entries (user_id, work_id, in_backlog, backlog_rank) VALUES (?, ?, ?, ?)`,
			userID, workID, boolInt(n.Backlog), key)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

func insertSeason(ctx context.Context, tx *sql.Tx, showID int64, n int, showTitle string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO works (type, title, parent_id, sort_index, is_custom) VALUES ('show', ?, ?, ?, 1)`,
		showTitle+" S"+strconv.Itoa(n), showID, n)
	return err
}

// Duplicates returns the user's live entries whose work has this type and
// title (ignoring case), to warn before adding the same thing twice.
func (s *Store) Duplicates(ctx context.Context, userID int64, typ, title string) ([]Entry, error) {
	return queryList(ctx, s.DB, scanEntry, entrySelect+`
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND w.type = ? AND lower(w.title) = lower(?)`,
		userID, typ, strings.TrimSpace(title))
}

const entrySelect = `SELECT e.id, e.in_backlog, coalesce(e.backlog_rank, ''), coalesce(e.score, 0),
	coalesce(e.notes, ''), e.added_at, coalesce(e.deleted_at, ''),
	w.id, w.type, w.title, coalesce(w.original_title, ''), coalesce(w.release_date, ''),
	coalesce(w.parent_id, 0), coalesce(w.sort_index, 0), w.is_custom, coalesce(w.cover_path, ''), w.external_ids
	FROM library_entries e JOIN works w ON w.id = e.work_id`

func scanEntry(r scanner) (Entry, error) {
	var e Entry
	var date, ids string
	err := r.Scan(&e.ID, &e.InBacklog, &e.BacklogRank, &e.Score, &e.Notes, &e.AddedAt, &e.DeletedAt,
		&e.Work.ID, &e.Work.Type, &e.Work.Title, &e.Work.OriginalTitle, &date,
		&e.Work.ParentID, &e.Work.SortIndex, &e.Work.IsCustom, &e.Work.CoverPath, &ids)
	e.Work.ReleaseDate = fuzzy.Date(date)
	if err == nil {
		err = json.Unmarshal([]byte(ids), &e.Work.ExternalIDs)
	}
	return e, err
}

// Entry returns one of the user's live entries, with its seasons.
func (s *Store) Entry(ctx context.Context, userID, id int64) (Entry, error) {
	e, err := scanEntry(s.DB.QueryRowContext(ctx,
		entrySelect+` WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	if err != nil {
		return e, err
	}
	e.Seasons, err = s.seasons(ctx, e.Work.ID)
	return e, err
}

func (s *Store) seasons(ctx context.Context, showID int64) ([]Work, error) {
	return queryList(ctx, s.DB, func(r scanner) (Work, error) {
		var w Work
		var date string
		err := r.Scan(&w.ID, &w.Type, &w.Title, &w.OriginalTitle, &date, &w.ParentID, &w.SortIndex, &w.IsCustom, &w.CoverPath)
		w.ReleaseDate = fuzzy.Date(date)
		return w, err
	}, `SELECT id, type, title, coalesce(original_title, ''), coalesce(release_date, ''),
		parent_id, coalesce(sort_index, 0), is_custom, coalesce(cover_path, '')
		FROM works WHERE parent_id = ? AND deleted_at IS NULL ORDER BY sort_index, id`, showID)
}

// EntryEdit is the editable part of an entry and its work.
type EntryEdit struct {
	Title         string
	OriginalTitle string
	ReleaseDate   fuzzy.Date
	Notes         string
	Score         int // board games only
}

// UpdateEntry saves an edited entry. The work's fields are shared with
// other users of the same work, so only custom works can be edited here.
func (s *Store) UpdateEntry(ctx context.Context, userID, id int64, ed EntryEdit) error {
	ed.Title = strings.TrimSpace(ed.Title)
	if ed.Title == "" {
		return invalid("title", "error.required")
	}
	if ed.Score < 0 || ed.Score > 10 {
		return invalid("score", "error.score")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var workID int64
		var typ string
		var custom bool
		err := tx.QueryRowContext(ctx, `SELECT w.id, w.type, w.is_custom FROM library_entries e JOIN works w ON w.id = e.work_id
			WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL`, id, userID).Scan(&workID, &typ, &custom)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if ed.Score != 0 && typ != "board_game" {
			return invalid("score", "error.score_board_games")
		}
		if custom {
			if _, err := tx.ExecContext(ctx, `UPDATE works SET title = ?, original_title = ?, release_date = ?, updated_at = `+nowSQL+`
				WHERE id = ?`, ed.Title, nullString(ed.OriginalTitle), ed.ReleaseDate.Null(), workID); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE library_entries SET notes = ?, score = ?, updated_at = `+nowSQL+` WHERE id = ?`,
			nullString(ed.Notes), nullInt(ed.Score), id)
		return err
	})
}

// SetEntryScore sets a board game's score (0 clears it).
func (s *Store) SetEntryScore(ctx context.Context, userID, id int64, score int) error {
	if score < 0 || score > 10 {
		return invalid("score", "error.score")
	}
	return mustAffect(s.DB.ExecContext(ctx, `UPDATE library_entries SET score = ?, updated_at = `+nowSQL+`
		WHERE id = ? AND user_id = ? AND deleted_at IS NULL
		AND (SELECT type FROM works WHERE id = work_id) = 'board_game'`, nullInt(score), id, userID))
}

// AddSeason appends the next season to a show.
func (s *Store) AddSeason(ctx context.Context, userID, entryID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var workID int64
		var title, typ string
		err := tx.QueryRowContext(ctx, `SELECT w.id, w.title, w.type FROM library_entries e JOIN works w ON w.id = e.work_id
			WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL`, entryID, userID).Scan(&workID, &title, &typ)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if typ != "show" {
			return invalid("seasons", "error.seasons")
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(sort_index), 0) + 1 FROM works WHERE parent_id = ? AND deleted_at IS NULL`,
			workID).Scan(&n); err != nil {
			return err
		}
		return insertSeason(ctx, tx, workID, n, title)
	})
}

// TrashEntry moves an entry to the Trash, with everything hanging off it.
func (s *Store) TrashEntry(ctx context.Context, userID, id int64) error {
	return mustAffect(s.DB.ExecContext(ctx, `UPDATE library_entries SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, id, userID))
}

// SetBacklog puts an entry on the backlog (at the bottom) or takes it off.
func (s *Store) SetBacklog(ctx context.Context, userID, id int64, on bool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var key any
		if on {
			k, err := backlogKeyAtEnd(ctx, tx, userID)
			if err != nil {
				return err
			}
			key = k
		}
		return mustAffect(tx.ExecContext(ctx, `UPDATE library_entries
			SET in_backlog = ?, backlog_rank = CASE WHEN ? THEN coalesce(CASE WHEN in_backlog THEN backlog_rank END, ?) END,
			updated_at = `+nowSQL+`
			WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, boolInt(on), on, key, id, userID))
	})
}

func backlogKeyAtEnd(ctx context.Context, tx *sql.Tx, userID int64) (string, error) {
	var last string
	err := tx.QueryRowContext(ctx, `SELECT coalesce(max(backlog_rank), '') FROM library_entries
		WHERE user_id = ? AND in_backlog = 1 AND deleted_at IS NULL`, userID).Scan(&last)
	if err != nil {
		return "", err
	}
	return rank.Between(last, "")
}

// Backlog moves.
const (
	MoveTop    = "top"
	MoveUp     = "up"
	MoveDown   = "down"
	MoveBottom = "bottom"
)

// MoveBacklog moves an entry within the backlog of its own type: one place
// up or down, or to the top or bottom. Only that entry's key changes.
func (s *Store) MoveBacklog(ctx context.Context, userID, id int64, move string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var typ string
		err := tx.QueryRowContext(ctx, `SELECT w.type FROM library_entries e JOIN works w ON w.id = e.work_id
			WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL AND e.in_backlog = 1`, id, userID).Scan(&typ)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// The whole backlog, so keys stay ordered across types too.
		type item struct {
			id   int64
			key  string
			same bool
		}
		items, err := queryList(ctx, tx, func(r scanner) (item, error) {
			var it item
			err := r.Scan(&it.id, &it.key, &it.same)
			return it, err
		}, `SELECT e.id, e.backlog_rank, w.type = ? FROM library_entries e JOIN works w ON w.id = e.work_id
			WHERE e.user_id = ? AND e.in_backlog = 1 AND e.deleted_at IS NULL ORDER BY e.backlog_rank, e.id`, typ, userID)
		if err != nil {
			return err
		}
		pos := -1
		var same []int // indexes of same-type items in items
		for i, it := range items {
			if it.same {
				same = append(same, i)
			}
			if it.id == id {
				pos = len(same) - 1
			}
		}
		// Place the entry between items[lo] and items[hi] (-1 / len = open).
		var lo, hi int
		switch move {
		case MoveTop:
			if pos == 0 {
				return nil
			}
			lo, hi = -1, 0
		case MoveBottom:
			if pos == len(same)-1 {
				return nil
			}
			lo, hi = len(items)-1, len(items)
		case MoveUp:
			if pos == 0 {
				return nil
			}
			hi = same[pos-1]
			lo = hi - 1
		case MoveDown:
			if pos == len(same)-1 {
				return nil
			}
			lo = same[pos+1]
			hi = lo + 1
		default:
			return invalid("move", "error.move")
		}
		a, b := "", ""
		if lo >= 0 {
			a = items[lo].key
		}
		if hi < len(items) {
			b = items[hi].key
		}
		if a == b {
			// Two items share a key (e.g. imported data); nothing fits between.
			return errors.New("backlog keys collide; reorder with distinct keys")
		}
		key, err := rank.Between(a, b)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE library_entries SET backlog_rank = ?, updated_at = `+nowSQL+` WHERE id = ?`, key, id)
		return err
	})
}
