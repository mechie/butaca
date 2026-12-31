package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/antennapod"
	"golang.org/x/text/unicode/norm"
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
// import) is found rather than duplicated: by those refs on live rows
// (under any spelling of their feed URL), else by feed URL (a Podcast
// Index work's external_ids.feed_url), else by title, but for one that
// held a web address (Podcast.TitleHadURL). If that entry already has
// passes of its own, the import leaves them alone and adds only the
// activity rows; an entry counts a year once, whichever spelling of the
// feed's URL added it. A podcast in the catalog but not in the library
// (same feed URL) gets an entry on that work. Anything else becomes a
// custom work, with what matching needs in metadata.antennapod
// (ImportHints: the author, the website, the feed URL and whether the
// title held one). Rows in the Trash are not looked at: after a rollback,
// importing again makes new ones.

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
	// "same" (the import's pass, under any spelling of the feed's URL), or
	// "kept" (the entry has passes of its own: only years were added).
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

// ImportAntennaPodLogin is ImportAntennaPod for the user with this
// login, as the command line names them. A login not seen yet gets its
// user (named after the login) in the same transaction, so a dry run
// leaves none behind; an existing user is left as it is, display name
// included.
func (s *Shared) ImportAntennaPodLogin(ctx context.Context, login string, plan antennapod.Plan, dry bool) (AntennaPodReport, error) {
	var rep AntennaPodReport
	err := withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		u, err := userFor(ctx, tx, login, "", false)
		if err != nil {
			return err
		}
		if rep, err = (&Store{DB: s.DB}).ImportAntennaPod(ctx, u.ID, plan, false); err != nil {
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

// RollbackAntennaPod undoes every AntennaPod import: entries it created
// go to the Trash (their passes and activity with them), and the passes
// and activity rows it added to other entries are trashed. An entry it
// created that the user has since logged a pass or activity on is kept,
// with only the import's rows trashed. It returns how many entries and
// rows it trashed, and how many entries it kept.
func (s *Store) RollbackAntennaPod(ctx context.Context, userID int64) (entries, rows, kept int, err error) {
	// own: the entry has live passes or activity the import didn't add.
	const own = `EXISTS (SELECT 1 FROM passes p WHERE p.entry_id = library_entries.id AND p.deleted_at IS NULL
			AND (p.source_ref IS NULL OR p.source_ref NOT LIKE 'antennapod:%'))
		OR EXISTS (SELECT 1 FROM activity a WHERE a.entry_id = library_entries.id AND a.deleted_at IS NULL
			AND (a.source_ref IS NULL OR a.source_ref NOT LIKE 'antennapod:%'))`
	err = s.tx(ctx, func(tx *sql.Tx) error {
		// #nosec G202 -- own is a constant
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM library_entries WHERE user_id = ? AND deleted_at IS NULL
			AND source_ref LIKE 'antennapod:%' AND (`+own+`)`, userID).Scan(&kept); err != nil {
			return err
		}
		for _, table := range []string{"passes", "activity"} {
			// #nosec G202 -- table is one of the two above, own a constant
			res, err := tx.ExecContext(ctx, `UPDATE `+table+` SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
				WHERE deleted_at IS NULL AND source_ref LIKE 'antennapod:%' AND entry_id IN (
					SELECT id FROM library_entries WHERE user_id = ? AND deleted_at IS NULL
						AND (source_ref IS NULL OR source_ref NOT LIKE 'antennapod:%' OR `+own+`))`, userID)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			rows += int(n)
		}
		// #nosec G202 -- own is a constant
		res, err := tx.ExecContext(ctx, `UPDATE library_entries SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
			WHERE user_id = ? AND deleted_at IS NULL AND source_ref LIKE 'antennapod:%' AND NOT (`+own+`)`, userID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		entries = int(n)
		return err
	})
	return entries, rows, kept, err
}

type apImport struct {
	ctx  context.Context
	tx   *sql.Tx
	user int64
	// The user's live podcast entries by normalized feed URL and title,
	// the first (lowest ID) of each.
	byFeed, byTitle map[string]int64
	// refs maps an import's ref to the first live entry that carries it,
	// on the entry, a pass or an activity row; refsFeed the same by the
	// ref's feed (refFeed).
	refs, refsFeed map[string]int64
	catalog        map[string]apEntry // provider podcasts by normalized feed URL (catalogWork)
}

// apEntry is an entry, or a catalog work, find can find.
type apEntry struct {
	id      int64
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

func scanTitles(title, original string) []string {
	titles := []string{normTitle(title)}
	if original != "" {
		titles = append(titles, normTitle(original))
	}
	return titles
}

// loadLibrary reads the user's podcast entries, for finding a podcast by
// feed URL or title, and the refs of earlier imports on them.
func (im *apImport) loadLibrary() error {
	type carried struct {
		entryID  int64
		ref      string
		activity bool
	}
	refs, err := queryList(im.ctx, im.tx, func(r scanner) (carried, error) {
		var c carried
		return c, r.Scan(&c.entryID, &c.ref, &c.activity)
	}, `SELECT e.id, e.source_ref, 0 FROM library_entries e
			WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND e.source_ref LIKE 'antennapod:%'
		UNION ALL SELECT e.id, p.source_ref, 0 FROM passes p JOIN library_entries e ON e.id = p.entry_id
			WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND p.deleted_at IS NULL AND p.source_ref LIKE 'antennapod:%'
		UNION ALL SELECT e.id, a.source_ref, 1 FROM activity a JOIN library_entries e ON e.id = a.entry_id
			WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND a.deleted_at IS NULL AND a.source_ref LIKE 'antennapod:%'
		ORDER BY 1`, im.user)
	if err != nil {
		return err
	}
	im.refs, im.refsFeed = map[string]int64{}, map[string]int64{}
	for _, c := range refs {
		// An activity row's ref is the podcast's, then "#" and the year
		// (the feed URL may hold a "#" of its own).
		if i := strings.LastIndexByte(c.ref, '#'); c.activity && i > 0 { //nomutant:conditionals-boundary every ref starts "antennapod:", so a "#" is never at 0
			c.ref = c.ref[:i]
		}
		im.addRef(c.ref, c.entryID)
	}
	lib, err := queryList(im.ctx, im.tx, func(r scanner) (apEntry, error) {
		var e apEntry
		var title, original, feed string
		var hadURL bool
		err := r.Scan(&e.id, &title, &original, &feed, &hadURL)
		if e.feedURL = normFeedURL(feed); !hadURL {
			e.titles = scanTitles(title, original)
		}
		return e, err
	}, `SELECT e.id, w.title, coalesce(w.original_title, ''),
			coalesce(CAST(w.external_ids ->> '$.feed_url' AS TEXT), CAST(w.metadata ->> '$.antennapod.feed_url' AS TEXT), ''),
			coalesce(w.metadata ->> '$.antennapod.title_had_url', 0)
		FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND w.deleted_at IS NULL AND w.type = 'podcast'
		ORDER BY e.id`, im.user)
	im.byFeed, im.byTitle = map[string]int64{}, map[string]int64{}
	for _, e := range lib {
		im.add(e)
	}
	return err
}

// add makes an entry one find can find, unless an earlier one has its
// feed URL or title.
func (im *apImport) add(e apEntry) {
	if _, ok := im.byFeed[e.feedURL]; !ok && e.feedURL != "" {
		im.byFeed[e.feedURL] = e.id
	}
	for _, t := range e.titles {
		if _, ok := im.byTitle[t]; !ok {
			im.byTitle[t] = e.id
		}
	}
}

// addRef makes the entry carrying an import's ref one find can find by
// that ref, or another spelling of its feed's URL, unless an earlier one
// is.
func (im *apImport) addRef(ref string, entryID int64) {
	if _, ok := im.refs[ref]; !ok {
		im.refs[ref] = entryID
	}
	feed := refFeed(strings.TrimPrefix(ref, "antennapod:"))
	if _, ok := im.refsFeed[feed]; !ok && feed != "" {
		im.refsFeed[feed] = entryID
	}
}

// refFeed is the feed URL normalized, with its fragment: an earlier
// import's ref names its feed, fragment and all. (Found by feed URL,
// feeds told apart only by a fragment are one.)
func refFeed(s string) string {
	feed := normFeedURL(s)
	if _, frag, ok := strings.Cut(s, "#"); ok && feed != "" {
		feed += "#" + frag
	}
	return feed
}

// find returns the user's entry for the podcast (0 if none), and how it
// was found.
func (im *apImport) find(p antennapod.Podcast, ref string) (entryID int64, how string) {
	if id, ok := im.refs[ref]; ok {
		return id, "imported"
	}
	// Imported under another spelling of its URL, on an entry that may
	// have been found by its title then (and renamed since).
	if id, ok := im.refsFeed[refFeed(p.URL)]; ok {
		return id, "imported"
	}
	if id, ok := im.byFeed[normFeedURL(p.URL)]; ok {
		return id, "feed URL"
	}
	if id, ok := im.byTitle[normTitle(p.Title)]; ok && !p.TitleFromHost && !p.TitleHadURL {
		return id, "title"
	}
	return 0, ""
}

// catalogWork finds a provider podcast with the feed URL that isn't in
// the user's library yet; its id is 0 if none. The catalog is read once
// per import: the import adds no provider works.
func (im *apImport) catalogWork(feedURL string) (apEntry, error) {
	feed := normFeedURL(feedURL)
	if feed == "" {
		return apEntry{}, nil
	}
	if im.catalog == nil {
		works, err := queryList(im.ctx, im.tx, func(r scanner) (apEntry, error) {
			var w apEntry
			var title, original, url string
			err := r.Scan(&w.id, &title, &original, &url)
			w.titles, w.feedURL = scanTitles(title, original), normFeedURL(url)
			return w, err
		}, `SELECT id, title, coalesce(original_title, ''), CAST(external_ids ->> '$.feed_url' AS TEXT) FROM works
			WHERE type = 'podcast' AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
				AND external_ids ->> '$.feed_url' IS NOT NULL ORDER BY id`)
		if err != nil {
			return apEntry{}, err
		}
		im.catalog = map[string]apEntry{}
		for _, w := range works {
			if _, ok := im.catalog[w.feedURL]; !ok && w.feedURL != "" {
				im.catalog[w.feedURL] = w
			}
		}
	}
	return im.catalog[feed], nil
}

func (im *apImport) podcast(p antennapod.Podcast, rep *AntennaPodReport) (AntennaPodRow, error) {
	row := AntennaPodRow{Title: p.Title, Status: p.Status, Years: p.Years}
	ref := "antennapod:" + p.URL
	entryID, how := im.find(p, ref)
	row.Found = how
	if entryID == 0 {
		// Found for the rest of the run as the next run finds it: by the
		// provider's titles, or the custom work's.
		work, err := im.catalogWork(p.URL)
		if err != nil {
			return row, err
		}
		row.Found = "catalog"
		if work.id == 0 {
			row.Found = "new"
			h := ImportHints{Creator: p.Author, Links: links(p.Link), Uncertain: p.TitleScrubbed || p.TitleFromHost,
				FeedURL: p.URL, TitleHadURL: p.TitleHadURL}
			hints, _ := json.Marshal(map[string]any{"antennapod": h})
			if work.id, err = im.exec(`INSERT INTO works (type, title, is_custom, metadata, created_by) VALUES ('podcast', ?, 1, ?, ?)`,
				p.Title, string(hints), im.user); err != nil {
				return row, err
			}
			if !p.TitleFromHost && !p.TitleHadURL {
				work.titles = []string{normTitle(p.Title)}
			}
		}
		if entryID, err = im.exec(`INSERT INTO library_entries (user_id, work_id, source_ref) VALUES (?, ?, ?)`,
			im.user, work.id, ref); err != nil {
			return row, err
		}
		rep.NewEntries++
		im.add(apEntry{id: entryID, titles: work.titles, feedURL: normFeedURL(p.URL)})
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
		// Any import's row for the year will do: the feed found by its URL
		// may have been imported under another spelling of it.
		var n int
		if err := im.tx.QueryRowContext(im.ctx, `SELECT count(*) FROM activity WHERE entry_id = ? AND deleted_at IS NULL
			AND (source_ref = ?2 OR source_ref LIKE 'antennapod:%' AND date = ?3)`,
			entryID, aref, strconv.Itoa(y)).Scan(&n); err != nil {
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
	im.addRef(ref, entryID) // it now carries the ref: its pass, or its years
	return row, nil
}

// pass adds or updates the podcast's pass and returns its ID; 0 when the
// entry has passes of its own, which are left alone.
func (im *apImport) pass(entryID int64, ref string, p antennapod.Podcast, row *AntennaPodRow) (int64, error) {
	type imported struct {
		id                   int64
		ref, status, started string
		finished             sql.NullString
	}
	ps, err := queryList(im.ctx, im.tx, func(r scanner) (imported, error) {
		var c imported
		return c, r.Scan(&c.id, &c.ref, &c.status, &c.started, &c.finished)
	}, `SELECT id, source_ref, status, coalesce(started, ''), finished FROM passes
		WHERE entry_id = ? AND deleted_at IS NULL AND source_ref LIKE 'antennapod:%'
		ORDER BY source_ref = ? DESC, id`, entryID, ref)
	if err != nil {
		return 0, err
	}
	feed := refFeed(p.URL)
	for _, c := range ps {
		// Another spelling's pass is the podcast's too, as it was:
		// its dates are that spelling's to fill.
		if c.ref != ref {
			if feed != "" && refFeed(strings.TrimPrefix(c.ref, "antennapod:")) == feed {
				row.Pass = "same"
				return c.id, nil
			}
			continue
		}
		// The import's own pass, from an earlier run: a value already
		// stored is never changed, whoever wrote it. Only empty dates are
		// filled: the start, and the finish of a pass already done (a
		// podcast finished since is marked done by the user, not here).
		fill := map[string]string{}
		if c.started == "" && p.Started != "" {
			fill["started"] = p.Started
		}
		if !c.finished.Valid && c.status == antennapod.StatusDone && p.Finished != "" {
			fill["finished"] = p.Finished
		}
		if len(fill) == 0 {
			row.Pass = "same"
			return c.id, nil
		}
		row.Pass = "filled"
		_, err := im.tx.ExecContext(im.ctx, `UPDATE passes SET started = coalesce(started, ?), finished = coalesce(finished, ?),
			updated_at = `+nowSQL+` WHERE id = ?`, nullString(fill["started"]), nullString(fill["finished"]), c.id)
		return c.id, err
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
	id, err := im.exec(`INSERT INTO passes (entry_id, status, ongoing, started, finished, source_ref)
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

// normTitle compares podcast titles: case, spacing and how Unicode writes
// an accent (one letter, or a letter and a mark) don't matter.
func normTitle(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(norm.NFC.String(s))), " ")
}

// EntryFeedURL is the feed the AntennaPod import made the entry's work
// from, "" for any other.
func (s *Store) EntryFeedURL(ctx context.Context, userID, id int64) (string, error) {
	var feed string
	err := s.q(ctx).QueryRowContext(ctx, `SELECT coalesce(w.metadata ->> '$.antennapod.feed_url', '')
		FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL`, id, userID).Scan(&feed)
	return feed, notFound(err)
}

// SameFeed reports whether two URLs name the same feed (normFeedURL).
func SameFeed(a, b string) bool {
	n := normFeedURL(a)
	return n != "" && n == normFeedURL(b)
}

// normFeedURL compares feed URLs: scheme, host case, "www.", the default
// port, a trailing dot on the host, a trailing slash and the case of
// "%2f"-style escapes don't matter. Neither does a user:token@ part:
// the same feed with another token is the same podcast.
func normFeedURL(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), "www.")
	if host == "" {
		return ""
	}
	switch p := u.Port(); {
	case p != "" && !(p == "80" && strings.EqualFold(u.Scheme, "http")) && !(p == "443" && strings.EqualFold(u.Scheme, "https")):
		host = net.JoinHostPort(host, p)
	case strings.Contains(host, ":"):
		host = "[" + host + "]" // IPv6
	}
	out := host + strings.TrimSuffix(u.EscapedPath(), "/")
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return escapeRE.ReplaceAllStringFunc(out, strings.ToUpper)
}

var escapeRE = regexp.MustCompile(`%[0-9a-fA-F]{2}`)
