package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Matching attaches provider data to the custom works an import created
// (internal/match searches and scores; this file keeps the queue). Each
// work gets one row in matches: pending until its job runs, then
// accepted (automatically), or in review until the user picks a
// candidate, searches again, or keeps it custom.
//
// Accepting converts the custom work in place, or, when a live provider
// work with the same ID already exists, merges the custom work into it
// (merge.go). Either way the user's passes, notes, dates and people stay
// as they were.

// MatchTypes are the work types imports are matched for. Live events
// and other aren't.
var MatchTypes = []string{"movie", "show", "book", "game", "comic", "podcast", "board_game"}

const (
	MatchPending    = "pending"
	MatchReview     = "review"
	MatchAccepted   = "accepted"
	MatchKeptCustom = "kept_custom"
	MatchFailed     = "failed"
)

// MatchStatuses in the order the review page counts them.
var MatchStatuses = []string{MatchPending, MatchReview, MatchAccepted, MatchKeptCustom, MatchFailed}

// ImportHints is what helps matching a work: what an import knew (a
// Keep line, works.metadata.keep; an AntennaPod feed,
// works.metadata.antennapod), or that a TMDB work is anime.
type ImportHints struct {
	Key         string   `json:"key,omitempty"`
	AltTitles   []string `json:"alt_titles,omitempty"`
	Year        int      `json:"year,omitempty"`
	Creator     string   `json:"creator,omitempty"`
	Series      string   `json:"series,omitempty"`
	SeriesIndex float64  `json:"series_index,omitempty"`
	Links       []string `json:"links,omitempty"`
	Uncertain   bool     `json:"uncertain,omitempty"`
	// KeepApart: a sure match that would merge the entry into one the
	// user has goes to review instead (an assistant's import, kept
	// undoable).
	KeepApart bool     `json:"keep_apart,omitempty"`
	Doubts    []string `json:"doubts,omitempty"`
	Anime     bool     `json:"anime,omitempty"`
	// SeasonTitles are seasons' own names (an arc), by Keep's number.
	SeasonTitles map[int]string `json:"season_titles,omitempty"`
	// FeedURL is a podcast's feed (AntennaPod), compared with search
	// results here. It may hold a token: it never leaves.
	FeedURL string `json:"feed_url,omitempty"`
	// TitleHadURL: the podcast's title is what a web address was taken
	// out of, so another titled so isn't taken for it.
	TitleHadURL bool `json:"title_had_url,omitempty"`
	// FromTMDB: the work isn't custom but a TMDB work that is anime,
	// being moved to AniList (anime_move.go).
	FromTMDB bool `json:"from_tmdb,omitempty"`
}

// MatchCandidate is a provider search hit kept for review, with its score.
type MatchCandidate struct {
	Source        string     `json:"source"`
	ID            string     `json:"id"`
	Title         string     `json:"title"`
	OriginalTitle string     `json:"original_title,omitempty"`
	ReleaseDate   fuzzy.Date `json:"release_date,omitempty"`
	Hint          string     `json:"hint,omitempty"`
	Format        string     `json:"format,omitempty"`   // provider.Candidate.Format
	Episodes      int        `json:"episodes,omitempty"` // provider.Candidate.Episodes
	Overview      string     `json:"overview,omitempty"`
	CoverURL      string     `json:"cover_url,omitempty"`
	URL           string     `json:"url,omitempty"` // provider.Candidate.URL
	Score         float64    `json:"score"`
}

type Match struct {
	ID         int64
	WorkID     int64
	EntryID    int64 // the user's entry for the work (0 once merged away)
	Type       string
	Title      string // the work's title now
	Release    fuzzy.Date
	Status     string
	Hints      ImportHints
	Candidates []MatchCandidate
	Score      float64
	Source     string
	SourceID   string
	DecidedBy  string
	IntoWorkID int64
	Error      string
	// FirstSeen is the earliest year the user consumed the work (passes
	// and activity, trashed entries too); 0 if never. A work can't be
	// released much later.
	FirstSeen int
	// Proposal is an anime show's picked AniList entry and season
	// mapping (anime_match.go); nil if none.
	Proposal *AnimeProposal
}

// Open says that the match is still to decide.
func (m Match) Open() bool {
	return m.Status == MatchPending || m.Status == MatchReview || m.Status == MatchFailed
}

const matchSelect = `SELECT m.id, m.work_id, coalesce((SELECT e.id FROM library_entries e
		WHERE e.user_id = m.user_id AND e.work_id = coalesce(m.into_work_id, m.work_id) AND e.deleted_at IS NULL), 0),
	w.type, w.title, coalesce(w.release_date, ''), m.status, m.hints, m.candidates, coalesce(m.score, 0),
	coalesce(m.source, ''), coalesce(m.source_id, ''), coalesce(m.decided_by, ''), coalesce(m.into_work_id, 0),
	coalesce(m.error, ''), coalesce(m.proposal, ''),
	coalesce((SELECT min(y) FROM (
		SELECT p.started_year AS y FROM passes p JOIN library_entries e ON e.id = p.entry_id
			WHERE e.user_id = m.user_id AND e.work_id = m.work_id AND p.deleted_at IS NULL
		UNION ALL SELECT p.finished_year FROM passes p JOIN library_entries e ON e.id = p.entry_id
			WHERE e.user_id = m.user_id AND e.work_id = m.work_id AND p.deleted_at IS NULL
		UNION ALL SELECT CAST(substr(a.date, 1, 4) AS INTEGER) FROM activity a JOIN library_entries e ON e.id = a.entry_id
			WHERE e.user_id = m.user_id AND e.work_id = m.work_id AND a.deleted_at IS NULL)), 0)
	FROM matches m JOIN works w ON w.id = m.work_id`

func scanMatch(r scanner) (Match, error) {
	var m Match
	var hints, cands, proposal string
	err := r.Scan(&m.ID, &m.WorkID, &m.EntryID, &m.Type, &m.Title, &m.Release, &m.Status, &hints, &cands, &m.Score,
		&m.Source, &m.SourceID, &m.DecidedBy, &m.IntoWorkID, &m.Error, &proposal, &m.FirstSeen)
	if err != nil {
		return m, err
	}
	if proposal != "" {
		m.Proposal = new(AnimeProposal)
		if err := json.Unmarshal([]byte(proposal), m.Proposal); err != nil {
			return m, fmt.Errorf("match %d proposal: %w", m.ID, err)
		}
	}
	if err := json.Unmarshal([]byte(hints), &m.Hints); err != nil {
		return m, fmt.Errorf("match %d hints: %w", m.ID, err)
	}
	if err := json.Unmarshal([]byte(cands), &m.Candidates); err != nil {
		return m, fmt.Errorf("match %d candidates: %w", m.ID, err)
	}
	return m, nil
}

// QueuedMatch is a pending match to queue a job for.
type QueuedMatch struct {
	ID    int64
	Anime bool // an anime show or film (the Keep hints say so)
}

// matchAnimeSQL is QueuedMatch.Anime of match m and its work w.
const matchAnimeSQL = `w.type IN ('show', 'movie') AND coalesce(m.hints ->> '$.anime', 0) = 1`

// importedWorks are the user's imported custom works that matching
// covers. Arguments: the user ID, the types (a JSON array).
const importedWorks = `
	FROM library_entries e JOIN works w ON w.id = e.work_id
	WHERE e.user_id = ? AND e.deleted_at IS NULL AND (e.source_ref LIKE 'keep:work:%' OR e.source_ref LIKE 'antennapod:%')
		AND w.deleted_at IS NULL AND w.is_custom = 1 AND w.parent_id IS NULL
		AND w.type IN (SELECT value FROM json_each(?))
		AND coalesce(json_type(w.metadata, '$.keep'), json_type(w.metadata, '$.antennapod')) = 'object'`

// UnqueuedImports counts the imported works QueueImportMatches would
// add: those never queued for matching.
func (s *Store) UnqueuedImports(ctx context.Context, userID int64) (int, error) {
	types, _ := json.Marshal(MatchTypes)
	var n int
	err := s.q(ctx).QueryRowContext(ctx, `SELECT count(*)`+importedWorks+`
		AND NOT EXISTS (SELECT 1 FROM matches m WHERE m.user_id = e.user_id AND m.work_id = w.id)`,
		userID, string(types)).Scan(&n)
	return n, err
}

// QueueImportMatches gives every live custom work the user's Keep and
// AntennaPod imports created (of a type with a provider) a match row,
// sends failed ones back to pending, and returns all pending rows, for
// their jobs to be queued.
func (s *Store) QueueImportMatches(ctx context.Context, userID int64) ([]QueuedMatch, error) {
	types, _ := json.Marshal(MatchTypes)
	var ids []QueuedMatch
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO matches (user_id, work_id, hints)
			SELECT e.user_id, w.id, coalesce(w.metadata -> '$.keep', w.metadata -> '$.antennapod')`+importedWorks+`
			ORDER BY e.id
			ON CONFLICT (user_id, work_id) DO NOTHING`, userID, string(types)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE matches SET status = 'pending', error = NULL, updated_at = `+nowSQL+`
			WHERE user_id = ? AND status = 'failed'`, userID); err != nil {
			return err
		}
		var err error
		ids, err = pendingMatches(ctx, tx, userID)
		return err
	})
	return ids, err
}

// PendingMatches returns the user's pending match rows, for their jobs to
// be queued (again: a job already pending isn't queued twice).
func (s *Store) PendingMatches(ctx context.Context, userID int64) ([]QueuedMatch, error) {
	return pendingMatches(ctx, s.q(ctx), userID)
}

func pendingMatches(ctx context.Context, q querier, userID int64) ([]QueuedMatch, error) {
	return queryList(ctx, q, func(r scanner) (QueuedMatch, error) {
		var q QueuedMatch
		return q, r.Scan(&q.ID, &q.Anime)
	}, `SELECT m.id, `+matchAnimeSQL+`
		FROM matches m JOIN works w ON w.id = m.work_id
		WHERE m.user_id = ? AND m.status = 'pending' ORDER BY m.id`, userID)
}

// StuckMatch is a pending match that no job is left for.
type StuckMatch struct {
	QueuedMatch
	UserID int64
	GaveUp string // why its job gave up; "": none did
}

// StuckMatches returns every user's pending matches that no waiting job
// names, by its payload's match_id or match_ids.
func (s *Shared) StuckMatches(ctx context.Context) ([]StuckMatch, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (StuckMatch, error) {
		var m StuckMatch
		return m, r.Scan(&m.UserID, &m.ID, &m.Anime, &m.GaveUp)
	}, `-- Without the casts, SQLite can't index named, and reads all of it for each match.
		WITH named AS MATERIALIZED (
			SELECT j.id, j.done_at, j.failed, j.last_error, CAST(j.payload ->> '$.match_id' AS INTEGER) AS match_id FROM jobs j
				WHERE json_type(j.payload, '$.match_id') = 'integer'
			UNION ALL SELECT j.id, j.done_at, j.failed, j.last_error, CAST(i.value AS INTEGER) FROM jobs j, json_each(j.payload, '$.match_ids') i)
		SELECT m.user_id, m.id, `+matchAnimeSQL+`,
			coalesce((SELECT coalesce(n.last_error, 'gave up') FROM named n WHERE n.match_id = m.id AND n.failed AND n.done_at >= m.updated_at ORDER BY n.id DESC LIMIT 1), '')
		FROM matches m JOIN works w ON w.id = m.work_id
		WHERE m.status = 'pending' AND m.id NOT IN (SELECT match_id FROM named WHERE done_at IS NULL)
		ORDER BY m.user_id, m.id`)
}

// Match returns one of the user's match rows.
func (s *Store) Match(ctx context.Context, userID, matchID int64) (Match, error) {
	m, err := scanMatch(s.q(ctx).QueryRowContext(ctx, matchSelect+` WHERE m.user_id = ? AND m.id = ?`, userID, matchID))
	return m, notFound(err)
}

// Matches returns the user's match rows with this status, oldest first:
// the window w of them.
func (s *Store) Matches(ctx context.Context, userID int64, status string, w Window) ([]Match, error) {
	limit, args := w.sql()
	return queryList(ctx, s.q(ctx), scanMatch, matchSelect+` WHERE m.user_id = ? AND m.status = ? ORDER BY m.id`+limit,
		append([]any{userID, status}, args...)...)
}

// MatchCounts counts the user's match rows by status.
func (s *Store) MatchCounts(ctx context.Context, userID int64) (map[string]int, error) {
	out := map[string]int{}
	type count struct {
		status string
		n      int
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (count, error) {
		var c count
		return c, r.Scan(&c.status, &c.n)
	}, `SELECT status, count(*) FROM matches WHERE user_id = ? GROUP BY status`, userID)
	for _, c := range rows {
		out[c.status] = c.n
	}
	return out, err
}

// SetMatchReview puts a pending match in the review queue with its
// candidates (best first) and an optional note. A match the user has
// dealt with meanwhile is left alone.
func (s *Store) SetMatchReview(ctx context.Context, userID, matchID int64, cands []MatchCandidate, note string) error {
	if cands == nil {
		cands = []MatchCandidate{}
	}
	b, err := json.Marshal(cands)
	if err != nil {
		return err
	}
	var best any
	if len(cands) > 0 {
		best = cands[0].Score
	}
	_, err = s.q(ctx).ExecContext(ctx, `UPDATE matches SET status = 'review', candidates = ?, score = ?, error = ?, updated_at = `+nowSQL+`
		WHERE user_id = ? AND id = ? AND status = 'pending'`, string(b), best, nullString(note), userID, matchID)
	return err
}

// HoldMatch leaves an open match to the user, who has picked what merges its
// work into an entry they have and is asked about it: it's in review, so no
// job decides it meanwhile, and a proposal whose walk would still accept it
// goes, but for the one they're asked about, of AniList's entry seed (0:
// none). ErrNotFound: it's decided by now.
func (s *Store) HoldMatch(ctx context.Context, userID, matchID, seed int64) error {
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE matches SET status = 'review', error = iif(status = 'failed', NULL, error),
		proposal = iif(proposal ->> '$.seed' <> ? AND proposal ->> '$.error' IS NULL AND (proposal ->> '$.chain' IS NULL
			OR proposal ->> '$.by' = 'user' AND coalesce(json_array_length(proposal, '$.seasons'), 0) = 0), NULL, proposal), updated_at = `+nowSQL+`
		WHERE user_id = ? AND id = ? AND status IN ('pending', 'review', 'failed')`, seed, userID, matchID))
}

// FailMatch marks a pending match as failed (its work went away, say).
// Queueing matches again retries it.
func (s *Store) FailMatch(ctx context.Context, userID, matchID int64, reason string) error {
	_, err := s.q(ctx).ExecContext(ctx, `UPDATE matches SET status = 'failed', error = ?, updated_at = `+nowSQL+`
		WHERE user_id = ? AND id = ? AND status = 'pending'`, nullString(reason), userID, matchID)
	return err
}

// KeepCustom stops a work being matched: it stays a custom work.
func (s *Store) KeepCustom(ctx context.Context, userID, matchID int64) error {
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE matches SET status = 'kept_custom', decided_by = 'user', updated_at = `+nowSQL+`
		WHERE user_id = ? AND id = ? AND status IN ('pending', 'review', 'failed')`, userID, matchID))
}

// AcceptResult says what AcceptMatch did.
type AcceptResult struct {
	WorkID     int64 // the provider work the custom work is now
	EntryID    int64 // the user's entry for it
	Merged     bool  // the custom work was merged into an existing one
	NeedsCover bool  // the work has no cover yet
	// DroppedCover is the cover file uploaded for the custom work, which
	// the provider work doesn't keep: the caller deletes it.
	DroppedCover string
}

// ErrWouldMerge is an automatic accept refused because it would merge a
// KeepApart import into an entry the user has: it goes to review.
var ErrWouldMerge = errors.New("the match would merge into an entry in the library")

// keptApart refuses an automatic accept of a KeepApart match that merged
// any of the user's entries, the import's into another or another into
// it, since change since (rolled back with the transaction).
func keptApart(ctx context.Context, tx *sql.Tx, by string, keepApart bool, userID, since int64) error {
	if by != "auto" || !keepApart {
		return nil
	}
	var merged int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE id > ? AND user_id = ?
		AND table_name = 'library_entries' AND after ->> 'merged_into' IS NOT NULL`, since, userID).Scan(&merged); err != nil {
		return err
	}
	if merged > 0 {
		return ErrWouldMerge
	}
	return nil
}

// lastChange is the newest change_log row.
func lastChange(ctx context.Context, tx *sql.Tx) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM change_log`).Scan(&id)
	return id, err
}

// AcceptMatch makes the match's custom work the provider work w: it is
// converted in place, or merged into the live provider work with the same
// ID if there is one. A TMDB anime being moved (anime_move.go) is
// converted or merged the same way, once it has shed TMDB. by is "auto" (the matching job: only a pending
// match) or "user" (from the review queue).
func (s *Store) AcceptMatch(ctx context.Context, userID, matchID int64, w CatalogWork, by string, score float64) (AcceptResult, error) {
	var res AcceptResult
	if err := w.identified(); err != nil {
		return res, err
	}
	open, err := openStatuses(by)
	if err != nil {
		return res, err
	}
	srcID := w.sourceID()
	err = s.tx(ctx, func(tx *sql.Tx) error {
		since, err := lastChange(ctx, tx)
		if err != nil {
			return err
		}
		var workID, entryID int64
		var typ string
		var moving, keepApart bool
		err = tx.QueryRowContext(ctx, `SELECT m.work_id, w.type, e.id, `+movingSQL+`, coalesce(m.hints ->> '$.keep_apart', 0) FROM matches m
			JOIN works w ON w.id = m.work_id AND w.deleted_at IS NULL AND (w.is_custom = 1 OR `+movingSQL+`)
			JOIN library_entries e ON e.work_id = w.id AND e.user_id = m.user_id AND e.deleted_at IS NULL
			WHERE m.user_id = ? AND m.id = ? AND m.status IN (SELECT value FROM json_each(?))`,
			userID, matchID, open).Scan(&workID, &typ, &entryID, &moving, &keepApart)
		if err != nil {
			return notFound(err)
		}
		if w.Type != "" && w.Type != typ {
			return fmt.Errorf("match %d: a %s can't become a %s", matchID, typ, w.Type)
		}
		if moving {
			if w.Source != "anilist" {
				return fmt.Errorf("match %d: an anime on TMDB moves to AniList, not %s: %w", matchID, w.Source, ErrNotFound)
			}
			if err := offTMDB(ctx, tx, workID); err != nil {
				return err
			}
		}
		target, merged, dropped, err := becomeProvider(ctx, tx, workID, typ, w)
		if err != nil {
			return err
		}
		res.Merged, res.DroppedCover = merged, dropped
		if err := keptApart(ctx, tx, by, keepApart, userID, since); err != nil {
			return err
		}
		res.WorkID = target
		if res.EntryID, err = liveEntry(ctx, tx, userID, target); err != nil {
			return err
		}
		if err := needsCover(ctx, tx, target, &res.NeedsCover); err != nil {
			return err
		}
		if moving {
			if err := closeMoves(ctx, tx, workID, matchID, w.Source, srcID, by, target); err != nil {
				return err
			}
		}
		return mustAffect(tx.ExecContext(ctx, `UPDATE matches SET status = 'accepted', source = ?, source_id = ?, score = ?,
			decided_by = ?, into_work_id = ?, error = NULL, updated_at = `+nowSQL+` WHERE id = ?`,
			w.Source, srcID, score, by, target, matchID))
	})
	return res, err
}

// becomeProvider makes custom work workID (of type typ) the provider
// work w: converted in place, or, when the catalog has w already, merged
// into it (merged), its seasons by number and its entries into the ones
// users have there. Its custom seasons left over take the show's title.
// A cover uploaded for it was the user's alone, and the shared work
// shows the provider's: it's dropped (cover), for the caller to delete.
func becomeProvider(ctx context.Context, tx *sql.Tx, workID int64, typ string, w CatalogWork) (target int64, merged bool, cover string, err error) {
	if cover, err = dropCover(ctx, tx, workID); err != nil {
		return 0, false, "", err
	}
	target, merged, err = becomeProviderWork(ctx, tx, workID, typ, w)
	return target, merged, cover, err
}

// dropCover takes custom work workID's cover off it, as it becomes a
// shared work, returning the file ("" if none) for the caller to delete.
func dropCover(ctx context.Context, tx *sql.Tx, workID int64) (string, error) {
	var cover sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT cover_path FROM works WHERE id = ?`, workID).Scan(&cover); err != nil || !cover.Valid {
		return "", err
	}
	_, err := tx.ExecContext(ctx, `UPDATE works SET cover_path = NULL WHERE id = ?`, workID)
	return cover.String, err
}

func becomeProviderWork(ctx context.Context, tx *sql.Tx, workID int64, typ string, w CatalogWork) (target int64, merged bool, err error) {
	ids, err := json.Marshal(w.ExternalIDs)
	if err != nil {
		return 0, false, err
	}
	titles, err := w.titlesJSON()
	if err != nil {
		return 0, false, err
	}
	target, err = providerWork(ctx, tx, typ, w.Source, w.sourceID())
	switch {
	case errors.Is(err, sql.ErrNoRows):
		target = workID
		if err := convertCustom(ctx, tx, workID, w, string(ids)); err != nil {
			return 0, false, err
		}
	case err != nil:
		return 0, false, err
	default:
		merged = true
		if err := fillGaps(ctx, tx, target, w, titles); err != nil {
			return 0, false, err
		}
		for _, se := range w.Seasons {
			if _, err := ensureSeason(ctx, tx, target, se); err != nil {
				return 0, false, err
			}
		}
		if err := mergeSeasonsByNumber(ctx, tx, target, workID); err != nil {
			return 0, false, err
		}
		if err := mergeWorks(ctx, tx, target, workID); err != nil {
			return 0, false, err
		}
	}
	return target, merged, retitleCustomSeasons(ctx, tx, target)
}

// openStatuses are the statuses, as a JSON array, of the matches an
// accept by by may decide: the matching job ("auto") only pending ones,
// the user ("user") those in review or failed too.
func openStatuses(by string) (string, error) {
	open := []string{MatchPending}
	switch by {
	case "auto":
	case "user":
		open = append(open, MatchReview, MatchFailed)
	default:
		return "", fmt.Errorf("accepted by %q", by)
	}
	b, err := json.Marshal(open)
	return string(b), err
}

// retitleCustomSeasons names a now shared show's own seasons after it, as
// insertSeason does: their titles came from the custom show's, which
// other users mustn't see.
func retitleCustomSeasons(ctx context.Context, tx *sql.Tx, showID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE works SET title = (SELECT title FROM works WHERE id = ?1) || coalesce(' S' || sort_index, ''),
		updated_at = `+nowSQL+` WHERE parent_id = ?1 AND is_custom = 1 AND deleted_at IS NULL`, showID)
	return err
}

// convertCustom turns a custom work into the provider work w: titles,
// date (its own stays if the provider has none), IDs and the snapshot. Its seasons take the provider's by number;
// provider seasons it lacks are added, and its own seasons with no
// provider counterpart stay as they are (passes may point at them).
func convertCustom(ctx context.Context, tx *sql.Tx, workID int64, w CatalogWork, ids string) error {
	titles, err := w.titlesJSON()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE works SET is_custom = 0, custom_genres = NULL, title = ?, original_title = ?, release_date = coalesce(?, release_date),
		external_ids = json_patch(external_ids, ?), metadata = ?, metadata_at = CASE WHEN ? IS NOT NULL THEN `+nowSQL+` END,
		titles = ?, updated_at = `+nowSQL+` WHERE id = ?`,
		w.Title, nullString(w.OriginalTitle), w.ReleaseDate.Null(), ids, nullJSON(w.Metadata), nullJSON(w.Metadata), titles, workID); err != nil {
		return err
	}
	for _, se := range w.Seasons {
		seIDs := []byte("{}")
		if se.ExternalIDs != nil {
			var err error
			if seIDs, err = json.Marshal(se.ExternalIDs); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE works SET is_custom = 0, title = ?, release_date = ?,
			external_ids = json_patch(external_ids, ?), updated_at = `+nowSQL+`
			WHERE id = (SELECT id FROM works WHERE parent_id = ? AND sort_index = ? AND deleted_at IS NULL ORDER BY is_custom, id LIMIT 1)`,
			se.title(), se.ReleaseDate.Null(), string(seIDs), workID, se.Number)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n > 0 {
			if err != nil {
				return err
			}
			continue
		}
		if _, err := ensureSeason(ctx, tx, workID, se); err != nil {
			return err
		}
	}
	return nil
}

// AddToMatch adds a custom work and the user's entry for it, as AddEntry
// does, with a match row waiting for its job: an import of one title.
func (s *Store) AddToMatch(ctx context.Context, userID int64, n NewEntry, hints ImportHints) (int64, error) {
	var id int64
	h, err := json.Marshal(hints)
	if err != nil {
		return 0, err
	}
	err = withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		if id, err = s.AddEntry(ctx, userID, n); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO matches (user_id, work_id, hints)
			SELECT user_id, work_id, ? FROM library_entries WHERE id = ?`, string(h), id)
		return err
	})
	return id, err
}
