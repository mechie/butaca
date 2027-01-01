package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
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
	Unreleased    bool           // a season its provider lists as not out yet, dated or not
	CoverPath     string         // file name in the covers folder
	ExternalIDs   map[string]any // provider IDs, e.g. {"tmdb": 438631}
	Links         Links          // IDs at other sites, from Wikidata (works.links)
	// LocalTitle is the title in the viewer's language (works.titles), ""
	// when there is none. Title stays the canonical one: edit forms show it.
	LocalTitle string
	Length     Length
	Genres     []string // genre IDs from its provider data (works.genres), sorted
}

// Shown is the title the viewer sees: LocalTitle, else Title.
func (w Work) Shown() string {
	if w.LocalTitle != "" {
		return w.LocalTitle
	}
	return w.Title
}

// OtherTitles are the titles shown under Shown, muted: the canonical
// title, then the original one, each only when it isn't already there.
func (w Work) OtherTitles() []string {
	seen := []string{w.Shown()}
	for _, t := range []string{w.Title, w.OriginalTitle} {
		if t != "" && !slices.Contains(seen, t) {
			seen = append(seen, t)
		}
	}
	return seen[1:]
}

// Entry is a user's library entry for a work.
type Entry struct {
	ID            int64
	Work          Work
	Seasons       []Work // shows only, by season number
	InBacklog     bool
	BacklogRank   string
	Score         int  // board games only; 0 = none
	ScoreDeclined bool // board games: the user won't give one
	Notes         string
	AddedAt       string
	DeletedAt     string
}

// NewEntry is what the add form collects: a custom work and how to file it.
type NewEntry struct {
	Type          string
	Title         string
	OriginalTitle string
	ReleaseDate   fuzzy.Date
	Seasons       int // shows: how many seasons to create
	Backlog       bool
	Genres        []string // GenreIDs; others are dropped
	// ExternalIDs links the custom work to what it came from, e.g. a
	// Steam app ({"steam": "620"}); nil for none.
	ExternalIDs map[string]any
}

func (n *NewEntry) validate() error {
	n.Title = strings.TrimSpace(n.Title)
	n.OriginalTitle = strings.TrimSpace(n.OriginalTitle)
	if !slices.Contains(WorkTypes, n.Type) {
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
	ids := []byte("{}")
	if len(n.ExternalIDs) > 0 {
		var err error
		if ids, err = json.Marshal(n.ExternalIDs); err != nil {
			return 0, err
		}
	}
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO works (type, title, original_title, release_date, external_ids, is_custom, custom_genres, created_by)
				VALUES (?, ?, ?, ?, ?, 1, ?, ?)`,
			n.Type, n.Title, nullString(n.OriginalTitle), n.ReleaseDate.Null(), string(ids), customGenres(n.Genres), userID)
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
		if id, err = res.LastInsertId(); err != nil || !n.Backlog {
			return err
		}
		return playForLater(ctx, tx, userID, id)
	})
	return id, err
}

func insertSeason(ctx context.Context, tx *sql.Tx, showID int64, n int, showTitle string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO works (type, title, parent_id, sort_index, is_custom, created_by)
			VALUES ('show', ?1, ?2, ?3, 1, (SELECT created_by FROM works WHERE id = ?2))`,
		showTitle+" S"+strconv.Itoa(n), showID, n)
	return err
}

// EntriesOfType returns the user's live entries of this type.
func (s *Store) EntriesOfType(ctx context.Context, userID int64, typ string) ([]Entry, error) {
	return queryList(ctx, s.q(ctx), scanEntry, entrySelect(ctx)+`
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND w.type = ?`, userID, typ)
}

func entrySelect(ctx context.Context) string {
	return `SELECT e.id, e.in_backlog, coalesce(e.backlog_rank, ''), coalesce(e.score, 0), e.score_declined,
	coalesce(e.notes, ''), e.added_at, coalesce(e.deleted_at, ''),
	w.id, w.type, w.title, coalesce(w.original_title, ''), coalesce(` + localTitle(ctx, "w") + `, ''), coalesce(w.release_date, ''),
	coalesce(w.parent_id, 0), coalesce(w.sort_index, 0), w.is_custom, coalesce(w.cover_path, ''), w.external_ids,
	coalesce(w.links, '{}'), ` + lengthCols("w") + `, coalesce(w.genres, '[]')
	FROM library_entries e JOIN works w ON w.id = e.work_id`
}

func scanEntry(r scanner) (Entry, error) {
	var e Entry
	var date, ids, links, genres string
	err := r.Scan(&e.ID, &e.InBacklog, &e.BacklogRank, &e.Score, &e.ScoreDeclined, &e.Notes, &e.AddedAt, &e.DeletedAt,
		&e.Work.ID, &e.Work.Type, &e.Work.Title, &e.Work.OriginalTitle, &e.Work.LocalTitle, &date,
		&e.Work.ParentID, &e.Work.SortIndex, &e.Work.IsCustom, &e.Work.CoverPath, &ids, &links,
		&e.Work.Length.Minutes, &e.Work.Length.Episodes, &e.Work.Length.Aired, &genres)
	e.Work.ReleaseDate = fuzzy.Date(date)
	if err == nil {
		err = json.Unmarshal([]byte(ids), &e.Work.ExternalIDs)
	}
	if err == nil {
		err = json.Unmarshal([]byte(links), &e.Work.Links)
	}
	if err == nil {
		err = json.Unmarshal([]byte(genres), &e.Work.Genres)
	}
	return e, err
}

// Entry returns one of the user's live entries, with its seasons.
func (s *Store) Entry(ctx context.Context, userID, id int64) (Entry, error) {
	e, err := scanEntry(s.q(ctx).QueryRowContext(ctx,
		entrySelect(ctx)+` WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL`, id, userID))

	if err != nil {
		return e, notFound(err)
	}
	e.Seasons, err = s.seasons(ctx, e.Work.ID)
	return e, err
}

// EntryMetadata returns the provider snapshot (works.metadata) of an
// entry's work, nil for a custom work or one without.
func (s *Store) EntryMetadata(ctx context.Context, userID, entryID int64) (json.RawMessage, error) {
	var raw sql.NullString
	err := s.q(ctx).QueryRowContext(ctx, `SELECT w.metadata FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL AND w.is_custom = 0`, entryID, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !raw.Valid) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw.String), nil
}

// EntryFetched is when the entry's work was last fetched from its
// provider; zero for custom works and ones never fetched.
func (s *Store) EntryFetched(ctx context.Context, userID, entryID int64) (time.Time, error) {
	var at sql.NullString
	err := s.q(ctx).QueryRowContext(ctx, `SELECT w.metadata_at FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL AND w.is_custom = 0`, entryID, userID).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !at.Valid {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(tsLayout, at.String)
}

func (s *Store) seasons(ctx context.Context, showID int64) ([]Work, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (Work, error) {
		var w Work
		var date string
		err := r.Scan(&w.ID, &w.Type, &w.Title, &w.OriginalTitle, &date, &w.ParentID, &w.SortIndex, &w.IsCustom, &w.Unreleased, &w.CoverPath,
			&w.Length.Minutes, &w.Length.Episodes, &w.Length.Aired)
		w.ReleaseDate = fuzzy.Date(date)
		return w, err
	}, `SELECT id, type, title, coalesce(original_title, ''), coalesce(release_date, ''),
		parent_id, coalesce(sort_index, 0), is_custom, `+unreleasedSQL("se")+`, coalesce(cover_path, ''), `+lengthCols("se")+`
		FROM works se WHERE parent_id = ? AND deleted_at IS NULL ORDER BY sort_index, id`, showID)
}

// unreleasedSQL tells, from its show's provider snapshot, whether season
// se isn't out yet: a TMDB season with no air date or no episodes, an
// AniList one NOT_YET_RELEASED. A date still to come is the caller's to
// check.
func unreleasedSQL(se string) string {
	return `(` + se + `.is_custom = 0 AND (
		EXISTS (SELECT 1 FROM works sh, json_each(sh.metadata, '$.seasons') j
			WHERE sh.id = ` + se + `.parent_id AND j.value ->> 'id' = ` + se + `.external_ids ->> '$.tmdb'
			AND (coalesce(j.value ->> 'air_date', '') = '' OR j.value ->> 'episode_count' = 0))
		OR EXISTS (SELECT 1 FROM works sh, json_each(sh.metadata, '$.anilist_chain.Seasons') j
			WHERE sh.id = ` + se + `.parent_id AND j.value ->> 'id' = ` + se + `.external_ids ->> '$.anilist'
			AND j.value ->> 'status' = 'NOT_YET_RELEASED')))`
}

// EntryEdit is the editable part of an entry and its work.
type EntryEdit struct {
	Title         string
	OriginalTitle string
	ReleaseDate   fuzzy.Date
	Notes         string
	Rating        Rating   // board games only
	Type          string   // custom works only; empty keeps it
	Genres        []string // custom works only (GenreIDs; others are dropped)
}

// UpdateEntry saves an edited entry. The work's fields are shared with
// other users of the same work, so only custom works can be edited here.
// A custom work's new type sends its open match back to pending, returned
// for its job to be queued.
func (s *Store) UpdateEntry(ctx context.Context, userID, id int64, ed EntryEdit) (*QueuedMatch, error) {
	ed.Title = strings.TrimSpace(ed.Title)
	if ed.Title == "" {
		return nil, invalid("title", "error.required")
	}
	if err := ed.Rating.validate(); err != nil {
		return nil, err
	}
	if ed.Type != "" && !slices.Contains(WorkTypes, ed.Type) {
		return nil, invalid("type", "error.type")
	}
	if err := checkNotes(ed.Notes); err != nil {
		return nil, err
	}
	var requeued *QueuedMatch
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var workID int64
		var typ string
		var custom bool
		err := tx.QueryRowContext(ctx, `SELECT w.id, w.type, w.is_custom FROM library_entries e JOIN works w ON w.id = e.work_id
			WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL`, id, userID).Scan(&workID, &typ, &custom)
		if err != nil {
			return notFound(err)
		}
		if custom && ed.Type != "" && ed.Type != typ {
			if requeued, err = changeWorkType(ctx, tx, userID, id, workID, typ, ed.Type); err != nil {
				return err
			}
			typ = ed.Type
		}
		if ed.Rating.Score != 0 && typ != "board_game" {
			return invalid("score", "error.score_board_games")
		}
		if custom {
			// A podcast's title typed by the user is its own (ImportHints).
			if _, err := tx.ExecContext(ctx, `UPDATE works SET metadata = json_remove(metadata, '$.antennapod.title_had_url')
				WHERE id = ? AND title <> ? AND metadata ->> '$.antennapod.title_had_url'`, workID, ed.Title); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE works SET title = ?, original_title = ?, release_date = ?, custom_genres = ?, updated_at = `+nowSQL+`
				WHERE id = ?`, ed.Title, nullString(ed.OriginalTitle), ed.ReleaseDate.Null(), customGenres(ed.Genres), workID); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE library_entries SET notes = ?, score = ?, score_declined = ?, updated_at = `+nowSQL+` WHERE id = ?`,
			nullString(ed.Notes), nullInt(ed.Rating.Score), boolInt(ed.Rating.Declined && typ == "board_game"), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return requeued, nil
}

// changeWorkType makes a custom work another type. Backlog order and year
// rankings are kept per type, so the entry goes to the bottom of the
// backlog and off its rankings; only a game says where it's owned. A show's seasons, empty by now, go to the
// Trash. A match the user kept custom stays that way.
func changeWorkType(ctx context.Context, tx *sql.Tx, userID, entryID, workID int64, from, to string) (*QueuedMatch, error) {
	if err := checkTypeHolds(ctx, tx, entryID, workID, from, to); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE works SET type = ?, updated_at = `+nowSQL+` WHERE id = ?`, to, workID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE works SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE parent_id = ? AND deleted_at IS NULL`, workID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM year_ranks WHERE user_id = ? AND entry_id = ?`, userID, entryID); err != nil {
		return nil, err
	}
	if to != "game" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM entry_owned WHERE entry_id = ?`, entryID); err != nil {
			return nil, err
		}
	}
	key, err := backlogKeyAtEnd(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE library_entries SET backlog_rank = ?, updated_at = `+nowSQL+`
		WHERE id = ? AND in_backlog = 1`, key, entryID); err != nil {
		return nil, err
	}
	var q QueuedMatch
	err = tx.QueryRowContext(ctx, `UPDATE matches SET status = 'pending', candidates = '[]', score = NULL, error = NULL,
		proposal = NULL, updated_at = `+nowSQL+`
		WHERE user_id = ? AND work_id = ? AND status IN ('pending', 'review', 'failed')
		RETURNING id, ? IN ('show', 'movie') AND coalesce(hints ->> '$.anime', 0) = 1`, userID, workID, to).Scan(&q.ID, &q.Anime)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &q, nil
}

// checkTypeHolds refuses a change of type that would hide what the entry
// already holds: pages only show, and the pass form only saves, the fields
// of the work's type.
func checkTypeHolds(ctx context.Context, tx *sql.Tx, entryID, workID int64, from, to string) error {
	exists := func(query string, args ...any) (bool, error) {
		var found bool
		// #nosec G202 -- the queries below hold constants only
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (`+query+`)`, args...).Scan(&found)
		return found, err
	}
	switch from {
	case "show":
		found, err := exists(`SELECT 1 FROM passes WHERE entry_id = ? AND deleted_at IS NULL AND season_work_id IS NOT NULL`, entryID)
		if err != nil {
			return err
		}
		if found {
			return invalid("type", "error.type_seasons")
		}
	case "board_game":
		found, err := exists(`SELECT 1 FROM library_entries e WHERE e.id = ? AND (e.score IS NOT NULL
			OR EXISTS (SELECT 1 FROM plays p WHERE p.entry_id = e.id AND p.deleted_at IS NULL))`, entryID)
		if err != nil {
			return err
		}
		if found {
			return invalid("type", "error.type_plays")
		}
	}
	found, err := exists(`SELECT 1 FROM passes WHERE entry_id = ? AND deleted_at IS NULL AND (`+passFieldsLost(to)+`)`, entryID)
	if err != nil {
		return err
	}
	if found {
		return invalid("type", "error.type_passes")
	}
	return nil
}

// passFieldsLost is the SQL condition for a pass holding something a type
// doesn't show (as in pass_form.html). Board games have plays, not passes.
func passFieldsLost(typ string) string {
	if typ == "board_game" {
		return "1"
	}
	lost := []string{"0"}
	if typ != "game" {
		lost = append(lost, "service IS NOT NULL", "platform IS NOT NULL", "completion IS NOT NULL", "hours IS NOT NULL")
	} else {
		lost = append(lost, "format IS NOT NULL")
	}
	if typ != "live_event" {
		lost = append(lost, "details IS NOT NULL")
	}
	if !slices.Contains([]string{"book", "comic", "show", "podcast", "game"}, typ) {
		lost = append(lost, "progress IS NOT NULL")
	}
	return strings.Join(lost, " OR ")
}

// RateEntry sets a board game's rating (zero clears it).
func (s *Store) RateEntry(ctx context.Context, userID, id int64, r Rating) error {
	if err := r.validate(); err != nil {
		return err
	}
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE library_entries SET score = ?, score_declined = ?, updated_at = `+nowSQL+`
		WHERE id = ? AND user_id = ? AND deleted_at IS NULL
		AND (SELECT type FROM works WHERE id = work_id) = 'board_game'`, nullInt(r.Score), boolInt(r.Declined), id, userID))
}

func (s *Store) AddSeason(ctx context.Context, userID, entryID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var workID int64
		var title, typ string
		err := tx.QueryRowContext(ctx, `SELECT w.id, w.title, w.type FROM library_entries e JOIN works w ON w.id = e.work_id
			WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL`, entryID, userID).Scan(&workID, &title, &typ)
		if err != nil {
			return notFound(err)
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

// RemoveSeason takes back a season added by hand: only a show's last
// season, custom, and with nothing logged on it by anyone.
func (s *Store) RemoveSeason(ctx context.Context, userID, entryID, seasonID int64) error {
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE works SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE id = ?3 AND is_custom = 1 AND deleted_at IS NULL
			AND parent_id = (SELECT e.work_id FROM library_entries e WHERE e.id = ?2 AND e.user_id = ?1 AND e.deleted_at IS NULL)
			AND sort_index = (SELECT max(o.sort_index) FROM works o WHERE o.parent_id = works.parent_id AND o.deleted_at IS NULL)
			AND NOT EXISTS (SELECT 1 FROM passes p WHERE p.season_work_id = works.id AND p.deleted_at IS NULL)`,
		userID, entryID, seasonID))
}

// TrashEntry moves an entry to the Trash, with everything hanging off it.
func (s *Store) TrashEntry(ctx context.Context, userID, id int64) error {
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE library_entries SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, id, userID))
}
