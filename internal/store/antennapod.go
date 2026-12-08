package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/antennapod"
)

// The AntennaPod import writes a plan (antennapod.Assemble) into a user's
// library: per podcast, one pass and an activity row per year listened.
// Rows carry where they came from, so importing a newer backup adds what
// is new (podcasts, years) without duplicating anything, and never
// changes a value already stored:
//   - a pass: antennapod:<feed URL>
//   - an activity row: antennapod:<feed URL>#<year>
//   - an entry it created: antennapod:<feed URL>
//
// A podcast already in the library (added by hand, or by the Keep
// import) is found rather than duplicated: by those refs, else by feed
// URL (a Podcast Index work's external_ids.feed_url), else by title. If
// that entry already has passes of its own, the import leaves them alone
// and adds only the activity rows. A podcast in the catalog but not in
// the library (same feed URL) gets an entry on that work. Anything else
// becomes a custom work, with what matching needs in metadata.antennapod
// (ImportHints: the author, the website and the feed URL).

// AntennaPodReport says what an import did (or, dry, would do).
type AntennaPodReport struct {
	Podcasts   []AntennaPodRow
	NewEntries int // entries created (custom works, or catalog works new to the library)
	NewPasses  int
	Filled     int // passes from an earlier import whose empty dates were filled
	NewYears   int // activity rows added
}

// AntennaPodRow is one podcast's outcome.
type AntennaPodRow struct {
	Title  string
	Status string // the plan's
	Years  []int
	// Found says how its entry was found: "new" (a custom work), "catalog"
	// (a provider work new to the library), "imported" (an earlier
	// AntennaPod import), "feed URL" or "title" (an entry already there).
	Found string
	// Pass: "new", "filled" (empty dates of the import's pass filled),
	// "same", or "kept" (the entry has passes of its own: only years were
	// added).
	Pass     string
	NewYears []int
}

// errDryRun rolls a dry run's transaction back.
var errDryRun = errors.New("dry run")

// ImportAntennaPod writes plan into the user's library in one
// transaction. With dry set, nothing is kept.
func (s *Store) ImportAntennaPod(ctx context.Context, userID int64, plan antennapod.Plan, dry bool) (AntennaPodReport, error) {
	var rep AntennaPodReport
	err := s.tx(ctx, func(tx *sql.Tx) error {
		im := &apImport{ctx: ctx, tx: tx, user: userID}
		if err := im.loadLibrary(); err != nil {
			return err
		}
		for _, p := range plan.Podcasts {
			row, err := im.podcast(p, &rep)
			if err != nil {
				return err
			}
			rep.Podcasts = append(rep.Podcasts, row)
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

// RollbackAntennaPod undoes every AntennaPod import: entries it created
// go to the Trash (their passes and activity with them), and the passes
// and activity rows it added to other entries are trashed. It returns how
// many entries and rows it trashed.
func (s *Store) RollbackAntennaPod(ctx context.Context, userID int64) (entries, rows int, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		for _, table := range []string{"passes", "activity"} {
			// #nosec G202 -- table is one of the two above
			res, err := tx.ExecContext(ctx, `UPDATE `+table+` SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
				WHERE deleted_at IS NULL AND source_ref LIKE 'antennapod:%' AND entry_id IN (
					SELECT id FROM library_entries WHERE user_id = ? AND deleted_at IS NULL
						AND (source_ref IS NULL OR source_ref NOT LIKE 'antennapod:%'))`, userID)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			rows += int(n)
		}
		res, err := tx.ExecContext(ctx, `UPDATE library_entries SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
			WHERE user_id = ? AND deleted_at IS NULL AND source_ref LIKE 'antennapod:%'`, userID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		entries = int(n)
		return err
	})
	return entries, rows, err
}

type apImport struct {
	ctx  context.Context
	tx   *sql.Tx
	user int64
	lib  []apEntry // the user's live podcast entries
}

type apEntry struct {
	entryID int64
	titles  []string // normalized
	feedURL string   // normalized; "" if none
}

func (im *apImport) exec(q string, args ...any) (int64, error) {
	res, err := im.tx.ExecContext(im.ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// loadLibrary reads the user's podcast entries, for finding a podcast by
// feed URL or title.
func (im *apImport) loadLibrary() error {
	var err error
	im.lib, err = queryList(im.ctx, im.tx, func(r scanner) (apEntry, error) {
		var e apEntry
		var title, original, feed string
		err := r.Scan(&e.entryID, &title, &original, &feed)
		e.titles = []string{normTitle(title)}
		if original != "" {
			e.titles = append(e.titles, normTitle(original))
		}
		e.feedURL = normFeedURL(feed)
		return e, err
	}, `SELECT e.id, w.title, coalesce(w.original_title, ''),
			coalesce(CAST(w.external_ids ->> '$.feed_url' AS TEXT), CAST(w.metadata ->> '$.antennapod.feed_url' AS TEXT), '')
		FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND w.deleted_at IS NULL AND w.type = 'podcast'
		ORDER BY e.id`, im.user)
	return err
}

// find returns the user's entry for the podcast (0 if none), and how it
// was found.
func (im *apImport) find(p antennapod.Podcast, ref string) (entryID int64, how string, err error) {
	err = im.tx.QueryRowContext(im.ctx, `SELECT e.id FROM library_entries e
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND (e.source_ref = ?2
			OR EXISTS (SELECT 1 FROM passes p WHERE p.entry_id = e.id AND p.deleted_at IS NULL AND p.source_ref = ?2)
			OR EXISTS (SELECT 1 FROM activity a WHERE a.entry_id = e.id AND a.deleted_at IS NULL
				AND substr(a.source_ref, 1, length(?3)) = ?3))
		ORDER BY e.id LIMIT 1`, im.user, ref, ref+"#").Scan(&entryID)
	if err == nil {
		return entryID, "imported", nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, "", err
	}
	feed := normFeedURL(p.URL)
	for _, e := range im.lib {
		if feed != "" && e.feedURL == feed {
			return e.entryID, "feed URL", nil
		}
	}
	title := normTitle(p.Title)
	for _, e := range im.lib {
		for _, t := range e.titles {
			if t == title {
				return e.entryID, "title", nil
			}
		}
	}
	return 0, "", nil
}

// catalogWork finds a provider podcast with the feed URL that isn't in
// the user's library yet; 0 if none.
func (im *apImport) catalogWork(feedURL string) (int64, error) {
	feed := normFeedURL(feedURL)
	if feed == "" {
		return 0, nil
	}
	type cand struct {
		id  int64
		url string
	}
	cands, err := queryList(im.ctx, im.tx, func(r scanner) (cand, error) {
		var c cand
		return c, r.Scan(&c.id, &c.url)
	}, `SELECT id, CAST(external_ids ->> '$.feed_url' AS TEXT) FROM works
		WHERE type = 'podcast' AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
			AND external_ids ->> '$.feed_url' IS NOT NULL ORDER BY id`)
	if err != nil {
		return 0, err
	}
	for _, c := range cands {
		if normFeedURL(c.url) == feed {
			return c.id, nil
		}
	}
	return 0, nil
}

func (im *apImport) podcast(p antennapod.Podcast, rep *AntennaPodReport) (AntennaPodRow, error) {
	row := AntennaPodRow{Title: p.Title, Status: p.Status, Years: p.Years}
	ref := "antennapod:" + p.URL
	entryID, how, err := im.find(p, ref)
	if err != nil {
		return row, err
	}
	row.Found = how
	if entryID == 0 {
		workID, err := im.catalogWork(p.URL)
		if err != nil {
			return row, err
		}
		row.Found = "catalog"
		if workID == 0 {
			row.Found = "new"
			h := ImportHints{Creator: p.Author, Links: links(p.Link), Uncertain: p.TitleScrubbed, FeedURL: p.URL}
			hints, _ := json.Marshal(map[string]any{"antennapod": h})
			if workID, err = im.exec(`INSERT INTO works (type, title, is_custom, metadata, created_by) VALUES ('podcast', ?, 1, ?, ?)`,
				p.Title, string(hints), im.user); err != nil {
				return row, err
			}
		}
		if entryID, err = im.exec(`INSERT INTO library_entries (user_id, work_id, source_ref) VALUES (?, ?, ?)`,
			im.user, workID, ref); err != nil {
			return row, err
		}
		rep.NewEntries++
		im.lib = append(im.lib, apEntry{entryID: entryID, titles: []string{normTitle(p.Title)}, feedURL: normFeedURL(p.URL)})
	}
	passID, err := im.pass(entryID, ref, p, &row)
	if err != nil {
		return row, err
	}
	switch row.Pass {
	case "new":
		rep.NewPasses++
	case "filled":
		rep.Filled++
	}
	for _, y := range p.Years {
		aref := ref + "#" + strconv.Itoa(y)
		var n int
		if err := im.tx.QueryRowContext(im.ctx, `SELECT count(*) FROM activity WHERE entry_id = ? AND source_ref = ? AND deleted_at IS NULL`,
			entryID, aref).Scan(&n); err != nil {
			return row, err
		}
		if n > 0 {
			continue
		}
		var pass any
		if passID > 0 {
			pass = passID
		}
		if _, err := im.exec(`INSERT INTO activity (entry_id, pass_id, date, source_ref) VALUES (?, ?, ?, ?)`,
			entryID, pass, strconv.Itoa(y), aref); err != nil {
			return row, err
		}
		row.NewYears = append(row.NewYears, y)
		rep.NewYears++
	}
	return row, nil
}

// pass adds or updates the podcast's pass and returns its ID; 0 when the
// entry has passes of its own, which are left alone.
func (im *apImport) pass(entryID int64, ref string, p antennapod.Podcast, row *AntennaPodRow) (int64, error) {
	var id int64
	var status, started string
	var finished sql.NullString
	err := im.tx.QueryRowContext(im.ctx, `SELECT id, status, coalesce(started, ''), finished FROM passes
		WHERE entry_id = ? AND source_ref = ? AND deleted_at IS NULL ORDER BY id LIMIT 1`, entryID, ref).
		Scan(&id, &status, &started, &finished)
	if err == nil {
		// The import's own pass, from an earlier run: a value already
		// stored is never changed, whoever wrote it. Only empty dates are
		// filled: the start, and the finish of a pass already done (a
		// podcast finished since is marked done by the user, not here).
		fill := map[string]string{}
		if started == "" && p.Started != "" {
			fill["started"] = p.Started
		}
		if !finished.Valid && status == antennapod.StatusDone && p.Finished != "" {
			fill["finished"] = p.Finished
		}
		if len(fill) == 0 {
			row.Pass = "same"
			return id, nil
		}
		row.Pass = "filled"
		_, err := im.tx.ExecContext(im.ctx, `UPDATE passes SET started = coalesce(started, ?), finished = coalesce(finished, ?),
			updated_at = `+nowSQL+` WHERE id = ?`, nullString(fill["started"]), nullString(fill["finished"]), id)
		return id, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var others int
	if err := im.tx.QueryRowContext(im.ctx, `SELECT count(*) FROM passes WHERE entry_id = ? AND deleted_at IS NULL`,
		entryID).Scan(&others); err != nil {
		return 0, err
	}
	if others > 0 {
		row.Pass = "kept"
		return 0, nil
	}
	row.Pass = "new"
	id, err = im.exec(`INSERT INTO passes (entry_id, status, ongoing, started, finished, source_ref)
		VALUES (?, ?, ?, ?, ?, ?)`, entryID, p.Status, boolInt(p.Ongoing), p.Started, nullString(p.Finished), ref)
	if err != nil {
		return 0, err
	}
	// As logging a pass by hand does, this takes the entry off the backlog.
	_, err = im.tx.ExecContext(im.ctx, `UPDATE library_entries SET in_backlog = 0, backlog_rank = NULL, updated_at = `+nowSQL+`
		WHERE id = ? AND in_backlog = 1`, entryID)
	return id, err
}

func links(link string) []string {
	if u, err := url.Parse(link); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		return []string{link}
	}
	return nil
}

// normTitle compares podcast titles: case and spacing don't matter.
func normTitle(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

// SameFeed reports whether two URLs name the same feed (normFeedURL).
func SameFeed(a, b string) bool {
	n := normFeedURL(a)
	return n != "" && n == normFeedURL(b)
}

// normFeedURL compares feed URLs: scheme, host case, "www." and a
// trailing slash don't matter.
func normFeedURL(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	out := host + strings.TrimSuffix(u.EscapedPath(), "/")
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}
